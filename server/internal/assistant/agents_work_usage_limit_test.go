package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Subscription usage limits in the Agents business (#1710): the turn waits
// for the reset; the CLI goes on by itself or the manager continues it; no push or receipt says it ended meanwhile.

const limitText = "You've hit your session limit · resets 4:20pm (UTC)"

// limitTurn is stopped on a subscription's usage limit, as the lists have it once decorated: its reset known, and
// whether the CLI said it goes on by itself.
func limitTurn(id string, reset time.Time, resumes bool) proto.Session {
	c := apiErrorTurn(id, limitText)
	c.TurnErrorKind, c.TurnErrorResetsAt, c.TurnErrorResumes = proto.TurnErrorUsageLimit, &reset, resumes
	return c
}

func workEvents(s *Service, kind string) int {
	s.work.mu.Lock()
	defer s.work.mu.Unlock()
	n := 0
	for _, e := range s.work.testEvents {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// With its reset known a usage limit is an external wait for it, its line saying when; without, the user's card. It
// is never transient, whatever its words; a gateway's 429 with no subscription limit behind it is as before.
func TestUsageLimitTriage(t *testing.T) {
	now := time.Now()
	reset := now.Add(2 * time.Hour).Truncate(time.Minute)
	for _, tc := range []struct {
		resumes bool
		want    string
	}{{true, "自己接着做"}, {false, "重置"}} {
		w, by, skip := triageRules(limitTurn("s1", reset, tc.resumes), time.UTC, "")
		if skip || by != "rule" || w == nil || w.Phase != proto.WorkBlocked || w.On != proto.WaitExternal || w.ResetsAt == nil ||
			!w.ResetsAt.Equal(reset) || w.Wait != "" || len(w.Questions) != 0 || !managerWaits(w) ||
			!strings.Contains(w.Line, limitClock(reset, time.Now(), time.UTC)) || !strings.Contains(w.Line, tc.want) {
			t.Errorf("resumes %v: %+v %s", tc.resumes, w, by)
		}
	}
	if w, _, _ := triageRules(limitTurn("s1", reset, true), time.UTC, i18n.En); !strings.Contains(w.Line, "by itself at "+limitClock(reset, time.Now(), time.UTC)) {
		t.Errorf("in English: %q", w.Line)
	}

	unknown := limitTurn("s1", reset, false)
	unknown.TurnErrorResetsAt = nil
	w, by, _ := triageRules(unknown, time.UTC, "")
	if w == nil || by != "rule" || w.On != proto.WaitUser || w.ResetsAt != nil || len(w.Questions) != 1 ||
		w.Questions[0].Header != workT("", "header_limit") || !strings.Contains(w.Questions[0].Question, "用量额度") ||
		w.Questions[0].Options[0].Label != "我已处理，继续" || w.Questions[0].Options[1].Label != "暂停该任务" {
		t.Fatalf("no reset known: %+v", w)
	}
	// No reset known, but its CLI said it goes on by itself: no card (its Retry would type into it), no push.
	unknown.TurnErrorResumes = true
	if w, _, _ := triageRules(unknown, time.UTC, ""); w == nil || w.On != proto.WaitExternal || len(w.Questions) != 0 || w.ResetsAt != nil ||
		w.Wait != "" || !managerWaits(w) || !usagelimit.TakenUp(unknown, time.Now()) {
		t.Fatalf("no reset known, goes on by itself: %+v", w)
	}

	c := limitTurn("s1", reset, false)
	c.TurnError = "API Error: 429 rate limit exceeded"
	if turnErrorTransient(c) {
		t.Fatal("a usage limit is never transient")
	}
	gateway := apiErrorTurn("s2", "API Error: Request rejected (429) · upstream quota reached")
	usagelimit.Decorate(&gateway)
	if w, _, _ := triageRules(gateway, time.UTC, ""); gateway.TurnErrorKind != "" || w == nil || w.On != proto.WaitTransient || w.ResetsAt != nil {
		t.Fatalf("a gateway's 429: %q %+v", gateway.TurnErrorKind, w)
	}

	// The time of day when the reset is today, the month and day as well when it is another day (tomorrow morning too).
	at := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		reset time.Time
		want  string
	}{{at.Add(3 * time.Hour), "13:00"}, {at.Add(-time.Minute), "09:59"}, {at.Add(3 * 24 * time.Hour), "03-07 10:00"},
		{at.Add(20 * time.Hour), "03-05 06:00"}} {
		if got := limitClock(tc.reset, at, time.UTC); got != tc.want {
			t.Errorf("limitClock(%v) = %q, want %q", tc.reset, got, tc.want)
		}
	}
	if got := limitClock(at.Add(3*time.Hour), at, time.FixedZone("UTC+8", 8*3600)); got != "21:00" { // 18:00 → 21:00 there
		t.Errorf("in the user's time zone: %q", got)
	}
}

// A usage limit's count is its own: an ordinary wait's never carries into it, nor the other way round.
func TestUsageLimitCountIsItsOwn(t *testing.T) {
	reset := time.Now()
	limit := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: &reset}
	wait := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Wait: "CI 跑完"}
	next := reset.Add(5 * time.Hour)
	later := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: &next}
	refused := proto.Session{}
	for _, tc := range []struct {
		name          string
		last, now     proto.WorkState
		c             proto.Session
		retries, wake int
	}{
		{"limit after limit", limit, limit, refused, 2, 0},
		{"limit after a productive turn", limit, limit, proto.Session{TurnErrorAfterWork: true}, 0, 0},
		{"limit with a later reset", limit, later, refused, 0, 0},
		{"limit after a wait", wait, limit, refused, 0, 0},
		{"wait after a limit", limit, wait, refused, 0, 0},
		{"wait after a wait", wait, wait, refused, 2, 3},
	} {
		e := managerstore.SessionWork{Work: tc.now}
		carryCounts(&e, managerstore.SessionWork{Work: tc.last, Retries: 2, Wakes: 3}, tc.c)
		if e.Retries != tc.retries || e.Wakes != tc.wake {
			t.Errorf("%s: retries %d wakes %d", tc.name, e.Retries, e.Wakes)
		}
	}
}

// An agent waiting for its usage limit to reset makes the task state usage_limit.
// An agent cut off for another reason still makes it interrupted.
func TestUsageLimitTaskState(t *testing.T) {
	now := time.Now()
	limited := limitTurn("s1", now.Add(time.Hour), false)
	limited.State = proto.StateUnread
	cut := apiErrorTurn("s2", "API Error: 503 upstream")
	done := stopped("s3", "改好了")
	done.UpdatedAt = turnEnd.Add(time.Hour)
	if st := taskState(Todo{}, []proto.Session{limited, done}); st != "usage_limit" {
		t.Fatalf("state %q", st)
	}
	if st := taskState(Todo{}, []proto.Session{limited, cut}); st != "interrupted" {
		t.Fatalf("with one cut off: %q", st)
	}
	past := limitTurn("s1", now.Add(-usagelimit.ResumeGrace-time.Minute), false)
	if st := taskState(Todo{}, []proto.Session{past}); st != "interrupted" {
		t.Fatalf("long past its reset: %q", st)
	}
}

func TestGoldenAgentLimitContinue(t *testing.T) {
	golden(t, "agent_limit_continue", prompts.RenderAgentLimitContinue(""))
}

// The wait's wakes end a turn each: a task agent's usage-limit wait is looked at again once, not once per turn; an
// earlier look takes over.
func TestUsageLimitLooksOncePerAgent(t *testing.T) {
	s, _ := newTaskService(t)
	ctx := context.Background()
	at := time.Now().Add(time.Hour)
	for range 5 {
		s.taskTurnEndedAfter(ctx, "box", "s1", at)
	}
	s.taskTurnEndedAfter(ctx, "box", "s1", at.Add(time.Minute)) // a later one: the earlier look sets it if need be
	ref := SessionRef{MachineID: "box", SessionID: "s1"}
	s.tasks.mu.Lock()
	n, got := len(s.tasks.limitLooks), s.tasks.limitLooks[ref]
	s.tasks.mu.Unlock()
	if n != 1 || !got.Equal(at) {
		t.Fatalf("%d looks, at %v", n, got)
	}
	earlier := at.Add(-30 * time.Minute)
	s.taskTurnEndedAfter(ctx, "box", "s1", earlier)
	s.tasks.mu.Lock()
	got = s.tasks.limitLooks[ref]
	s.tasks.mu.Unlock()
	if !got.Equal(earlier) {
		t.Fatalf("the earlier look did not take over: %v", got)
	}
}
