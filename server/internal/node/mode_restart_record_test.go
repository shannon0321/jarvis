package node

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// drainModeRestarts waits for any background mode-restart attempts and scheduled session-list pushes to settle
// before test cleanup restores package globals such as processAlive.
func drainModeRestarts(t testing.TB, n *Node) {
	t.Helper()
	waitFor(t, "mode restarts and session lists to settle", func() bool {
		if n.restartsRunning.Load() != 0 {
			return false
		}
		building, again, pushed := n.listPush.State()
		if building || again {
			return false
		}
		if n.restartsRunning.Load() != 0 {
			return false
		}
		building2, again2, pushed2 := n.listPush.State()
		return !building2 && !again2 && pushed2 == pushed
	})
}

// modeRestartEvents gives n a manager at the other end of its connection and returns what it has got of the
// session.mode_restart events so far (#10297), plus a flush helper that drains background restart/list work and
// synchronizes the pipe.
func modeRestartEvents(t *testing.T, n *Node) (func() []proto.ModeRestartEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n2mR, n2mW := io.Pipe()
	m2nR, m2nW := io.Pipe()
	n.peer = rpc.New("n", n2mW)
	manager := rpc.New("m", m2nW)
	var mu sync.Mutex
	var got []proto.ModeRestartEvent
	synced := make(chan struct{}, 1)
	manager.OnEvent = func(event string, params json.RawMessage) {
		if event == "test.sync" {
			synced <- struct{}{}
			return
		}
		if event != proto.EventModeRestart {
			return
		}
		var e proto.ModeRestartEvent
		if json.Unmarshal(params, &e) == nil {
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}
	}
	go func() { _ = manager.Serve(ctx, n2mR) }()
	go func() { _ = n.peer.Serve(ctx, m2nR) }()
	t.Cleanup(func() {
		drainModeRestarts(t, n)
		cancel()
		_ = n2mW.Close()
		_ = m2nW.Close()
	})
	events := func() []proto.ModeRestartEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.ModeRestartEvent(nil), got...)
	}
	flush := func() {
		drainModeRestarts(t, n)
		if err := n.peer.Notify("test.sync", struct{}{}); err != nil {
			t.Fatalf("sync mode restart events: %v", err)
		}
		<-synced
	}
	return events, flush
}

// outcome waits for the events to hold one for sidA with outcome and returns it.
func outcome(t *testing.T, events func() []proto.ModeRestartEvent, want string) proto.ModeRestartEvent {
	t.Helper()
	var found proto.ModeRestartEvent
	waitFor(t, "a "+want+" restart reported", func() bool {
		for _, e := range events() {
			if e.SessionID == sidA && e.Outcome == want {
				found = e
				return true
			}
		}
		return false
	})
	return found
}

// What became of a waiting restart reaches the manager: done once it ran, dropped (with why) when the claude it was
// picked for exited or it waited too long.
func TestModeRestartOutcomesAreReported(t *testing.T) {
	t.Run("done", func(t *testing.T) {
		n, f, _, cwd, _ := switchNode(t, proto.StatusIdle, nil)
		knownProcess(t, n, 4101)
		events, flush := modeRestartEvents(t, n)
		quitsToShell(f, cwd)
		comesUpWhen(f, "w1:p1", func(typed string) bool { return strings.Contains(typed, "--permission-mode "+proto.ModeBypass) })
		if err := pick(t, n, map[string]any{"permission_mode": proto.ModeBypass}); err != nil {
			t.Fatal(err)
		}
		if e := outcome(t, events, proto.ModeRestartDone); e.Mode != proto.ModeBypass {
			t.Errorf("done reported as %+v", e)
		}
		flush()
		if got := events(); len(got) != 1 {
			t.Errorf("got %d events, want 1: %+v", len(got), got)
		}
	})
	t.Run("process gone", func(t *testing.T) {
		n, _, _, _, _ := switchNode(t, proto.StatusWorking, nil)
		run := knownProcess(t, n, 4101)
		events, flush := modeRestartEvents(t, n)
		if err := pick(t, n, map[string]any{"permission_mode": proto.ModeBypass}); err != nil {
			t.Fatal(err)
		}
		run(4101, false)
		listSessions(t, n)
		if e := outcome(t, events, proto.ModeRestartDropped); e.Mode != proto.ModeBypass || e.Reason != proto.ModeRestartReasonProcessExited {
			t.Errorf("drop reported as %+v", e)
		}
		flush()
		if got := events(); len(got) != 1 {
			t.Errorf("got %d events, want 1: %+v", len(got), got)
		}
	})
	t.Run("too old", func(t *testing.T) {
		n, _, _, _, _ := switchNode(t, proto.StatusWorking, nil)
		knownProcess(t, n, 4101)
		events, flush := modeRestartEvents(t, n)
		if err := pick(t, n, map[string]any{"permission_mode": proto.ModeBypass}); err != nil {
			t.Fatal(err)
		}
		sh := n.switches()
		waitFor(t, "the first try settled", func() bool {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			r := sh.restarts[sidA]
			return r != nil && !r.applying && !r.retryAt.IsZero()
		})
		sh.mu.Lock()
		sh.restarts[sidA].at = time.Now().Add(-modeRestartMaxAge - time.Minute)
		sh.mu.Unlock()
		n.tryModeRestart(sidA)
		if e := outcome(t, events, proto.ModeRestartDropped); e.Mode != proto.ModeBypass || e.Reason != proto.ModeRestartReasonExpired {
			t.Errorf("drop reported as %+v", e)
		}
		if n.switches().restartMode(sidA) != "" {
			t.Error("a pick older than the limit still waits")
		}
		flush()
		if got := events(); len(got) != 1 {
			t.Errorf("got %d events, want 1: %+v", len(got), got)
		}
	})
	t.Run("concurrent clear emits no spurious outcome", func(t *testing.T) {
		n, _, _, _, _ := switchNode(t, proto.StatusWorking, nil)
		run := knownProcess(t, n, 4101)
		events, flush := modeRestartEvents(t, n)
		sh := n.switches()
		// dropGoneRestart after another caller already removed the entry must not report process_unknown.
		if n.dropGoneRestart(sidA) {
			t.Fatal("dropGoneRestart dropped a nonexistent restart")
		}
		// While applying, neither dropGoneRestart nor an already_in row may steal the restart.
		sh.setRestart(sidA, proto.ModeBypass, time.Now(), 4101, "linux:4101")
		r1 := sh.takeRestartEntry(sidA, time.Now())
		if r1 == nil || r1.mode != proto.ModeBypass {
			t.Fatalf("takeRestartEntry = %+v, want %q", r1, proto.ModeBypass)
		}
		run(4101, false)
		if n.dropGoneRestart(sidA) {
			t.Fatal("dropGoneRestart dropped an applying restart")
		}
		row := proto.Session{SessionID: sidA, PermissionMode: proto.ModeBypass, BypassAvailable: true}
		n.modeRestartRow(&row)
		if sh.restartMode(sidA) != proto.ModeBypass {
			t.Fatal("modeRestartRow cleared an applying restart")
		}
		// Replacing with a same-mode restart for a new process invalidates stale r1 even after r2 is taken.
		run(4202, true)
		sh.setRestart(sidA, proto.ModeBypass, time.Now(), 4202, "linux:4202")
		if sh.isApplyingRestart(sidA, r1) {
			t.Fatal("stale r1 remained applying after replacement")
		}
		r2 := sh.takeRestartEntry(sidA, time.Now())
		if r2 == nil || r2 == r1 {
			t.Fatalf("takeRestartEntry after replacement = %+v", r2)
		}
		if sh.settleRestartEntry(sidA, r1, nil, time.Now()) {
			t.Fatal("stale r1 settled live replacement r2")
		}
		if !sh.isApplyingRestart(sidA, r2) {
			t.Fatal("stale settle disturbed live replacement r2")
		}
		// If dropModeRestart clears r2 before settleRestartEntry, settleRestartEntry reports false so tryModeRestart emits no duplicate.
		n.dropModeRestart(sidA, "plan")
		if sh.settleRestartEntry(sidA, r2, nil, time.Now()) {
			t.Fatal("settleRestartEntry settled an already-dropped restart")
		}
		flush()
		got := events()
		if len(got) != 1 || got[0].Mode != proto.ModeBypass || got[0].Outcome != proto.ModeRestartDropped || got[0].Reason != proto.ModeRestartReasonReplaced {
			t.Errorf("events = %+v, want one replaced drop", got)
		}
	})
}

// A restart that did not work says how, in a code the apps put in words; one the node cannot name says nothing.
func TestRestartFailureReasons(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{refusal(proto.CodeSwitchNotStopped, "the agent did not quit", nil), proto.ModeRestartReasonNotStopped},
		{refusal(proto.CodeSwitchFailed, "did not come up", nil), proto.ModeRestartReasonStartFailed},
		{refusal(proto.CodeSwitchFailedStopped, "it has stopped", nil), proto.ModeRestartReasonStopped},
		{refusal(proto.CodeSwitchUnsupported, "no", nil), ""},
		{io.ErrUnexpectedEOF, ""},
	} {
		if got := restartFailure(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}
