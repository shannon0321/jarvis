package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func dispatchSupervisionNow(t *testing.T, s *Service, signals ...superviseSignal) {
	t.Helper()
	// Explicit dispatch uses an expired gather window.
	s.superviseTimes.gather = time.Millisecond
	b := &s.supervise
	pending := make(map[string]superviseSignal, len(signals))
	for _, signal := range signals {
		pending[signal.id()] = superviseSignal{Todo: signal.Todo, Kind: signal.Kind, Key: signal.Key,
			At: time.Now().Add(-time.Minute), Machine: signal.Machine, Session: signal.Session, Detail: signal.Detail}
	}
	b.dedupMu.Lock()
	b.mu.Lock()
	if b.Timer != nil {
		b.Timer.Stop()
		b.Timer = nil
	}
	b.TimerAt = time.Time{}
	b.Pending = pending
	b.Sent = map[string]string{}
	b.Told = nil
	b.mu.Unlock()
	b.dedupMu.Unlock()
	t.Cleanup(func() {
		b.dedupMu.Lock()
		b.mu.Lock()
		if b.Timer != nil {
			b.Timer.Stop()
			b.Timer = nil
		}
		b.mu.Unlock()
		b.dedupMu.Unlock()
	})
	s.sendDigest(context.Background())
}

func setSupervisorWorking(f *fakeHub) {
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
}

func TestNonDecisionSupervisionStillQueuesBehindWorkingSupervisor(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	setSupervisorWorking(f)
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "ordinary-stall", Detail: "no recent progress"}
	before := f.sent()
	dispatchSupervisionNow(t, s, g)
	if s.queuedFor("conv1") != 1 || f.sent() != before {
		t.Fatalf("ordinary signal bypassed the running turn: queued=%d sends=%d before=%d", s.queuedFor("conv1"), f.sent(), before)
	}
}
