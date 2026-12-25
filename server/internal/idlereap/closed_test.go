package idlereap

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func minutes(n int) *int { return &n }

func TestTheClosedTodoSettingIsReadSafely(t *testing.T) {
	t.Parallel()
	fallback := 3 * time.Minute
	for name, c := range map[string]struct {
		in   *int
		want ClosedTodo
	}{
		"unset keeps the built-in pass": {nil, ClosedTodo{On: true, Idle: fallback}},
		"0 turns it off":                {minutes(0), ClosedTodo{}},
		"a negative value is off":       {minutes(-5), ClosedTodo{}},
		"a value covers every to-do":    {minutes(30), ClosedTodo{On: true, Idle: 30 * time.Minute, Every: true}},
		"a huge value is bounded":       {minutes(1 << 30), ClosedTodo{On: true, Idle: MaxClosedTodoMinutes * time.Minute, Every: true}},
	} {
		if got := ClosedTodoPolicy(c.in, fallback); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	for _, ok := range []*int{nil, minutes(0), minutes(1), minutes(MaxClosedTodoMinutes)} {
		if !ValidClosedTodoMinutes(ok) {
			t.Errorf("%v refused", *ok)
		}
	}
	for _, bad := range []*int{minutes(-1), minutes(MaxClosedTodoMinutes + 1)} {
		if ValidClosedTodoMinutes(bad) {
			t.Errorf("%d accepted", *bad)
		}
	}
}

func TestOnlyClosedTodosAreCovered(t *testing.T) {
	t.Parallel()
	builtIn, every := ClosedTodoPolicy(nil, time.Minute), ClosedTodoPolicy(minutes(5), time.Minute)
	for _, c := range []struct {
		p                        ClosedTodo
		closed, fromConversation bool
		want                     bool
	}{
		{builtIn, true, true, true}, {builtIn, true, false, false}, {builtIn, false, true, false},
		{every, true, false, true}, {every, false, false, false}, {every, false, true, false},
	} {
		if got := c.p.Covers(c.closed, c.fromConversation); got != c.want {
			t.Errorf("%+v closed=%v conversation=%v: %v", c.p, c.closed, c.fromConversation, got)
		}
	}
}

func TestTheAuditSaysWhyAndThatTheTranscriptStays(t *testing.T) {
	t.Parallel()
	p := ClosedTodoPolicy(minutes(10), time.Minute)
	now := time.Unix(100_000, 0)
	got := p.Audit("todo_1", now.Add(-time.Hour), now.Add(-25*time.Minute-time.Millisecond), now)
	want := "closed to-do todo_1 (idle 25m0s, threshold 10m0s; transcript kept, a message resumes it)"
	if got != want {
		t.Fatalf("audit = %q, want %q", got, want)
	}
	if got := p.Audit("todo_1", now.Add(-time.Hour), time.Time{}, now); !strings.Contains(got, "idle 1h0m0s") {
		t.Fatalf("idle since the closing when nothing happened after it: %q", got)
	}
}

func TestSightingsTellAStopFromAResume(t *testing.T) {
	t.Parallel()
	seen := Sightings[string]{}
	closed := time.Unix(1_000, 0)
	now := closed.Add(time.Hour)

	if w := seen.See("a", closed, true, false, now); w.Stopped || !w.Running.IsZero() {
		t.Fatalf("a launch is neither a stop nor a run: %+v", w)
	}
	if w := seen.See("a", closed, false, true, now); w.Running != now || w.Resumed {
		t.Fatalf("first sight running: %+v", w)
	}
	if w := seen.See("a", closed, false, true, now.Add(time.Minute)); w.Running != now {
		t.Fatalf("running counts from the first sight: %+v", w)
	}
	seen.Stop("a", now.Add(2*time.Minute))
	if w := seen["a"]; !w.Stopped || !w.Running.IsZero() || w.LastStop != now.Add(2*time.Minute) {
		t.Fatalf("stopped by the pass: %+v", w)
	}
	if w := seen.See("a", closed, false, true, now.Add(3*time.Minute)); !w.Resumed || w.Running != now.Add(3*time.Minute) {
		t.Fatalf("running again after a stop is a resume: %+v", w)
	}
	if w := seen.See("a", closed.Add(time.Hour), false, true, now.Add(4*time.Minute)); w.Resumed || w.Stopped || !w.LastStop.IsZero() {
		t.Fatalf("a to-do closed again starts over: %+v", w)
	}
	if w := seen.See("b", closed, false, false, now); !w.Stopped || w.Resumed {
		t.Fatalf("seen stopped: %+v", w)
	}
	if len(seen) != 2 {
		t.Fatalf("sightings: %v", seen)
	}
}

func TestSessionRecoveringPreventsPermanentSkipAfterRestart(t *testing.T) {
	t.Parallel()
	seen := Sightings[string]{}
	closed := time.Unix(1_000, 0)
	now := closed.Add(time.Hour)

	for name, sess := range map[string]proto.Session{
		"starting":           {Starting: true},
		"interrupted":        {Status: proto.StatusInterrupted},
		"working_no_pane":    {Status: proto.StatusWorking},
		"unknown_no_pane":    {Status: proto.StatusUnknown},
		"stop_restart":       {Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopRestart}},
		"stop_resume_failed": {Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopResumeFailed}},
	} {
		if !SessionRecovering(sess) {
			t.Errorf("%s: SessionRecovering = false, want true", name)
		}
		key := "agent-" + name
		if w := seen.See(key, closed, SessionRecovering(sess), false, now); w.Stopped || w.Resumed {
			t.Errorf("%s: recovering session poisoned Stopped/Resumed: %+v", name, w)
		}
		if w := seen.See(key, closed, false, true, now.Add(time.Minute)); w.Resumed || w.Running != now.Add(time.Minute) {
			t.Errorf("%s: recovered session marked Resumed permanently: %+v", name, w)
		}
	}

	if SessionRecovering(proto.Session{Status: proto.StatusOffline}) {
		t.Fatal("plain offline session should not count as recovering")
	}
	if SessionRecovering(proto.Session{Status: proto.StatusIdle, PaneID: "w1:p1"}) {
		t.Fatal("idle running session should not count as recovering")
	}
}
