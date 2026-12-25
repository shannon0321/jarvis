package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A worker's completed turn is still undelivered when its offline leader's resume is not confirmed. A manager restart
// must not consume the persisted turn signal.
func TestOfflineLeaderReviewSurvivesManagerRestart(t *testing.T) {
	checkLeaderReviewDelivery(t, false)
}

func TestOfflineLeaderReviewIsToldAfterConfirmation(t *testing.T) {
	checkLeaderReviewDelivery(t, true)
}

func checkLeaderReviewDelivery(t *testing.T, confirmed bool) {
	t.Helper()
	ctx := context.Background()
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	running, stop := context.WithCancel(t.Context())
	defer stop()
	s.running.Store(&running)
	s.superviseTimes.urgent = time.Hour // no second try before the restart
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID
	// Initialize the persisted turn ledger before the worker's turn, as the
	// manager's normal supervision sweep does.
	s.superviseWatch(ctx, time.Now())

	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	s.taskWorking(ctx, "box", worker)
	stopLeader(f, worker)
	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	entered, release := make(chan struct{}), make(chan struct{})
	releaseSend := sync.OnceFunc(func() { close(release) })
	defer releaseSend()
	f.mu.Lock()
	f.beforeSend = func() {
		close(entered)
		<-release
	}
	f.mu.Unlock()
	if confirmed {
		failSends(f, nil)
	} else {
		failSends(f, &rpc.Error{Code: "peer_unconfirmed", Message: "not taken", Data: json.RawMessage(`{"delivered":"unknown"}`)})
	}
	s.taskTurnEnded(ctx, "box", worker)
	turnsQuiet(t, s, w.ID)
	pendingStop := func(m *Service) bool {
		for _, g := range storedSupervisePending(t, m) {
			if g.Todo == w.ID && g.Kind == sigWorkerStopped {
				return true
			}
		}
		return false
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("offline leader did not start resuming")
	}
	s.supervise.dedupMu.Lock()
	s.supervise.dedupMu.Unlock()
	if !pendingStop(s) {
		t.Fatal("the in-flight stop is missing from the durable outbox")
	}
	var history map[string]superviseFingerprint
	if _, err := database.Setting(ctx, superviseDedupKey, &history); err != nil {
		t.Fatal(err)
	}
	for key := range history {
		if strings.Contains(key, w.ID) && strings.Contains(key, `"worker_stopped"`) {
			t.Fatalf("the in-flight review was recorded in persistent deduplication: %s", key)
		}
	}
	releaseSend()
	if confirmed {
		waitFor(t, "the confirmed stop's durable acknowledgment", func() bool { return !pendingStop(s) })
		if got := deliveredTo(f, "s1"); len(got) != 1 {
			t.Fatalf("the leader should have received the review once: %q", got)
		}
		return
	}
	waitFor(t, "the first send to the leader", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	// Wait for the digest to finish its bookkeeping.
	s.supervise.dedupMu.Lock()
	s.supervise.dedupMu.Unlock()
	if got := deliveredTo(f, "s1"); len(got) != 0 {
		t.Fatalf("setup: the refused leader received a message: %q", got)
	}

	// Stop and join the old digest before another manager opens its outbox.
	stop()
	s.supervise.digestMu.Lock()
	s.supervise.mu.Lock()
	if s.supervise.Timer != nil {
		s.supervise.Timer.Stop()
		s.supervise.Timer = nil
	}
	s.supervise.mu.Unlock()
	s.supervise.digestMu.Unlock()
	if !pendingStop(s) {
		t.Fatal("an unconfirmed delivery acknowledged the worker stop")
	}

	// Restore from SQLite with the worker and supervisor already listed. A
	// partial in-memory fixture can dispatch the pending stop before either exists.
	hub := newFakeHub().withMachine()
	hub.known["conv1"] = true
	hub.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	hub.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	restarted := newServiceOn(t, hub, database)
	shortSupervise(t, restarted)
	if err := restarted.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.superviseWatch(ctx, time.Now())
	turnsQuiet(t, restarted, w.ID)
	restarted.sendDigest(ctx)
	waitFor(t, "the restarted manager to deliver the undelivered review", func() bool {
		for _, m := range deliveredTo(hub, "s1") {
			if strings.Contains(m, "the worker ended its turn") && strings.Contains(m, w.ID) {
				return true
			}
		}
		return false
	})
}
