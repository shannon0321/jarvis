package assistant

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnpush"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/dialogwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The finished push's decision and the unified states (fleet_push.go, fleet.go), moved from the hub's tests.

// newTurnTracker is the finished push's tracker as the manager makes it (turnsBook).
func newTurnTracker() *turnpush.Tracker {
	return turnpush.New(turnpush.Dependencies{Child: completionChild, Background: backgroundRunning})
}

// markStates is fillStateMarks with the machine's whole list.
func (s *Service) markStates(machine string, list []proto.Session, now time.Time) {
	s.fillStateMarks(machine, list, now, true)
}

func TestTurnTracker(t *testing.T) {
	t0 := time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	done := proto.Session{Status: proto.StatusDone}
	hold := time.Hour

	t.Run("finished and left alone: push with the turn's length", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(90), false)
		v, took := tr.Settle("k", gen, done, false, false, false, at(150), hold)
		if v != turnpush.Push || took != 90*time.Second {
			t.Fatalf("%v %v", v, took)
		}
		// Settled: a second check for the same end does nothing.
		if v, _ := tr.Settle("k", gen, done, false, false, false, at(151), hold); v != turnpush.Stale {
			t.Fatalf("again: %v", v)
		}
	})

	t.Run("seen in herdr (idle) or in the app: no push", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(90), false)
		if v, _ := tr.Settle("k", gen, proto.Session{Status: proto.StatusIdle}, false, false, false, at(150), hold); v != turnpush.Drop {
			t.Fatalf("idle: %v", v)
		}
		tr.Working("k", at(200))
		gen = tr.Ended("k", at(300), false)
		if v, _ := tr.Settle("k", gen, done, true, false, false, at(360), hold); v != turnpush.Drop {
			t.Fatalf("seen: %v", v)
		}
	})

	t.Run("resumed within the delay: same turn, counted from its first start", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		first := tr.Ended("k", at(20), false)
		tr.Working("k", at(30)) // status flickers between tool calls
		if v, _ := tr.Settle("k", first, done, false, false, false, at(80), hold); v != turnpush.Stale {
			t.Fatalf("first end: %v", v)
		}
		gen := tr.Ended("k", at(100), false)
		v, took := tr.Settle("k", gen, done, false, false, false, at(160), hold)
		if v != turnpush.Push || took != 100*time.Second {
			t.Fatalf("%v %v", v, took)
		}
	})

	t.Run("still working at check time: wait for the next end", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(10), false)
		if v, _ := tr.Settle("k", gen, proto.Session{Status: proto.StatusWorking}, false, false, false, at(70), hold); v != turnpush.Stale {
			t.Fatalf("%v", v)
		}
	})

	t.Run("background work: hold, then one push when the woken turn ends", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(30), false)
		busy := proto.Session{Status: proto.StatusDone, Background: []proto.BackgroundTask{{ID: "b1", Kind: "shell"}}}
		if v, _ := tr.Settle("k", gen, busy, false, false, false, at(90), hold); v != turnpush.Hold {
			t.Fatalf("hold: %v", v)
		}
		// The task reports back: Claude works on the report, then finishes.
		tr.Working("k", at(600))
		gen = tr.Ended("k", at(620), false)
		v, took := tr.Settle("k", gen, proto.Session{Status: proto.StatusDone, WokeByTask: true}, false, false, false, at(680), hold)
		if v != turnpush.Push || took != 620*time.Second {
			t.Fatalf("after background: %v %v", v, took)
		}
	})

	t.Run("background that reports back within the delay: the woken turn's end is the push (#4187)", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		first := tr.Ended("k", at(30), true) // stops with a background command running
		// It reports back at once: the agent works on the report and finishes before the first check.
		tr.Working("k", at(40))
		gen := tr.Ended("k", at(50), false)
		if v, _ := tr.Settle("k", first, done, false, false, false, at(90), hold); v != turnpush.Stale {
			t.Fatalf("first end: %v", v)
		}
		v, took := tr.Settle("k", gen, proto.Session{Status: proto.StatusDone, WokeByTask: true}, false, false, false, at(110), hold)
		if v != turnpush.Push || took != 50*time.Second {
			t.Fatalf("woken turn: %v %v", v, took)
		}
	})

	t.Run("running subagent counts as background", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(30), false)
		s := proto.Session{Status: proto.StatusDone, Subagents: []proto.Subagent{{ID: "a", Running: true}}}
		if v, _ := tr.Settle("k", gen, s, false, false, false, at(90), hold); v != turnpush.Hold {
			t.Fatalf("%v", v)
		}
	})

	t.Run("a running workflow counts as background (#2935)", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(30), false)
		s := proto.Session{Status: proto.StatusDone, Workflows: []proto.Workflow{{TaskID: "w1", Status: proto.WorkflowRunning, Running: true}}}
		if v, _ := tr.Settle("k", gen, s, false, false, false, at(90), hold); v != turnpush.Hold {
			t.Fatalf("%v", v)
		}
		// The workflow's notification wakes it; that turn's end is the push.
		tr.Working("k", at(900))
		gen = tr.Ended("k", at(960), false)
		s = proto.Session{Status: proto.StatusDone, WokeByTask: true, Workflows: []proto.Workflow{{TaskID: "w1", Status: proto.WorkflowCompleted}}}
		if v, _ := tr.Settle("k", gen, s, false, false, false, at(1020), hold); v != turnpush.Push {
			t.Fatalf("after the workflow: %v", v)
		}
	})

	t.Run("background that never finishes is given up", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(30), false)
		busy := proto.Session{Status: proto.StatusDone, Background: []proto.BackgroundTask{{ID: "b1"}}}
		if v, _ := tr.Settle("k", gen, busy, false, false, false, at(30).Add(2*hold), hold); v != turnpush.Drop {
			t.Fatalf("%v", v)
		}
	})

	t.Run("a turn woken by a task on its own: no push", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(120), false)
		if v, _ := tr.Settle("k", gen, proto.Session{Status: proto.StatusDone, WokeByTask: true}, false, false, false, at(180), hold); v != turnpush.Drop {
			t.Fatalf("%v", v)
		}
	})

	t.Run("muted, or the assistant already pushed: no push", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("k", at(0))
		gen := tr.Ended("k", at(120), false)
		if v, _ := tr.Settle("k", gen, done, false, true, false, at(180), hold); v != turnpush.Drop {
			t.Fatalf("muted: %v", v)
		}
		tr.Working("k", at(200))
		gen = tr.Ended("k", at(400), false)
		if v, _ := tr.Settle("k", gen, done, false, false, true, at(460), hold); v != turnpush.Drop {
			t.Fatalf("assistant: %v", v)
		}
	})

	t.Run("sessions are independent", func(t *testing.T) {
		tr := newTurnTracker()
		tr.Working("a", at(0))
		tr.Working("b", at(50))
		ga := tr.Ended("a", at(100), false)
		tr.Ended("b", at(100), false)
		if v, took := tr.Settle("a", ga, done, false, false, false, at(160), hold); v != turnpush.Push || took != 100*time.Second {
			t.Fatalf("%v %v", v, took)
		}
	})
}

func TestAgentState(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	idleStop := &proto.SessionCapabilities{StopCause: proto.StopIdle}
	cases := []struct {
		s    proto.Session
		seen time.Time
		want string
	}{
		{proto.Session{Status: proto.StatusBlocked}, time.Time{}, proto.StateNeedsYou},
		{proto.Session{Status: proto.StatusWorking, PendingInteractions: 1}, time.Time{}, proto.StateNeedsYou},
		{proto.Session{Status: proto.StatusWorking}, time.Time{}, proto.StateWorking},
		{proto.Session{Status: proto.StatusDone, UpdatedAt: now}, time.Time{}, proto.StateUnread},
		{proto.Session{Status: proto.StatusDone, UpdatedAt: now}, now.Add(-time.Minute), proto.StateUnread},
		{proto.Session{Status: proto.StatusDone, UpdatedAt: now}, now.Add(time.Second), proto.StateIdle},
		{proto.Session{Status: proto.StatusIdle, UpdatedAt: now}, time.Time{}, proto.StateIdle},
		{proto.Session{Status: proto.StatusOffline}, time.Time{}, proto.StateOffline},
		// an idle stop takes only the process (idlereap): the row stands as it did, unread until it is seen
		{proto.Session{Status: proto.StatusOffline, Capabilities: idleStop, CompletedAt: &now}, now.Add(-time.Minute), proto.StateUnread},
		{proto.Session{Status: proto.StatusOffline, Capabilities: idleStop, CompletedAt: &now}, now, proto.StateIdle},
		{proto.Session{Status: proto.StatusOffline, Capabilities: idleStop, CompletedAt: &now}, now.Add(time.Minute), proto.StateIdle},
		{proto.Session{Status: proto.StatusOffline, Capabilities: idleStop}, time.Time{}, proto.StateIdle},
		// a node restart cut its pane off (node interrupted.go): Not running, its status still offering Continue (#14447)
		{proto.Session{Status: proto.StatusInterrupted, Capabilities: idleStop, CompletedAt: &now}, time.Time{}, proto.StateOffline},
		{proto.Session{Status: proto.StatusInterrupted, PendingInteractions: 1}, time.Time{}, proto.StateNeedsYou},
		{proto.Session{Status: proto.StatusUnknown}, time.Time{}, proto.StateUnknown},
	}
	for i, c := range cases {
		if got := agentState(c.s, c.seen); got != c.want {
			t.Errorf("case %d: %s, want %s", i, got, c.want)
		}
	}
	for _, cause := range []proto.StopCause{
		proto.StopUnknown, proto.StopUser, proto.StopTaskCompleted, proto.StopRestart, proto.StopExit,
		proto.StopResumeFailed, proto.StopCompactFailed, proto.StopUsageLimit, proto.StopTransientError,
	} {
		sess := proto.Session{Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: cause}, CompletedAt: &now}
		if got := agentState(sess, time.Time{}); got != proto.StateOffline {
			t.Errorf("stop cause %q: %s, want offline", cause, got)
		}
	}
}

func TestDecorateInventoryKeepsIdleStoppedSessionUnread(t *testing.T) {
	ft := newFleetTestNoStore(t)
	completed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, agent := range []string{"claude", "codex"} {
		row := proto.Session{
			SessionID: agent + "-example", Agent: agent, Status: proto.StatusOffline,
			Capabilities: &proto.SessionCapabilities{StopCause: proto.StopIdle},
		}
		ft.s.sessionReads.Complete("mac", row.SessionID, completed)
		got := ft.s.decorateInventory("mac", []proto.Session{row}, true)[0]
		if got.State != proto.StateUnread || got.Status != proto.StatusOffline {
			t.Errorf("%s: state/status = %s/%s, want unread/offline", agent, got.State, got.Status)
		}
	}
}

// The task tree replays these same rows. The runtime may report a process exit,
// but only the Manager can project the owner's read state.
func TestHarnessFinishInventoryReplay(t *testing.T) {
	raw, err := os.ReadFile("../../../spec/fixtures/session-rows/finish.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Signal, End string
		Active      bool
		Session     proto.Session
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	ft := newFleetTestNoStore(t)
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ends := map[string]harness.ProcessEnd{"reap": harness.ProcessReaped, "exit": harness.ProcessExitedQuietly, "lost": harness.ProcessLost}
	for _, step := range rows {
		want := step.Session
		engine, _ := harnesspolicy.EngineOf(want.Agent)
		bridge := harness.NewBridge(harness.BridgeHooks{Lifecycle: engine.Lifecycle})
		row := proto.Session{Agent: want.Agent, SessionID: want.SessionID, Status: proto.StatusIdle, AwaitingFirstMessage: want.AwaitingFirstMessage}
		if step.Signal != "" {
			row.Status = bridge.FinishedTurn(step.Signal, true)
		} else if step.Active {
			row.Status = proto.StatusWorking
		}
		if step.End != "" {
			row.Capabilities = &proto.SessionCapabilities{Read: true}
			bridge.ProcessEnded(&row, step.Active, ends[step.End])
		}
		if want.CompletedAt != nil {
			ft.s.sessionReads.Complete("mac", row.SessionID, *want.CompletedAt)
		}
		row.Status = harness.PublishStatus(row.Status)
		profile := runtimeadapter.Profile{Runtime: want.Agent, Agent: want.Agent, Builtin: true, SubagentSeparator: "@",
			ValidID: proto.ValidLifecycleSession, Now: func() time.Time { return at }}
		inventory, _ := profile.Normalize([]proto.Session{row})
		got := ft.s.decorateInventory("mac", inventory, false)[0]
		if want.Capabilities != nil && got.Capabilities.StopCause != want.Capabilities.StopCause {
			t.Errorf("%s: stop cause %q, want %q", want.SessionID, got.Capabilities.StopCause, want.Capabilities.StopCause)
		}
		if got.State != want.State || got.Status != want.Status || got.AwaitingFirstMessage != want.AwaitingFirstMessage || (got.TurnError != "") != (want.TurnError != "") {
			t.Errorf("%s: got %s/%s, waiting=%t, failure=%q", want.SessionID, got.State, got.Status, got.AwaitingFirstMessage, got.TurnError)
		}
	}
}

// Background work is recorded separately from the foreground state.
func TestBackgroundState(t *testing.T) {
	shell := []proto.BackgroundTask{{ID: "b1", Kind: "shell"}}
	running := []proto.Subagent{{ID: "a1", Running: true}}
	cases := []struct {
		name  string
		state string
		s     proto.Session
		want  string
	}{
		{"unread with a background command", proto.StateUnread, proto.Session{Background: shell}, proto.StateIdle},
		{"seen with a background command", proto.StateIdle, proto.Session{Background: shell}, proto.StateIdle},
		{"unknown with a subagent running", proto.StateUnknown, proto.Session{Subagents: running}, proto.StateIdle},
		{"a finished subagent", proto.StateIdle, proto.Session{Subagents: []proto.Subagent{{ID: "a1"}}}, proto.StateIdle},
		{"nothing in the background", proto.StateUnread, proto.Session{}, proto.StateUnread},
		{"needs you first", proto.StateNeedsYou, proto.Session{Background: shell}, proto.StateNeedsYou},
		{"offline", proto.StateOffline, proto.Session{Background: shell}, proto.StateOffline},
		{"the assistant's own tasks", proto.StateIdle, proto.Session{Assistant: true, Background: shell, Subagents: running}, proto.StateIdle},
		// #2935: a turn that ended to wait for its workflow's notification is not done.
		{"unread with a workflow running", proto.StateUnread, proto.Session{Workflows: []proto.Workflow{{TaskID: "w1",
			Status: proto.WorkflowRunning, Running: true}}}, proto.StateIdle},
		{"a workflow that ended", proto.StateUnread, proto.Session{Workflows: []proto.Workflow{{TaskID: "w1",
			Status: proto.WorkflowCompleted}}}, proto.StateUnread},
		{"a stalled workflow", proto.StateIdle, proto.Session{Workflows: []proto.Workflow{{TaskID: "w1",
			Status: proto.WorkflowStalled}}}, proto.StateIdle},
		{"a Monitor watching", proto.StateUnread, proto.Session{Background: []proto.BackgroundTask{{ID: "b2", Kind: "monitor"}}},
			proto.StateIdle},
	}
	for _, c := range cases {
		got, bg := stateWithBackground(c.state, c.s)
		if got != c.want || bg != (got == proto.StateIdle && backgroundRunning(c.s)) {
			t.Errorf("%s: state=%s background=%v", c.name, got, bg)
		}
	}
	if _, bg := stateWithBackground(proto.StateWorking, proto.Session{Background: shell}); bg {
		t.Error("a turn still running with background work is plain working")
	}
	if st, bg := stateWithBackground(proto.StateUnread, proto.Session{Workflows: []proto.Workflow{{TaskID: "w", Running: true}}}); st != proto.StateIdle || !bg {
		t.Errorf("a turn waiting for its workflow: %s %v", st, bg)
	}
}

// What a stopped Agent waits for is worked out as its row is dressed, over whatever its node thought of its commands: a
// row says that its work goes on or what brings it back, never both, and neither while its turn is open.
func TestARowSaysWhatBringsItBack(t *testing.T) {
	s := newFleetTestNoStore(t).s
	now := time.Now()
	next := now.Add(time.Minute)
	row := func(change func(*proto.Session)) proto.Session {
		in := proto.Session{SessionID: "s1", Agent: "agy", AsksRead: true, Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Minute)}
		change(&in)
		out := s.decorateInventory("m1", []proto.Session{in}, true)
		return out[0]
	}
	timer := func(c *proto.Session) { c.Loop = &proto.LoopInfo{Kind: "wakeup", NextAt: next, Prompt: "look again"} }
	runs := func(command string) func(*proto.Session) {
		return func(c *proto.Session) {
			timer(c)
			c.Background = []proto.BackgroundTask{{ID: "b1", Kind: "shell", Command: command, StartedAt: now.Add(-time.Minute)}}
		}
	}
	for _, c := range []struct {
		name           string
		row            func(*proto.Session)
		working, rests bool
		wait           string
		more           int
	}{
		{"it set a timer", timer, false, false, assistantwire.TodoWaitKindTimer, 0},
		{"its tests run on", runs("make test"), true, false, "", 0},
		{"its command only waits", runs("sleep 60"), true, true, assistantwire.TodoWaitKindCommand, 1},
		{"its turn is open", func(c *proto.Session) { timer(c); c.Status = proto.StatusWorking }, false, false, "", 0},
		{"nothing brings it back", func(*proto.Session) {}, false, false, "", 0},
	} {
		got, kind, more := row(c.row), "", 0
		if got.Wait != nil {
			kind, more = got.Wait.Kind, got.Wait.More
		}
		if got.BackgroundWorking != c.working || got.BackgroundWaiting != c.rests || kind != c.wait || more != c.more {
			t.Errorf("%s: background working %v, only waiting %v, waits for %q and %d more; want %v, %v, %q and %d", c.name,
				got.BackgroundWorking, got.BackgroundWaiting, kind, more, c.working, c.rests, c.wait, c.more)
		}
	}
}

// The to-dos' view believes a stop as late as the stall watch does, which it may not import.
func TestTheViewSettlesAsLongAsTheStallWatch(t *testing.T) {
	if projection.SettleFor != supervision.StallSettleGrace {
		t.Errorf("the view settles for %v, the stall watch for %v", projection.SettleFor, supervision.StallSettleGrace)
	}
}

func TestMarkStates(t *testing.T) {
	s := &Service{}
	t0 := time.Now()
	list := []proto.Session{{SessionID: "a", State: proto.StateWorking}}
	s.markStates("m", list, t0)
	if !list[0].StateSince.Equal(t0) {
		t.Fatalf("first sight: %v", list[0].StateSince)
	}
	list = []proto.Session{{SessionID: "a", State: proto.StateWorking}}
	s.markStates("m", list, t0.Add(time.Minute))
	if !list[0].StateSince.Equal(t0) {
		t.Fatalf("same state moved: %v", list[0].StateSince)
	}
	list = []proto.Session{{SessionID: "a", State: proto.StateNeedsYou}}
	s.markStates("m", list, t0.Add(2*time.Minute))
	if !list[0].StateSince.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("state change kept old time: %v", list[0].StateSince)
	}
}

// A session the node stops listing loses its state mark and its hook flag; other machines and listed sessions keep
// theirs. A hook flag for a session not yet listed (its hook came before the list) is kept.
func TestMarkStatesForgetsEndedSessions(t *testing.T) {
	s := &Service{}
	// What a non-report-only hook.event records (NodeEvent; a bare Service has no fleet to take the event).
	hook := func(machine, sid string) {
		if s.fleet.hooked == nil {
			s.fleet.hooked = map[[2]string]bool{}
		}
		s.fleet.hooked[[2]string{machine, sid}] = true
	}
	t0 := time.Now()
	s.markStates("other", []proto.Session{{SessionID: "o", State: proto.StateWorking}}, t0)
	s.markStates("m", []proto.Session{{SessionID: "keep", State: proto.StateWorking}}, t0)
	for i := range 500 {
		sid := fmt.Sprintf("s%d", i)
		s.markStates("m", []proto.Session{{SessionID: "keep", State: proto.StateWorking}, {SessionID: sid, State: proto.StateWorking}}, t0.Add(time.Second))
		hook("m", sid)
	}
	hook("other", "o")
	hook("m", "early")
	list := []proto.Session{{SessionID: "keep", State: proto.StateWorking}}
	s.markStates("m", list, t0.Add(time.Minute))
	if !list[0].StateSince.Equal(t0) {
		t.Fatalf("a listed session's mark moved: %v", list[0].StateSince)
	}
	if n := len(s.fleet.stateSince); n != 2 {
		t.Fatalf("stateSince keeps %d marks, want 2 (m/keep, other/o)", n)
	}
	if _, ok := s.fleet.stateSince[[2]string{"other", "o"}]; !ok {
		t.Fatal("another machine's mark was dropped")
	}
	for k := range s.fleet.hooked {
		if k[0] == "m" && strings.HasPrefix(k[1], "s") {
			t.Fatalf("hooked keeps ended session %v", k)
		}
	}
	if !s.fleet.hooked[[2]string{"other", "o"}] || !s.fleet.hooked[[2]string{"m", "early"}] {
		t.Fatalf("hooked dropped a live flag: %v", s.fleet.hooked)
	}
}

// The history keeps that a secret field was filled in, not what with; the answer itself is not changed.
func TestRedacted(t *testing.T) {
	r := proto.Resolution{Values: map[string]string{"code": "example-password", "api_key": "example-key", "name": "example"}}
	kept := redacted(proto.Interaction{Fields: []proto.Field{{Key: "code", Secret: true}}}, r)
	if kept.Values["code"] != redactedValue || kept.Values["api_key"] != redactedValue || kept.Values["name"] != "example" || r.Values["code"] != "example-password" || r.Values["api_key"] != "example-key" {
		t.Fatal("redaction changed the answer or leaked a secret")
	}
}

func TestRedactedText(t *testing.T) {
	for _, tc := range []struct {
		name string
		ix   proto.Interaction
		want string
	}{
		{"secret", proto.Interaction{Secret: true}, redactedValue},
		{"secret terminal", proto.Interaction{Secret: true, Dialog: &dialogwire.Dialog{}}, redactedValue},
		{"terminal", proto.Interaction{Dialog: &dialogwire.Dialog{}}, "synthetic input"},
		{"ordinary", proto.Interaction{}, "synthetic input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := proto.Resolution{Text: "synthetic input"}
			if kept := redacted(tc.ix, r); kept.Text != tc.want || r.Text != "synthetic input" {
				t.Fatal("text redaction changed the answer or kept the wrong value")
			}
			if kept := redacted(tc.ix, proto.Resolution{}); kept.Text != "" {
				t.Fatal("empty text was changed")
			}
		})
	}
}

func TestRedactedContent(t *testing.T) {
	ix := proto.Interaction{Elicitation: &proto.Elicitation{RequestedSchema: json.RawMessage(`{"properties":{"code":{"format":"password"},"hidden":{"writeOnly":true},"label":{"type":"string"}}}`)}}
	content := map[string]any{"code": "example-code", "hidden": "example-hidden", "access_token": "example-token", "label": "example", "count": float64(3), "enabled": true}
	r := proto.Resolution{Content: content}
	kept := redacted(ix, r)
	want := map[string]any{"code": redactedValue, "hidden": redactedValue, "access_token": redactedValue, "label": "example", "count": float64(3), "enabled": true}
	if !reflect.DeepEqual(kept.Content, want) || r.Content["code"] != "example-code" || r.Content["hidden"] != "example-hidden" || r.Content["access_token"] != "example-token" {
		t.Fatal("content redaction changed the answer or kept the wrong values")
	}
	for _, elicitation := range []*proto.Elicitation{nil, {RequestedSchema: json.RawMessage(`invalid`)}} {
		kept := redacted(proto.Interaction{Elicitation: elicitation}, r)
		if kept.Content["access_token"] != redactedValue || kept.Content["label"] != "example" {
			t.Fatal("credential names were not redacted without a valid schema")
		}
	}
}

// The snapshot identifies quiet tasks, task agents and channel replies. Missing sections retain their prior values.
func TestSnapshotPartsTheFleetReads(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	ref := func(sid string) SessionRef { return SessionRef{MachineID: "mac", SessionID: sid} }
	s.fleetTakeSnapshot(Snapshot{
		Todos: &TodoReport{Links: []TodoLink{{MachineID: "mac", SessionID: "t1", TodoID: "td1", Title: "发版", Task: true}},
			Quiet: []SessionRef{ref("q1")}},
		Channels: &ChannelsReport{Turns: []ChannelTurn{{MachineID: "mac", SessionID: "c1"}}},
	})
	if !s.quietSession("mac", "q1") || s.quietSession("mac", "t1") {
		t.Fatal("quietSession")
	}
	if got := s.withTask(proto.Interaction{MachineID: "mac", SessionID: "t1"}); got.TaskTitle != "发版" {
		t.Fatalf("withTask %+v", got)
	}
	if !s.channelAnsweredPush("c1") || s.channelAnsweredPush("t1") {
		t.Fatal("channelAnsweredPush")
	}
	s.fleetTakeSnapshot(Snapshot{})
	if !s.quietSession("mac", "q1") {
		t.Fatal("a snapshot without the parts forgot them")
	}
	s.fleetTakeSnapshot(Snapshot{Todos: &TodoReport{}})
	if s.quietSession("mac", "q1") {
		t.Fatal("what the snapshot no longer has")
	}
}

// The node's word on a failed turn comes first (a Codex turn's error is no words of its answer, #2185), and only
// while the agent has stopped.
func TestTurnErrorFromNode(t *testing.T) {
	codex := proto.Session{State: proto.StateUnread, LastText: "我先跑一下测试", TurnError: "unexpected status 503 Service Unavailable",
		TurnErrorKind: proto.TurnErrorTransient}
	if got, kind := turnError(codex); got != codex.TurnError || kind != proto.TurnErrorTransient {
		t.Errorf("stopped: %q, %q", got, kind)
	}
	codex.State = proto.StateIdle
	if got, _ := turnError(codex); got != codex.TurnError {
		t.Errorf("seen: %q", got)
	}
	codex.State = proto.StateOffline
	if got, kind := turnError(codex); got != codex.TurnError || kind != codex.TurnErrorKind {
		t.Errorf("offline: %q, %q", got, kind)
	}
	codex.State = proto.StateWorking // it took the "Continue" up: the old error is gone
	if got, kind := turnError(codex); got != "" || kind != "" {
		t.Errorf("working: %q, %q", got, kind)
	}
	// Without the node's word, Claude Code's answer still says it.
	claude := proto.Session{State: proto.StateUnread, LastText: "API Error: 529 Overloaded"}
	if got, kind := turnError(claude); got != claude.LastText || kind != "" {
		t.Errorf("claude: %q, %q", got, kind)
	}
}

func TestTurnError(t *testing.T) {
	for _, tc := range []struct {
		state, text string
		cut         bool
	}{
		{proto.StateUnread, "API Error: Connection lost mid-response.", true},
		{proto.StateIdle, "  API Error: 529 Overloaded", true},
		{proto.StateUnread, "There's an issue with the selected model (x). It may not exist.", true},
		{proto.StateUnread, "修好了 API Error: Connection lost 时的崩溃", false},
		{proto.StateUnread, "修好了", false},
		{proto.StateWorking, "API Error: Connection lost mid-response.", false},
		{proto.StateOffline, "API Error: Connection lost mid-response.", false},
		{proto.StateNeedsYou, "API Error: Connection lost mid-response.", false},
	} {
		got, kind := turnError(proto.Session{State: tc.state, LastText: tc.text})
		if (got != "") != tc.cut || kind != "" {
			t.Errorf("turnError(%s, %q) = %q, %q", tc.state, tc.text, got, kind)
		}
	}
}

// A live terminal row whose node kept StatusBlocked (for example, a generic dialog or approval overlay confirmed by
// the node's screen read, or before an approval card reaches the manager) must remain StateNeedsYou in the assistant
// even when PendingInteractions is 0 and ActivityAt keeps advancing.
func TestDecorateInventoryPreservesNodeBlockedStatus(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s

	makeRaw := func(status string, activityAt time.Time) proto.Session {
		at := activityAt
		return proto.Session{
			SessionID: "s1", Agent: "codex", CodexRoute: "terminal", AsksRead: true,
			Status: status, AttentionReason: "waiting",
			Activity: "Running command", ActivityAt: &at,
			UpdatedAt: activityAt,
		}
	}

	// Simulate the session already being in StateNeedsYou for 20s while ActivityAt advances.
	s.fleet.mu.Lock()
	s.fleet.stateSince = map[[2]string]stateMark{
		{"m1", "s1"}: {state: proto.StateNeedsYou, at: time.Now().Add(-20 * time.Second)},
	}
	s.fleet.mu.Unlock()

	for pass := 1; pass <= 2; pass++ {
		out := s.decorateInventory("m1", []proto.Session{makeRaw(proto.StatusBlocked, time.Now().Add(-time.Second))}, true)
		if len(out) != 1 || out[0].State != proto.StateNeedsYou || out[0].Status != proto.StatusBlocked {
			t.Fatalf("pass %d: got state=%s status=%s, want needs_you/blocked", pass, out[0].State, out[0].Status)
		}
	}

	// Once the node clears stale StatusBlocked after a fresh screen read and reports StatusWorking, the row becomes working.
	outWorking := s.decorateInventory("m1", []proto.Session{makeRaw(proto.StatusWorking, time.Now().Add(-time.Second))}, true)
	if len(outWorking) != 1 || outWorking[0].State != proto.StateWorking || outWorking[0].Status != proto.StatusWorking {
		t.Fatalf("node-validated working: got state=%s status=%s, want working", outWorking[0].State, outWorking[0].Status)
	}
}

func TestOldRunnerPreviewStopsAtGeneratedInput(t *testing.T) {
	ft := newFleetTestNoStore(t)
	row := proto.Session{SessionID: "chat", LastText: "Sent.\nuser\n<USER_REQUEST>\nSupervision: private"}
	for _, complete := range []bool{false, true} {
		got := ft.s.decorateInventory("mac", []proto.Session{row}, complete)[0]
		if got.LastText != "Sent." {
			t.Errorf("complete=%v preview %q", complete, got.LastText)
		}
	}
}
