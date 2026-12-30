package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDigestRechecksWorkerLossAndItsEscalation(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx, now := t.Context(), time.Now().UTC()
	offline := workerRow(w, proto.StatusOffline, now)
	f.setSessions(w.MachineID, offline)
	s.superviseWatch(ctx, now)
	loss := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]
	clearPending(s)
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin))
	escalation := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
	if loss.Kind == "" || !escalation.SupervisorUp {
		t.Fatalf("missing loss or escalation: %+v, %+v", loss, escalation)
	}
	check := func(want bool) {
		t.Helper()
		for _, g := range []superviseSignal{loss, escalation} {
			if _, ok := s.digestEntry(ctx, g, ""); ok != want {
				t.Errorf("%s deliverable = %t, want %t", g.Key, ok, want)
			}
		}
	}
	check(true)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, now))
	check(false)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, now))
	check(false)
	offline.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopUser}
	f.setSessions(w.MachineID, offline)
	check(false)
}

func TestDigestNeedsCurrentAssignmentAndCompleteInventoryForLoss(t *testing.T) {
	s, _, todo, list := unlistedTask(t, "conv1")
	w := todo.Agents[0]
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, Key: "lost", At: w.LinkedAt.Add(supervision.UnlistedStartGrace)}
	check := func(want bool) {
		t.Helper()
		if _, ok := s.digestEntry(t.Context(), g, ""); ok != want {
			t.Errorf("loss deliverable = %t, want %t", ok, want)
		}
	}
	check(false)
	list()
	check(true)
	list(workerRow(w, proto.StatusOffline, g.At))
	check(true)
	g.At = w.LinkedAt.Add(-time.Second)
	check(false)
}

func TestQueuedDigestDropsRecoveredWorkerFaultsBeforeDelivery(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx, now := t.Context(), time.Now().UTC()
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusWorking})
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, now))
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, At: now, Key: "lost", Detail: "worker offline"}
	s.signal(g)
	s.sendDigest(ctx)
	if s.queuedFor("conv1") != 1 {
		t.Fatal("current loss was not queued")
	}
	row := workerRow(w, proto.StatusIdle, now)
	row.BackgroundWorking = true
	f.setSessions(w.MachineID, row)
	drainQueuedDigest(t, s, f)
	if got := strings.Join(f.noticesTo("conv1"), " "); strings.Contains(got, todo.ID) || s.queuedFor("conv1") != 0 {
		t.Fatalf("stale fault after recovery: %q, %d queued", got, s.queuedFor("conv1"))
	}
}
