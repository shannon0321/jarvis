package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) digestEntry(ctx context.Context, g superviseSignal, web string) (prompts.SuperviseEntry, bool) {
	e, ok, _ := s.digestEntryChecked(ctx, g, web)
	return e, ok
}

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
	s, fd, todo, list := unlistedTask(t, "conv1")
	w := todo.Agents[0]
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, Key: "lost", At: w.LinkedAt.Add(supervision.UnlistedStartGrace)}
	check := func(want, retry bool) {
		t.Helper()
		if _, ok, again := s.digestEntryChecked(t.Context(), g, ""); ok != want || again != retry {
			t.Errorf("deliver, retry = %t, %t, want %t, %t", ok, again, want, retry)
		}
	}
	check(false, true)
	list()
	check(true, false)
	list(workerRow(w, proto.StatusOffline, g.At))
	check(true, false)
	fd.mu.Lock()
	fd.machines[w.MachineID].connected = time.Now()
	fd.mu.Unlock()
	check(false, true) // the offline row belongs to the previous connection
	connected := time.Now().Add(-orphanReconnectWait)
	fd.mu.Lock()
	fd.machines[w.MachineID].connected = connected
	fd.mu.Unlock()
	s.fleetKeep(w.MachineID, nil, connected, nil)
	check(true, false)
	g.At = w.LinkedAt.Add(-time.Second)
	check(false, false)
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
	s.relays.mu.Lock()
	msg := s.relays.st.Queue["conv1"][0]
	s.relays.mu.Unlock()
	unavailable := context.WithValue(ctx, listOfflineForTest{}, func(machine string) bool { return machine == w.MachineID })
	if kept, stale, retry := s.recheckQueuedDigest(unavailable, "conv1", msg); kept != msg || stale || !retry {
		t.Fatal("an unreadable inventory must preserve the queued loss")
	}
	if _, stale, retry := s.recheckQueuedDigest(ctx, "conv1", msg); stale || retry {
		t.Fatal("a confirmed loss did not resume after the inventory came back")
	}
	row := workerRow(w, proto.StatusIdle, now)
	row.BackgroundWorking = true
	f.setSessions(w.MachineID, row)
	drainQueuedDigest(t, s, f)
	if got := strings.Join(f.noticesTo("conv1"), " "); strings.Contains(got, todo.ID) || s.queuedFor("conv1") != 0 {
		t.Fatalf("stale fault after recovery: %q, %d queued", got, s.queuedFor("conv1"))
	}
}

func TestDigestKeepsNamedLossAlongsideParallelMember(t *testing.T) {
	s, f, todo, lead := settledRequest(t)
	joinMemberBySupervisor(t, s, f, lead, todo)
	memberStates(s, f, nil)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusOffline})
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: "box", Session: "s1", At: time.Now(), Key: "lost"}
	if _, ok, retry := s.digestEntryChecked(t.Context(), g, ""); !ok || retry {
		t.Fatal("a parallel member hid the first worker's loss")
	}
}

func TestDigestTreatsRemovedMachineAsKnownAbsent(t *testing.T) {
	s, fd, todo, _ := unlistedTask(t, "conv1")
	w := todo.Agents[0]
	fd.mu.Lock()
	delete(fd.machines, w.MachineID)
	fd.order = []string{"server"}
	fd.mu.Unlock()
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, At: time.Now(), Key: "lost"}
	if _, ok, retry := s.digestEntryChecked(t.Context(), g, ""); !ok || retry {
		t.Fatal("a definitively absent machine held back the digest")
	}
}

func TestDigestHoldsWarmInventoryUntilTheWorkerReports(t *testing.T) {
	s, fd, todo, list := unlistedTask(t, "conv1")
	w := todo.Agents[0]
	now := time.Now()
	list(workerRow(w, proto.StatusOffline, now))
	fd.mu.Lock()
	fd.machines[w.MachineID].shownUntil = now.Add(time.Minute)
	fd.mu.Unlock()
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, At: now, Key: "lost"}
	if _, ok, retry := s.digestEntryChecked(t.Context(), g, ""); ok || !retry {
		t.Fatal("a cached pre-restart row decided the loss")
	}
	list(workerRow(w, proto.StatusWorking, now))
	fd.mu.Lock()
	fd.machines[w.MachineID].shownUntil = time.Time{}
	fd.mu.Unlock()
	if _, ok, retry := s.digestEntryChecked(t.Context(), g, ""); ok || retry {
		t.Fatal("the fresh working row did not clear the loss")
	}
}

func TestDigestDropsNamedLossAfterTakeover(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	now := time.Now()
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline,
		Machine: w.MachineID, Session: w.SessionID, At: now, Key: "lost"}
	if err := s.linkTodoAgent(t.Context(), todo.ID, w.MachineID, "replacement", "Replacement", w.Cwd, "codex"); err != nil {
		t.Fatal(err)
	}
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, now),
		proto.Session{MachineID: w.MachineID, SessionID: "replacement", Status: proto.StatusIdle})
	if _, ok, retry := s.digestEntryChecked(t.Context(), g, ""); ok || retry {
		t.Fatal("a retained predecessor still raised a fault after takeover")
	}
}

func TestMixedDigestRetriesSurvivingWarningUnderOriginalID(t *testing.T) {
	s, f, tasks := queuedDigestFixture(t, "Recovered task", "Supervisor warning")
	ctx, now := t.Context(), time.Now().UTC()
	if err := s.linkTodoAgent(ctx, tasks[0].ID, "box", "worker", "Worker", "/code", "codex"); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "worker", Status: proto.StatusWorking})
	s.relays.mu.Lock()
	msg := s.relays.st.Queue["conv1"][0]
	msg.TriedAt, msg.Looks = now, relayLookLimit
	msg.setDigest(true, []superviseSignal{
		{Todo: tasks[0].ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline, Machine: "box", Session: "worker", At: time.Now(), Key: "lost"},
		{Todo: tasks[1].ID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, To: "conv1", SupervisorUp: true, At: now, Key: "task-stalled:supervisor_gone@warning"},
	})
	s.relays.st.Queue["conv1"][0] = msg
	s.relays.mu.Unlock()
	tries := relayTries(f, "conv1")
	drainQueuedDigest(t, s, f)
	if ids := triesOf(f, tries); len(ids) != 1 || ids[0] != relayMsgID("conv1", msg) {
		t.Fatalf("delivery IDs = %q, want the original ID once", ids)
	}
	if got := f.notices(); len(got) != 1 || strings.Contains(got[0], tasks[0].ID) || !strings.Contains(got[0], tasks[1].ID) || s.queuedFor("conv1") != 0 {
		t.Fatalf("expected only the surviving warning: %q", got)
	}
}
