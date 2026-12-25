package assistant

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDigestWaitWithBatchUsesTheRecipientDeadline(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	stop := superviseSignal{Kind: sigWorkerStopped, At: now.Add(-time.Minute), BatchUntil: now.Add(time.Hour)}
	if wait, ok := digestWaitWithBatch(now, []superviseSignal{stop}, shortSuperviseTimings, time.Hour); !ok || wait != time.Hour {
		t.Fatalf("routine stop should wait for its recipient deadline, got %v, %v", wait, ok)
	}
	stop.Session = "worker"
	if wait, ok := digestWaitWithBatch(now, []superviseSignal{stop}, shortSuperviseTimings, time.Hour); !ok || wait != 0 {
		t.Fatalf("direct review should ignore the recipient deadline, got %v, %v", wait, ok)
	}
}

func TestSupervisionBatchAnchorsFirstRoutineSignal(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	s := &Service{}
	s.supervise.init()
	first := superviseSignal{Todo: "first", Kind: sigWorkerStopped, Key: "one", At: now.Add(-2 * time.Minute)}
	second := superviseSignal{Todo: "second", Kind: sigWorkerStopped, Key: "two", At: now.Add(-time.Minute)}
	groups := map[string][]superviseSignal{"recipient": {first, second}}
	if order := s.gateDigestBatches([]string{"recipient"}, groups, now, 45*time.Minute, 0, actsOnNoCompletion); len(order) != 0 {
		t.Fatalf("routine batch released early: %v", order)
	}
	want := first.At.Add(45 * time.Minute)
	if got := s.supervise.Batch["recipient"]; !got.Equal(want) {
		t.Fatalf("deadline = %v, want first signal anchor %v", got, want)
	}
	if len(s.supervise.Pending) != 2 {
		t.Fatalf("held %d signals, want 2", len(s.supervise.Pending))
	}
	for _, g := range s.supervise.Pending {
		if g.BatchTo != "recipient" || !g.BatchUntil.Equal(want) {
			t.Errorf("held signal lost its recipient deadline: %+v", g)
		}
	}
}

func TestSupervisionBatchRecipientsHaveIndependentDeadlines(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	s := &Service{}
	s.supervise.init()
	s.supervise.Batch["due"] = now.Add(-time.Second)
	s.supervise.Batch["later"] = now.Add(time.Hour)
	groups := map[string][]superviseSignal{
		"due":   {{Todo: "due-task", Kind: sigWorkerStopped, Key: "due", At: now.Add(-time.Hour)}},
		"later": {{Todo: "later-task", Kind: sigWorkerStopped, Key: "later", At: now.Add(-time.Hour)}},
	}
	order := s.gateDigestBatches([]string{"due", "later"}, groups, now, time.Hour, 0, actsOnNoCompletion)
	if !slices.Equal(order, []string{"due"}) {
		t.Fatalf("released recipients = %v, want only due", order)
	}
	if len(groups["due"]) != 1 || len(s.supervise.Pending) != 1 {
		t.Fatalf("wrong release/hold: groups=%v pending=%v", groups, s.supervise.Pending)
	}
	held := s.supervise.Pending["later-task|"+sigWorkerStopped]
	if held.BatchTo != "later" || !held.BatchUntil.Equal(now.Add(time.Hour)) {
		t.Fatalf("the other recipient's deadline changed: %+v", held)
	}
}

func TestSupervisionBatchImmediateReleasesWholeRecipientDigest(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	shortSupervise(t, s)
	setSettings(t, s, func(v *Settings) { v.SupervisionBatchMinutes = ptr(60) })
	routine := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "routine-batch", Detail: "routine detail", Minutes: 50}
	s.queueSignal(routine)
	waitFor(t, "the routine signal to be held", func() bool {
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		return !s.supervise.Pending[routine.id()].BatchUntil.IsZero()
	})
	if got := len(assistantSendsTo(f, "conv1")); got != 0 {
		t.Fatalf("routine signal was not batched: %d sends", got)
	}
	s.queueSignal(superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "immediate-failed", Detail: "start failed"})
	waitFor(t, "the mixed immediate digest", func() bool { return len(assistantSendsTo(f, "conv1")) == 1 })
	send := lastSendTo(f, "conv1")
	text, _ := send["text"].(string)
	for _, want := range []string{"routine detail", "start failed"} {
		if !strings.Contains(text, want) {
			t.Errorf("mixed digest lacks %q:\n%s", want, text)
		}
	}
	for _, kind := range []string{sigWorkerStopped, sigWorkerFault} {
		if !hasSignal(text, kind) {
			t.Errorf("mixed digest lacks the signal %q:\n%s", kind, text)
		}
	}
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	if len(s.supervise.Pending) != 0 || !s.supervise.Batch["conv1"].IsZero() {
		t.Fatalf("released recipient still has batch state: pending=%v batch=%v", s.supervise.Pending, s.supervise.Batch)
	}
}

// With nothing configured, ordinary turn ends wait the routine window and go out as one message; a fault goes at once
// and takes the held ones along.
func TestRoutineSupervisionSignalsMakeOneWakeAndAFaultGoesAtOnce(t *testing.T) {
	s, f, first := newSupervisedService(t)
	second := planWithTool(t, s, f, map[string]any{"title": "Second", "prompt": "Do more.", "machine": "box", "cwd": "/code/app", "done_when": []string{"Done"}})
	ctx := t.Context()
	freezeDigestTimers(ctx, s)
	setSuperviseTimingsForTest(s, superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour})
	stop := func(todo Todo, detail string, at time.Time) {
		s.queueSignal(superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: detail, Detail: detail, Minutes: 50, At: at})
		s.sendDigest(ctx)
	}
	sends := func() []map[string]any { return assistantSendsTo(f, "conv1") }

	stop(first, "first turn ended", time.Now())
	stop(second, "second turn ended", time.Now())
	if got := len(sends()); got != 0 {
		t.Fatalf("routine updates inside their window woke the supervisor %d times", got)
	}
	s.queueSignal(superviseSignal{Todo: first.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "failed", Detail: "start failed", At: time.Now()})
	s.sendDigest(ctx)
	if got := len(sends()); got != 1 {
		t.Fatalf("a fault made %d wakes, want one at once", got)
	}
	text, _ := sends()[0]["text"].(string)
	for _, want := range []string{"first turn ended", "second turn ended", "start failed"} {
		if !strings.Contains(text, want) {
			t.Errorf("the fault's message lacks %q", want)
		}
	}

	stop(second, "third turn ended", time.Now())
	stop(first, "fourth turn ended", time.Now().Add(-time.Hour-time.Second)) // its window has ended
	if got := len(sends()); got != 2 {
		t.Fatalf("an ended window made %d wakes in all, want 2", got)
	}
	text, _ = sends()[1]["text"].(string)
	for _, want := range []string{"third turn ended", "fourth turn ended"} {
		if !strings.Contains(text, want) {
			t.Errorf("the window's message lacks %q", want)
		}
	}
}

func TestSupervisionBatchDueDigestsUseExistingBusyQueue(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	shortSupervise(t, s)
	recipient := "conv1"
	list := func(status string) []proto.Session {
		rows := []proto.Session{{SessionID: recipient, MachineID: "server", Assistant: true, Status: status}}
		f.setSessions("server", rows...)
		return rows
	}
	setSettings(t, s, func(v *Settings) { v.SupervisionBatchMinutes = ptr(1) })
	list(proto.StatusWorking)
	deliverTestSignals(s, superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "batch-one", To: recipient, At: time.Now().Add(-2 * time.Minute), Minutes: 50})
	deliverTestSignals(s, superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Key: "batch-two", To: recipient, At: time.Now().Add(-2 * time.Minute)})
	if n := s.queuedFor(recipient); n != 1 || len(assistantSendsTo(f, recipient)) != 0 {
		t.Fatalf("two due batches made %d queued messages and %d sends; want one queued, no sends", n, len(assistantSendsTo(f, recipient)))
	}
	s.drainRelays("server", list(proto.StatusIdle))
	waitFor(t, "the one merged supervision round", func() bool { return len(assistantSendsTo(f, recipient)) == 1 })
	settleService(t, s)
	send := lastSendTo(f, recipient)
	text, _ := send["text"].(string)
	for _, kind := range []string{sigWorkerStopped, sigWorkerFault} {
		if !hasSignal(text, kind) {
			t.Errorf("merged queued digest lacks the signal %q:\n%s", kind, text)
		}
	}
	if got := len(assistantSendsTo(f, recipient)); got != 1 {
		t.Fatalf("busy recipient received %d wakeups, want exactly 1", got)
	}
}

func TestSupervisionBatchIntervalValidation(t *testing.T) {
	for _, test := range []struct {
		minutes int
		want    time.Duration
	}{{0, 0}, {45, 45 * time.Minute}, {1440, 1440 * time.Minute}, {-1, 0}, {1441, 0}} {
		v := Settings{SupervisionBatchMinutes: &test.minutes}
		if got := time.Duration(supervisionBatchMinutesOf(v)) * time.Minute; got != test.want {
			t.Errorf("%d minutes: got %v, want %v", test.minutes, got, test.want)
		}
	}
	if got := supervisionBatchMinutesOf(Settings{}); got != 0 {
		t.Fatalf("unset default = %d, want 0", got)
	}
}

// hasSignal: a supervision message names kind in a to-do's signal line (signal=kind, or signals=a, kind, b).
func hasSignal(text, kind string) bool {
	return regexp.MustCompile(`signals?=(?:[a-z_]+, )*` + kind + `\b`).MatchString(text)
}

func actsOnNoCompletion(string) bool { return false }

// A completion report goes to the main conversation at once, past its routine cooldown, and takes what was held for it
// along; the same report to any other conversation still waits out that conversation's cooldown, and a batch interval
// the owner set holds it for every conversation.
func TestCompletionReportsSkipTheMainConversationsCooldown(t *testing.T) {
	now := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	const cooldown = 10 * time.Minute
	acts := func(to string) bool { return to == "main" }
	s := &Service{}
	s.supervise.init()
	for _, to := range []string{"main", "side"} {
		s.toldRecipient(to, now.Add(-time.Minute))
	}
	earlier := superviseSignal{Todo: "todo_earlier", Kind: sigWorkerStopped, Key: "e", At: now.Add(-30 * time.Second),
		BatchTo: "main", BatchUntil: now.Add(time.Hour)}
	s.supervise.Pending[earlier.id()] = earlier
	done := func(todo string) superviseSignal {
		return superviseSignal{Todo: todo, Kind: sigWorkerStopped, Key: todo, At: now}
	}
	groups := map[string][]superviseSignal{"main": {done("todo_main")}, "side": {done("todo_side")}}
	order := s.gateDigestBatches([]string{"main", "side"}, groups, now, 0, cooldown, acts)
	if !slices.Equal(order, []string{"main"}) {
		t.Fatalf("released %v, want the main conversation", order)
	}
	if got := groups["main"]; len(got) != 2 || !slices.ContainsFunc(got, func(g superviseSignal) bool { return g.Todo == "todo_earlier" }) {
		t.Fatalf("what was held for the main conversation did not go with its completion report: %+v", got)
	}
	held := s.supervise.Pending["todo_side|"+sigWorkerStopped]
	if held.BatchTo != "side" || !held.BatchUntil.Equal(now.Add(-time.Minute).Add(cooldown)) {
		t.Fatalf("another conversation's completion skipped its cooldown: %+v", held)
	}
	batched := map[string][]superviseSignal{"main": {done("todo_batched")}}
	if order := s.gateDigestBatches([]string{"main"}, batched, now, 45*time.Minute, cooldown, acts); len(order) != 0 {
		t.Fatalf("a completion report skipped the owner's batch interval: %v", order)
	}
}

// Each conversation's routine signals are spaced by that conversation's last message only: a message to one holds
// nothing of another's.
func TestNoRecipientWaitsForAnotherRecipientsMessage(t *testing.T) {
	now := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	s := &Service{}
	s.supervise.init()
	s.toldRecipient("side-1", now)
	routine := superviseSignal{Todo: "todo_r", Kind: sigWorkerStopped, Key: "r", At: now.Add(-time.Minute)}
	groups := map[string][]superviseSignal{"side-1": {routine}, "side-2": {routine}}
	if order := s.gateDigestBatches([]string{"side-1", "side-2"}, groups, now, 0, 10*time.Minute, actsOnNoCompletion); !slices.Equal(order, []string{"side-2"}) {
		t.Fatalf("released %v, want only the conversation told nothing recently", order)
	}
	if wait, ok := digestWait(now, []superviseSignal{routine}, shortSuperviseTimings); !ok || wait != 0 {
		t.Fatalf("a gathered signal waited %v for a message another recipient got", wait)
	}
}

func TestMainCheckDueSignalsBatchAndDeduplicateWhileUrgentSignalsBypass(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	const cooldown = 10 * time.Minute
	acts := func(to string) bool { return to == "main" }
	s := &Service{}
	s.supervise.init()
	s.toldRecipient("main", now.Add(-time.Minute))

	staleCheck := superviseSignal{Todo: "todo_a", Kind: sigCheckDue, Key: "check-1", Epoch: 1, At: now.Add(-30 * time.Second), Session: "s1", Detail: "old check"}
	otherCheck := superviseSignal{Todo: "todo_b", Kind: sigCheckDue, Key: "check-b", Epoch: 1, At: now.Add(-15 * time.Second), Detail: "second check"}
	groups := map[string][]superviseSignal{"main": {staleCheck, otherCheck}}
	if order := s.gateDigestBatches([]string{"main"}, groups, now, 0, cooldown, acts); len(order) != 0 {
		t.Fatalf("routine check_due bypassed Main cooldown: %v", order)
	}
	if len(s.supervise.Pending) != 2 {
		t.Fatalf("pending = %d, want 2 held check_due signals", len(s.supervise.Pending))
	}

	// A fresher check_due for todo_a and an urgent worker_input arrive: urgent releases immediately,
	// merges held signals, and deduplicates todo_a's stale check_due in favor of the fresher one.
	freshCheck := superviseSignal{Todo: "todo_a", Kind: sigCheckDue, Key: "check-2", Epoch: 1, At: now, Detail: "fresh check"}
	urgent := superviseSignal{Todo: "todo_c", Kind: sigWorkerInput, Report: upReportQuestion, Key: "ask-1", At: now, Detail: "Need approval"}
	groups = map[string][]superviseSignal{"main": {freshCheck, urgent}}
	order := s.gateDigestBatches([]string{"main"}, groups, now, 0, cooldown, acts)
	if !slices.Equal(order, []string{"main"}) {
		t.Fatalf("urgent signal did not release immediately: %v", order)
	}
	released := groups["main"]
	var checksA []superviseSignal
	hasB, hasUrgent := false, false
	for _, g := range released {
		switch {
		case g.Todo == "todo_a" && g.Kind == sigCheckDue:
			checksA = append(checksA, g)
		case g.Todo == "todo_b" && g.Kind == sigCheckDue:
			hasB = true
		case g.Todo == "todo_c" && g.Kind == sigWorkerInput:
			hasUrgent = true
		}
	}
	if len(checksA) != 1 || checksA[0].Key != "check-2" || !hasB || !hasUrgent {
		t.Fatalf("released batch = %+v, want deduped todo_a(check-2) + todo_b + urgent todo_c", released)
	}

	// Verify ready_for_main_closeout and worker_fault also bypass batching immediately.
	for _, kind := range []string{sigWorkerFault, sigMainCloseout, sigWorkerInput} {
		g := superviseSignal{Todo: "todo_u", Kind: kind, Key: "k", At: now}
		if !supervisionBatchImmediate(g) {
			t.Errorf("%s should bypass batching immediately", kind)
		}
	}
	if supervisionBatchImmediate(superviseSignal{Todo: "todo_r", Kind: sigCheckDue, Key: "k", At: now}) {
		t.Fatal("check_due must not bypass batching")
	}
}

func digestWaitWithBatch(now time.Time, pending []superviseSignal, p superviseTimings, batch time.Duration) (time.Duration, bool) {
	return supervision.WaitForDigest(now, pending, queueTiming(p, batch))
}

func (s *Service) gateDigestBatches(order []string, groups map[string][]superviseSignal, now time.Time, interval, cooldown time.Duration, actsOnCompletion func(string) bool) []string {
	policy := queueTiming(s.superviseTimings(), interval)
	policy.Cooldown = cooldown
	return s.supervise.GateBatches(order, groups, now, &s.supervise.mu, policy, actsOnCompletion)
}

// toldRecipient notes that a supervision message went in or queued for conversation to at now.
func (s *Service) toldRecipient(to string, now time.Time) {
	b := &s.supervise
	b.mu.Lock()
	b.ToldRecipient(to, now)
	b.mu.Unlock()
}

func TestLeaderWaitsHoldsRoutineNewsAndDeliversMidTurnFaultAtOnce(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "alpha", "beta")
	_, lead := attach(t, s, f, root.ID)
	ctx := t.Context()
	freezeDigestTimers(ctx, s)
	setSuperviseTimingsForTest(s, superviseTimings{gather: 15 * time.Second, every: 2 * time.Minute, urgent: 2 * time.Minute, cooldown: 10 * time.Minute})
	target := supervision.LeaderTarget{Machine: lead.MachineID, Session: lead.SessionID}
	ref := leaderRef(lead.MachineID, lead.SessionID)
	run := &digestRun{s: s}
	now := time.Now()

	// 1. Supervisor is actively working: routine news waits (no mid-turn barge), bounded by routineCooldown.
	f.setSessions(lead.MachineID,
		proto.Session{SessionID: lead.SessionID, MachineID: lead.MachineID, Status: proto.StatusWorking},
		proto.Session{SessionID: parts[0].Agents[0].SessionID, MachineID: "box", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Minute)},
		proto.Session{SessionID: parts[1].Agents[0].SessionID, MachineID: "box", Status: proto.StatusIdle, TurnError: "beta hit a time-limited block", UpdatedAt: now},
	)
	if !run.LeaderWaits(ctx, target, now.Add(-time.Minute), now) {
		t.Fatal("expected routine signal to wait while supervisor is working")
	}
	if run.LeaderWaits(ctx, target, now.Add(-11*time.Minute), now) {
		t.Fatal("expected wait to stop after routineCooldown cap")
	}

	// End-to-end Dispatch check while supervisor is working:
	// - routine worker_stopped is held (does not barge mid-turn)
	// - urgent worker_fault raised mid-turn goes at once and carries the held worker_stopped along
	s.reviewStoppedWorkers(ctx, todoNow(s, parts[0].ID))
	edit := s.todos.Edit()
	p0 := edit.Item(parts[0].ID)
	p0.CreatedAt = now.Add(-5 * time.Minute)
	p0.Agents[0].LinkedAt = now.Add(-5 * time.Minute)
	edit.Close()
	beforeSends := len(sendsTo(f, lead.MachineID, lead.SessionID))
	s.queueSignal(superviseSignal{Todo: parts[0].ID, Kind: sigWorkerStopped, Machine: "box", Session: parts[0].Agents[0].SessionID, Key: "stop-mid-turn", Detail: "alpha finished", At: now.Add(-time.Minute)})
	s.sendDigest(ctx)
	if got := len(sendsTo(f, lead.MachineID, lead.SessionID)); got != beforeSends {
		t.Fatalf("routine worker_stopped barged mid-turn into working supervisor: %d sends (before %d)", got, beforeSends)
	}
	s.queueSignal(superviseSignal{Todo: parts[1].ID, Kind: sigWorkerFault, FaultKind: "turn_error", Machine: "box", Session: parts[1].Agents[0].SessionID, Key: "fault-mid-turn", Detail: "beta hit a time-limited block", At: now})
	s.sendDigest(ctx)
	after := sendsTo(f, lead.MachineID, lead.SessionID)
	if len(after) != beforeSends+1 {
		t.Fatalf("urgent worker_fault raised mid-turn did not deliver at once: got %d sends (before %d)", len(after), beforeSends)
	}
	msg := after[len(after)-1]
	if !strings.Contains(msg, parts[1].ID) || !strings.Contains(msg, parts[0].ID) {
		t.Fatalf("mid-turn fault delivery did not include fault and held stop:\n%s", msg)
	}

	// 2. Supervisor is idle and was told 1m ago (< 3m leaderSpacing) with 2 open supervised subtasks:
	// routine worker_stopped (even with Session set / WorkerReview=true) waits for 3m batching through sendDigest,
	// then releases once 3m passes.
	f.setSessions(lead.MachineID,
		proto.Session{SessionID: lead.SessionID, MachineID: lead.MachineID, Status: proto.StatusIdle},
		proto.Session{SessionID: parts[0].Agents[0].SessionID, MachineID: "box", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Minute)},
		proto.Session{SessionID: parts[1].Agents[0].SessionID, MachineID: "box", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Minute)},
	)
	toldAt := time.Now()
	s.toldRecipient(ref, toldAt)
	if !run.LeaderWaits(ctx, target, toldAt.Add(30*time.Second), toldAt.Add(time.Minute)) {
		t.Fatal("expected routine worker_stopped to batch within 3m leaderSpacing for multi-subtask supervisor")
	}
	if run.LeaderWaits(ctx, target, toldAt.Add(30*time.Second), toldAt.Add(3*time.Minute)) {
		t.Fatal("expected routine signal to release after 3m leaderSpacing")
	}
	beforeSpaced := len(sendsTo(f, lead.MachineID, lead.SessionID))
	s.queueSignal(superviseSignal{Todo: parts[0].ID, Kind: sigWorkerStopped, Machine: "box", Session: parts[0].Agents[0].SessionID, Key: "stop-spaced", Detail: "alpha spaced", At: toldAt.Add(-time.Minute)})
	s.sendDigest(ctx)
	if got := len(sendsTo(f, lead.MachineID, lead.SessionID)); got != beforeSpaced {
		t.Fatalf("routine worker_stopped skipped 3m leaderSpacing during sendDigest: %d sends (before %d)", got, beforeSpaced)
	}
}
