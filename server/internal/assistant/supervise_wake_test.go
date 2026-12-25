package assistant

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Supervising conversations are woken only for what changed or needs a decision (#11614): deduplication, merging,
// messages that do not wake, and urgent signals that still go at once.

// Deduplication: an unchanged routine signal is not told again while the task is open, however long it waits; a
// changed one is told at once. A decision-bearing signal keeps the short window.
func TestRoutineSignalUnchangedIsNotToldAgainWhileTheTaskIsOpen(t *testing.T) {
	st := &memStore{}
	s, _ := newQuietServiceOn(t, st)
	ctx, now := context.Background(), time.Now()
	reserve := func(e prompts.SuperviseEntry, g superviseSignal, at time.Time) int {
		t.Helper()
		out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, at)
		if err != nil {
			t.Fatal(err)
		}
		return len(out)
	}
	for _, kind := range []string{sigWorkerStopped, sigWorkerFault, sigCheckDue} {
		e := prompts.SuperviseEntry{ID: "todo_" + kind, Last: "Stopped: waiting for the build."}
		g := superviseSignal{Todo: e.ID, Kind: kind, Key: "turn-a"}
		if n := reserve(e, g, now); n != 1 {
			t.Fatalf("%s: first signal told %d times", kind, n)
		}
		if n := reserve(e, g, now.Add(3*time.Hour)); n != 0 {
			t.Fatalf("%s: the unchanged state woke the supervisor again after 3 hours", kind)
		}
		changed := e
		changed.Last = "Stopped: the build failed."
		g.Key = "turn-b"
		if n := reserve(changed, g, now.Add(4*time.Hour)); n != 1 {
			t.Fatalf("%s: a changed state was not told", kind)
		}
	}
	// Restarted, the same history still holds (it lives in the store).
	again, _ := newQuietServiceOn(t, st)
	e := prompts.SuperviseEntry{ID: "todo_" + sigWorkerStopped, Last: "Stopped: the build failed."}
	if out, _, _, err := again.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{{Todo: e.ID, Kind: sigWorkerStopped, Key: "turn-b"}}, now.Add(5*time.Hour)); err != nil || len(out) != 0 {
		t.Fatalf("after a restart the unchanged state was told again: %v, %v", out, err)
	}
	// A question waiting for an answer keeps the 30-minute window: it is told again if still unanswered.
	q := prompts.SuperviseEntry{ID: "todo_question", Last: "Which branch?", Ask: "Which branch should I use?"}
	needs := superviseSignal{Todo: q.ID, Kind: sigWorkerInput, Report: upReportQuestion, Key: "card-1"}
	if n := reserve(q, needs, now); n != 1 {
		t.Fatal("needs_you not told")
	}
	if n := reserve(q, needs, now.Add(10*time.Minute)); n != 0 {
		t.Fatal("needs_you told twice within the window")
	}
	if n := reserve(q, needs, now.Add(31*time.Minute)); n != 1 {
		t.Fatal("an unanswered question was not told again after the window")
	}
}

func TestOverdueDedupAllowsANewScopeClock(t *testing.T) {
	s, _ := newQuietServiceOn(t, &memStore{})
	e := prompts.SuperviseEntry{ID: "todo_overdue", Last: "Waiting for evidence."}
	g := superviseSignal{Todo: e.ID, Kind: sigCheckDue, Key: "brief@clock-one"}
	now := time.Now()
	for i, want := range []int{1, 0, 1} {
		if i == 2 {
			g.Key = "brief@clock-two"
		}
		out, _, _, err := s.reserveSupervision(context.Background(), []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(time.Duration(i)*time.Hour))
		if err != nil || len(out) != want {
			t.Fatalf("clock %s: %d entries, %v; want %d", g.Key, len(out), err, want)
		}
	}
}

// Merging: after a supervision message went to a conversation, routine signals for it wait out the cooldown and then
// go together; a conversation told nothing recently is not held; another conversation is not held by this one's.
func TestRoutineSignalsForOneConversationWaitOutTheCooldownTogether(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	const cooldown = 10 * time.Minute
	s := &Service{}
	s.supervise.init()
	first := map[string][]superviseSignal{"lead": {{Todo: "todo_a", Kind: sigWorkerStopped, Key: "a1", At: now}}}
	if order := s.gateDigestBatches([]string{"lead"}, first, now, 0, cooldown, actsOnNoCompletion); !slices.Equal(order, []string{"lead"}) {
		t.Fatalf("a conversation told nothing recently was held: %v", order)
	}
	s.toldRecipient("lead", now)

	at := now.Add(2 * time.Minute)
	groups := map[string][]superviseSignal{
		"lead":  {{Todo: "todo_b", Kind: sigWorkerStopped, Key: "b1", At: at}},
		"other": {{Todo: "todo_c", Kind: sigWorkerInput, Key: "c1", At: at}},
	}
	if order := s.gateDigestBatches([]string{"lead", "other"}, groups, at, 0, cooldown, actsOnNoCompletion); !slices.Equal(order, []string{"other"}) {
		t.Fatalf("released %v, want only the conversation not told recently", order)
	}
	at = at.Add(time.Minute)
	groups = map[string][]superviseSignal{"lead": {{Todo: "todo_d", Kind: sigWorkerStopped, Key: "d1", At: at}}}
	if order := s.gateDigestBatches([]string{"lead"}, groups, at, 0, cooldown, actsOnNoCompletion); len(order) != 0 {
		t.Fatalf("a second routine signal within the cooldown went out: %v", order)
	}
	due := now.Add(cooldown)
	var held []superviseSignal
	for _, g := range s.supervise.Pending {
		if g.BatchTo != "lead" || !g.BatchUntil.Equal(due) {
			t.Fatalf("held signal without the cooldown deadline: %+v", g)
		}
		held = append(held, g)
	}
	if len(held) != 2 {
		t.Fatalf("held %d signals, want 2", len(held))
	}
	// The scheduler does not wake before the deadline.
	if wait, ok := digestWait(at, held, shortSuperviseTimings); !ok || wait != due.Sub(at) {
		t.Fatalf("digest due in %v (%v), want %v", wait, ok, due.Sub(at))
	}
	// At the deadline both go as one message.
	groups = map[string][]superviseSignal{"lead": held}
	if order := s.gateDigestBatches([]string{"lead"}, groups, due, 0, cooldown, actsOnNoCompletion); !slices.Equal(order, []string{"lead"}) || len(groups["lead"]) != 2 {
		t.Fatalf("at the deadline: order %v, group %v", order, groups["lead"])
	}
	if len(s.supervise.Pending) != 0 || !s.supervise.Batch["lead"].IsZero() {
		t.Fatalf("released conversation still holds: pending=%v batch=%v", s.supervise.Pending, s.supervise.Batch)
	}
}

// The cooldown's default: ten minutes in production, five times the shortest spacing where a test shortened it.
func TestRoutineCooldownDefault(t *testing.T) {
	if got := (superviseTimings{gather: superviseGather, every: superviseEvery, urgent: superviseUrgentEvery}).routineCooldown(); got != 10*time.Minute {
		t.Fatalf("production cooldown %v", got)
	}
	if got := shortSuperviseTimings.routineCooldown(); got != 5*shortSuperviseTimings.urgent {
		t.Fatalf("short cooldown %v", got)
	}
	if got := (superviseTimings{every: time.Hour, urgent: time.Hour, cooldown: time.Second}).routineCooldown(); got != time.Second {
		t.Fatalf("explicit cooldown %v", got)
	}
}

func TestRoutineBatchSchedulingPreservesDeliveryRetry(t *testing.T) {
	s := &Service{}
	s.supervise.init()
	g := superviseSignal{Todo: "todo_retry", Kind: sigWorkerStopped, Key: "idle", At: time.Now().Add(-time.Hour)}
	s.supervise.Pending[g.id()] = g
	s.supervise.mu.Lock()
	s.retryDigestLocked(time.Hour)
	deadline := s.supervise.TimerAt
	s.supervise.mu.Unlock()
	t.Cleanup(func() { s.supervise.Timer.Stop() })
	s.supervise.mu.Lock()
	s.supervise.EnsureScheduledLocked(time.Now(), s.scheduleDigestLocked)
	s.supervise.mu.Unlock()
	if !s.supervise.TimerAt.Equal(deadline) {
		t.Fatalf("batch scheduling overrode delivery backoff: got %v, want %v", s.supervise.TimerAt, deadline)
	}
}

func TestDisablingOptionalBatchReleasesPendingRoutineSignals(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	shortSupervise(t, s)
	setSettings(t, s, func(v *Settings) { v.SupervisionBatchMinutes = ptr(60) })
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "optional", Detail: "routine detail", Minutes: 50}
	s.queueSignal(g)
	waitFor(t, "the optional batch", func() bool {
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		return !s.supervise.Pending[g.id()].BatchUntil.IsZero()
	})
	setSettings(t, s, func(v *Settings) { v.SupervisionBatchMinutes = ptr(0) })
	s.rescheduleSupervision()
	waitFor(t, "the disabled batch to be released", func() bool { return len(assistantSendsTo(f, "conv1")) == 1 })
}

// Urgent signals: needs_you, failed, cards, the owner's decisions and a parked task whose time came never wait for
// the cooldown, and release what waits for the same conversation with them.

func TestQuestionAndBlockedReportsRemainImmediateAndRepeatAfterTheShortWindow(t *testing.T) {
	for _, report := range []string{upReportQuestion, upReportBlocked} {
		t.Run(report, func(t *testing.T) {
			s, _ := newQuietServiceOn(t, &memStore{})
			s.supervise.init()
			now := time.Now()
			e := prompts.SuperviseEntry{ID: "todo_report", Said: "Waiting for an answer."}
			g := superviseSignal{Todo: e.ID, Kind: sigWorkerInput, Report: report, Key: "report-one", At: now}
			for _, c := range []struct {
				after time.Duration
				want  int
			}{{0, 1}, {10 * time.Minute, 0}, {31 * time.Minute, 1}} {
				out, _, _, err := s.reserveSupervision(context.Background(), []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(c.after))
				if err != nil || len(out) != c.want {
					t.Fatalf("after %v: %d entries, %v; want %d", c.after, len(out), err, c.want)
				}
			}
			s.toldRecipient("lead", now)
			groups := map[string][]superviseSignal{"lead": {g}}
			if order := s.gateDigestBatches([]string{"lead"}, groups, now, 0, 10*time.Minute, actsOnNoCompletion); !slices.Equal(order, []string{"lead"}) {
				t.Fatalf("decision report waited for cooldown: %v", order)
			}
			if wait, ok := digestWait(now, []superviseSignal{g}, shortSuperviseTimings); !ok || wait != 0 {
				t.Fatalf("decision report waited: %v, %v", wait, ok)
			}
		})
	}
}

// End to end: a worker that stopped is heard in the main conversation at once, though a supervision message went there
// just before and the routine cooldown is an hour; so is the next one.
func TestCompletionReportsReachTheMainConversationWithinItsCooldown(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	shortSupervise(t, s)
	s.superviseTimes.cooldown = time.Hour
	s.queueSignal(superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "start-1", Detail: "start failed once"})
	waitFor(t, "the first message", func() bool { return len(assistantSendsTo(f, "conv1")) == 1 })
	for i, detail := range []string{"finished the fix", "finished the follow-up"} {
		s.queueSignal(superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: detail, Detail: detail})
		waitFor(t, detail, func() bool { return len(assistantSendsTo(f, "conv1")) == i+2 })
		if text, _ := lastSendTo(f, "conv1")["text"].(string); !strings.Contains(text, detail) || !hasSignal(text, sigWorkerStopped) {
			t.Fatalf("message %d is not the completion report %q:\n%s", i+2, detail, text)
		}
	}
}
