package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// storedSupervisePending reads the durable outbox without depending on its in-memory representation.
func storedSupervisePending(t *testing.T, s *Service) map[string]superviseSignal {
	t.Helper()
	var state struct {
		Pending map[string]superviseSignal `json:"supervise_pending"`
	}
	if _, err := s.store().Setting(context.Background(), relayKey, &state); err != nil {
		t.Fatal(err)
	}
	return state.Pending
}

// simulateSupervisionRestart clears memory only after digest and restoration can no longer use the old state.
// Replacing the whole book would replace its mutexes while timers still reference them.
func simulateSupervisionRestart(t *testing.T, s *Service) {
	t.Helper()
	// The asynchronous start publishes its last snapshot after linking the agent.
	waitFor(t, "the start to finish before replacing the turn book", func() bool { return s.taskStarting.Load() == 0 })
	b := &s.supervise
	b.digestMu.Lock()
	b.PendingLoadMu.Lock()
	b.dedupMu.Lock()
	b.mu.Lock()
	if b.Timer != nil {
		b.Timer.Stop()
	}
	b.Timer, b.TimerAt = nil, time.Time{}
	b.Pending, b.PendingLoaded, b.Sent = nil, false, nil
	b.Queued, b.Told, b.asks = nil, nil, nil
	s.supervisionFlow = s.newSupervisionDomain()
	s.turns = s.newQuietTurns() // what a restarted manager has: nothing held, the open batches read back from the store
	b.failSeen = nil
	b.mu.Unlock()
	b.dedupMu.Unlock()
	b.PendingLoadMu.Unlock()
	b.digestMu.Unlock()
	s.relays.mu.Lock()
	s.relays.loaded = false
	s.relays.mu.Unlock()
}

// markLeaderTurnSignalled puts a terminated turn and its untold signal on the real turn ledger.
func markLeaderTurnSignalled(t *testing.T, s *Service, g superviseSignal) {
	t.Helper()
	last := proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC()}
	if _, again := s.takeTurn(context.Background(), Todo{ID: g.Todo}, last, nil, turnClose{Key: "turn-" + g.Key}, true, time.Now().Add(-time.Hour), turnDone); again {
		t.Fatal("the terminated test turn was already taken")
	}
	if s.turnSignalled(g) {
		t.Fatal("the test turn signal was told before delivery")
	}
}

// requireLeaderTurnToldAfterRestart drops the in-memory ledger and requires the persisted told receipt to deduplicate.
func requireLeaderTurnToldAfterRestart(t *testing.T, s *Service, g superviseSignal) {
	t.Helper()
	waitFor(t, "the leader delivery's told receipt", func() bool {
		e, ok := s.turnOf(context.Background(), g.Todo)
		return ok && e.Signal != nil && e.Signal.Told != nil
	})
	b := &s.tasks.turns
	b.mu.Lock()
	b.loaded, b.doc = false, taskTurnsDoc{}
	b.mu.Unlock()
	if _, ok := s.turnOf(context.Background(), g.Todo); !ok { // the sweep loads the ledger before asking turnSignalled
		t.Fatal("the persisted turn is missing after restart")
	}
	if !s.turnSignalled(g) {
		e, ok := s.turnOf(context.Background(), g.Todo)
		t.Fatalf("the %s success path did not record the turn as told after restart: ok %v, turn %+v, signal %+v, original %+v", g.Key, ok, e, e.Signal, g)
	}
}

// A gathered notification survives a restart before the first digest, reaches main, and leaves the durable outbox only
// after real delivery or queue admission (#5732).
func TestAGatheredSignalSurvivesRestartBeforeDigest(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "stop-1", Detail: "要用户决定：选择发布方式", At: time.Now()}
	s.signal(g)
	if got := storedSupervisePending(t, s)[g.id()]; got.Key != g.Key {
		t.Fatalf("the gathered signal was not persisted: %+v", got)
	}

	// A process restart loses the in-memory book and relay's loaded mark, not the shared store.
	simulateSupervisionRestart(t, s)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1} // due immediately for the post-restart digest
	s.sendDigest(ctx)
	if got := strings.Join(f.noticesTo("conv1"), "\n"); !strings.Contains(got, todo.ID) || !strings.Contains(got, "选择发布方式") {
		t.Fatalf("the restored signal was not delivered to main:\n%s", got)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the delivered signal stayed in the durable outbox: %+v", got)
	}
}

// Resuming work retires the previous stretch's idle in memory and in the durable outbox. A genuinely newer idle after
// that resume remains renderable and survives its own restart (#5732).

// Queue admission is another durable form of the old idle. Resuming work withdraws exactly that signal, regathers a
// mixed digest's other member, and leaves a genuinely newer post-resume idle deliverable (#5732).

// A resume without a review or owner wait must retire the same durable idle forms. The early return in supervisedWorking
// used to leave the queued head and the turn-ledger signal untouched even though it removed the outbox entry (#5732).

// relayPutHook lets a test pause one durable relay write without a production-only hook.
type relayPutHook struct {
	Store
	hook func(relayState)
}

// A newer idle admitted during the old one's final relay write must survive working's remaining cleanup (#5732).

// A late acknowledgment for an older stretch cannot delete the newer one gathered under the same signal id.
func TestPendingAckKeepsNewerStretch(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, _, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "old", At: time.Now()}
	newer := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "new", At: time.Now()}
	s.signal(old)
	s.signal(newer)
	s.ackSupervisePending([]superviseSignal{old})
	if got := storedSupervisePending(t, s)[newer.id()]; got.Key != newer.Key {
		t.Fatalf("the old acknowledgment removed the newer stretch: %+v", got)
	}
}

// A task leader's direct worker delivery uses the same durable acknowledgment as a conversation digest.
func TestTaskLeaderDeliveryAcknowledgesPending(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "worker-stall", At: time.Now()}
	s.signal(g)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	if !s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{g}, testWeb, time.Now()) {
		t.Fatal("the online task leader did not accept its worker signal")
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the worker signal stayed pending after delivery: %+v", got)
	}
}

// Starting an offline leader's resume is not delivery: the outbox clears only after the blocked real send completes.
func TestOfflineTaskLeaderAcknowledgesOnlyAfterSend(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "offline-worker-stall", At: time.Now()}
	s.signal(g)
	markLeaderTurnSignalled(t, s, g)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusOffline})
	started, release := make(chan struct{}), make(chan struct{})
	f.answerNode(DeviceSessionSend, func(_ string, _ json.RawMessage) (any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true}, nil
	})
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	if s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{g}, testWeb, time.Now()) {
		t.Fatal("an offline resume is not synchronous delivery")
	}
	<-started
	if got := storedSupervisePending(t, s)[g.id()]; got.Key != g.Key {
		t.Fatal("the offline leader was acknowledged before its real send")
	}
	close(release)
	waitFor(t, "the offline leader's real-send acknowledgment", func() bool { return len(storedSupervisePending(t, s)) == 0 })
	requireLeaderTurnToldAfterRestart(t, s, g)
}

// A second digest may deliver new work while an older offline resume is still blocked. It must not acknowledge the
// older batch's pending signal or turn receipt before that older real send completes.
func TestOfflineLeaderSecondBatchDoesNotAcknowledgeInflightSignal(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	second := todo
	second.ID = "todo_second_worker"
	second.Title = "Second worker"
	putTodo(s, second)
	for _, id := range []string{todo.ID, second.ID} {
		if _, _, err := s.updateSupervision(context.Background(), id, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	first := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "first-offline-send", At: time.Now()}
	newer := superviseSignal{Todo: second.ID, Kind: sigWorkerStopped, Key: "second-offline-send", At: time.Now()}
	s.signal(first)
	s.signal(newer)
	markLeaderTurnSignalled(t, s, first)
	markLeaderTurnSignalled(t, s, newer)
	firstEntry, ok := s.digestEntry(ctx, first, testWeb)
	if !ok {
		t.Fatal("the first signal is not renderable")
	}
	_, _, rollback, err := s.reserveSupervisionDelivery(ctx, []prompts.SuperviseEntry{firstEntry}, []superviseSignal{first}, time.Now(), supervision.LeaderDelivery)
	if err != nil {
		t.Fatal(err)
	}
	// The first offline send is still in flight. A second online digest carries only the new signal; its synchronous
	// success must leave the first signal's pending entry and receipt for the first delivery callback.
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	if !s.deliverToLeaderAgent(ctx, lead, []superviseSignal{first, newer}, testWeb, time.Now()) {
		t.Fatal("the second online batch did not deliver")
	}
	text := strings.Join(deliveredTo(f, "s1"), "\n")
	if strings.Contains(text, first.Todo) || !strings.Contains(text, newer.Todo) {
		t.Fatalf("the second batch did not filter exactly the in-flight entry:\n%s", text)
	}
	if got := storedSupervisePending(t, s)[first.id()]; got.Key != first.Key {
		t.Fatal("the second batch acknowledged the first in-flight signal")
	}
	if got := storedSupervisePending(t, s)[newer.id()]; got.Key != "" {
		t.Fatalf("the second batch's own signal stayed pending: %+v", got)
	}
	if s.turnSignalled(first) {
		t.Fatal("the second batch closed the first in-flight signal's turn receipt")
	}
	if !s.turnSignalled(newer) {
		t.Fatal("the second batch's own turn receipt was not closed")
	}
	s.supervise.dedupMu.Lock()
	rollback()
	s.supervisorTold(ctx, lead, []prompts.SuperviseEntry{firstEntry}, []superviseSignal{first})
	s.supervise.dedupMu.Unlock()
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the first real delivery left its signal pending: %+v", got)
	}
	requireLeaderTurnToldAfterRestart(t, s, first)
	requireLeaderTurnToldAfterRestart(t, s, newer)
}

// A mixed batch can contain a signal whose task closed before delivery. Once another member's real send succeeds, the
// filtered member is obsolete too and must not be restored by the next restart, on either asynchronous success path.
func TestOfflineLeaderSuccessAcknowledgesFilteredBatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failResume bool
	}{
		{name: "resume"},
		{name: "retry", failResume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
			s, f, todo := newSupervisedServiceOn(t, st)
			s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
			closedAt := time.Now().UTC()
			closed := Todo{ID: "closed-before-leader-delivery", Title: "已关闭", Origin: "conv1", DoneAt: &closedAt,
				Supervision: &Supervision{Supervisor: "box/s1", State: reviewPending}}
			putTodo(s, closed)
			stale := superviseSignal{Todo: closed.ID, Kind: sigWorkerStopped, Key: "closed-before-delivery", At: time.Now()}
			live := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "live-offline-batch", At: time.Now()}
			s.signal(stale)
			s.signal(live)
			f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusOffline})
			calls := 0
			f.answerNode(DeviceSessionSend, func(_ string, _ json.RawMessage) (any, error) {
				calls++
				if tc.failResume && calls == 1 {
					return nil, errors.New("resume failed")
				}
				return map[string]any{"ok": true}, nil
			})
			lead := TodoAgent{MachineID: "box", SessionID: "s1"}
			list := []superviseSignal{stale, live}
			if s.deliverToLeaderAgent(context.Background(), lead, list, testWeb, time.Now()) {
				t.Fatal("an offline resume is not synchronous delivery")
			}
			if tc.failResume {
				var back superviseSignal
				waitFor(t, "the failed resume to go back to the outbox", func() bool {
					s.supervise.mu.Lock()
					defer s.supervise.mu.Unlock()
					back = s.supervise.Pending[live.id()]
					return back.Delivery != nil && back.NotBefore.After(time.Now())
				})
				s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{back}, testWeb, time.Now().Add(2*time.Hour))
			}
			waitFor(t, "the live member's real-send acknowledgment", func() bool {
				return storedSupervisePending(t, s)[live.id()].Key == ""
			})
			if got := storedSupervisePending(t, s); len(got) != 0 {
				t.Fatalf("a successful real send left filtered members in the durable outbox: %+v", got)
			}
		})
	}
}

// A supervisor that was taken away gives its to-do back: the signal it did not get is told the conversation above once.
func TestAGoneSupervisorsSignalGoesToTheConversationAboveOnce(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Supervisor = "box/s1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	released := time.Now()
	putTodo(s, Todo{ID: "leader-task", Origin: "conv1", Supervision: &Supervision{Supervisor: "conv1"},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s1", Source: sourceLeader, ReleasedAt: &released}}})
	f.setSessions("box")
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "unreachable-leader", At: time.Now()}
	s.signal(g)
	s.sendDigest(ctx)
	if got := strings.Join(f.noticesTo("conv1"), "\n"); strings.Count(got, "signal=worker_stopped") != 1 || !strings.Contains(got, todo.ID) || supervisorOf(todoNow(s, todo.ID)) != "conv1" {
		t.Fatalf("the signal did not reach main:\n%s", got)
	}
	waitFor(t, "where the to-do stands, and nothing left for a duplicate delivery", func() bool {
		s.sendDigest(ctx)
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "Where each stands") && len(storedSupervisePending(t, s)) == 0
	})
	if got := strings.Join(f.noticesTo("conv1"), "\n"); strings.Count(got, "signal=worker_stopped") != 1 {
		t.Fatalf("the stop was told again:\n%s", got)
	}
}

// With no conversation above an unreachable leader, the current-process retry must keep both the durable signal and a
// real delivery attempt; removing it from pending and marking it sent would otherwise suppress delivery until restart.
func TestUnreachableLeaderWithoutUpperRetriesInCurrentProcess(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 5 * time.Millisecond}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Supervisor = "box/s1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	released := time.Now()
	leader := Todo{ID: "leader-task", Origin: "conv1", Supervision: &Supervision{},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s1", Source: sourceLeader, ReleasedAt: &released}}}
	putTodo(s, leader)
	f.setSessions("box") // the released leader has no reachable agent

	// sendDigest reads main at entry, then webBase before routing. Remove main between those reads so the real escalation
	// branch has nobody above it despite passing the entry guard. Restore main only after this attempt, before its retry.
	setMain := func(main string) {
		if _, err := s.updateSettings(ctx, func(v *Settings) error {
			v.Main = main
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	f.mu.Lock()
	f.onHello = func() { setMain("") }
	f.mu.Unlock()
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "retry-without-upper", At: time.Now()}
	if lead, handled, reachable := s.leaderRoute(g); !handled || reachable {
		t.Fatalf("test leader route = %+v, handled %v, reachable %v; want handled and unreachable", lead, handled, reachable)
	}
	s.signal(g)
	s.sendDigest(ctx)
	if got := s.settings(ctx).Main; got != "" {
		t.Fatalf("the test did not clear main during routing: %q", got)
	}
	if got := todoNow(s, todo.ID).Supervision.Supervisor; got != "box/s1" {
		t.Fatalf("the test worker was rehomed before escalation: supervisor %q", got)
	}
	kept := storedSupervisePending(t, s)[g.id()].Key == g.Key

	// The retry timer can be reading the published agent slice.
	leader = todoNow(s, leader.ID)
	leader.Agents[0].ReleasedAt = nil // the same leader task has an active agent again; no hub restart
	putTodo(s, leader)
	setMain("conv1")
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	delivered := false
	waitFor(t, "the current-process retry after the leader returns", func() bool {
		delivered = strings.Contains(strings.Join(deliveredTo(f, "s1"), "\n"), todo.ID)
		return delivered
	})
	waitFor(t, "the retried delivery's durable acknowledgment", func() bool { return len(storedSupervisePending(t, s)) == 0 })
	if !kept || !delivered {
		t.Fatalf("unreachable leader retry: durable signal kept %v, delivered %v, pending %+v", kept, delivered, storedSupervisePending(t, s))
	}
}

// Resumed work makes an earlier idle stop moot even when no review or owner wait is stored. The durable-only form
// left by a restart must be forgotten before restoration; a genuinely new stop remains the control (#5732).

// relayWriteFailure keeps relay persistence down while independent turn/dedup writes continue to succeed.
type relayWriteFailure struct {
	Store
	mu   sync.Mutex
	fail bool
}

func (st *relayWriteFailure) setFail(fail bool) {
	st.mu.Lock()
	st.fail = fail
	st.mu.Unlock()
}

func (st *relayWriteFailure) PutSetting(ctx context.Context, key string, value any) error {
	st.mu.Lock()
	fail := st.fail && key == relayKey
	st.mu.Unlock()
	if fail {
		return errors.New("injected relay write failure")
	}
	return st.Store.PutSetting(ctx, key, value)
}

// The initial outbox write is the only durable copy of an unreplayable decision. A direct send must wait for that
// write; recovery then persists it before a restart and delivery, without asking the watch to reconstruct it (#5732).
func TestInitialSupervisionOutboxFailureBlocksDeliveryUntilDurable(t *testing.T) {
	st := &relayWriteFailure{Store: planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	presenceTimes(&s.relays, 0, 0)
	ownerTurnTimes(&s.relays, 0, 0)
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "unreplayable-owner-decision", Detail: "only the owner can choose", At: time.Now()}
	markLeaderTurnSignalled(t, s, g)
	st.setFail(true)
	s.signal(g)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	accepted := s.deliverDigest(ctx, s.settings(ctx), "conv1", []superviseSignal{g}, testWeb, time.Now())
	if accepted {
		t.Fatal("a signal with no durable outbox entry was accepted for direct delivery")
	}
	if got := len(f.noticesTo("conv1")); got != 0 {
		t.Fatalf("a non-durable decision was sent: %d messages", got)
	}
	entry, ok := s.turnOf(ctx, todo.ID)
	if ok && entry.Signal != nil && entry.Signal.Told != nil {
		t.Fatalf("the non-durable decision was marked told: %+v", entry.Signal)
	}
	st.setFail(false)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	s.sendDigest(ctx) // first recovery persists the pending signal without delivering it
	if got := storedSupervisePending(t, s)[g.id()]; got.Key != g.Key {
		t.Fatalf("recovery did not durably persist the decision: %+v", got)
	}
	simulateSupervisionRestart(t, s)
	s.sendDigest(ctx)
	waitFor(t, "the recovered durable decision", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), g.Detail)
	})
}

// A failed queue/outbox write is not durable admission. In particular, the independent turn-told write must not make
// restart recovery suppress the only remaining evidence of the notification (#5732).
func TestFailedSupervisionQueueWriteDoesNotMarkTurnTold(t *testing.T) {
	st := &relayWriteFailure{Store: planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "queue-write-failure", Detail: "durable admission", At: time.Now()}
	markLeaderTurnSignalled(t, s, g)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	st.setFail(true)
	s.signal(g) // its initial outbox write fails too, as in the reported failure sequence
	accepted := s.deliverDigest(ctx, s.settings(ctx), "conv1", []superviseSignal{g}, testWeb, time.Now())
	if accepted {
		t.Error("a failed durable queue write was reported as accepted delivery")
	}

	if got := s.queuedFor("conv1"); got != 0 {
		t.Errorf("a relay write failure left %d messages apparently admitted", got)
	}
	entry, ok := s.turnOf(ctx, todo.ID)
	told := ok && entry.Signal != nil && entry.Signal.Told != nil
	if told {
		t.Errorf("the failed queue write finalized the turn receipt: %+v", entry.Signal)
		return
	}
	s.supervise.mu.Lock()
	_, pending := s.supervise.Pending[g.id()]
	s.supervise.mu.Unlock()
	if !pending {
		t.Fatal("the failed queue write did not restore the in-memory signal")
	}

	simulateSupervisionRestart(t, s)
	st.setFail(false)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	s.signal(g)
	waitFor(t, "the untold turn after relay recovery", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), g.Detail)
	})
}

func TestFailedQueuedSupervisionReplacementDoesNotMarkTurnTold(t *testing.T) {
	st := &relayWriteFailure{Store: planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "old-queued", Detail: "old queued text", At: time.Now()}
	if n := s.queueRelay("conv1", relayMsg{Tool: superviseTool, Text: old.Detail, Signals: encodeDigestSignals([]superviseSignal{old}), At: time.Now()}); n != 1 {
		t.Fatalf("queue the original supervision message: %d", n)
	}
	s.relays.mu.Lock()
	before := s.relays.st.Queue["conv1"][0]
	s.relays.mu.Unlock()

	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "replacement-write-failure", Detail: "replacement admission", At: time.Now()}
	markLeaderTurnSignalled(t, s, g)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	st.setFail(true)
	s.signal(g)
	accepted := s.deliverDigest(ctx, s.settings(ctx), "conv1", []superviseSignal{g}, testWeb, time.Now())
	if accepted {
		t.Error("a failed queued-message replacement was reported as accepted delivery")
	}
	s.relays.mu.Lock()
	after := s.relays.st.Queue["conv1"][0]
	s.relays.mu.Unlock()
	if after.Text != before.Text || after.Signals != before.Signals {
		t.Errorf("the failed replacement changed the original queue entry: before=%+v after=%+v", before, after)
	}
	entry, ok := s.turnOf(ctx, todo.ID)
	if ok && entry.Signal != nil && entry.Signal.Told != nil {
		t.Errorf("the failed replacement finalized the new turn receipt: %+v", entry.Signal)
	}
}

// Queue admission and outbox acknowledgment are one relay-state write. An older crash state with both is reconciled.
func TestQueuedSupervisionAndOutboxAreAtomic(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, _, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "queued-once", At: time.Now()}
	s.signal(g)
	signals := []superviseSignal{g}
	if s.queueRelay("conv1", relayMsg{Tool: superviseTool, Text: "queued", Signals: encodeDigestSignals(signals), At: time.Now()}) != 1 {
		t.Fatal("the supervision message was not queued")
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("queue admission left the same signal in the outbox: %+v", got)
	}
	// Reproduce the pre-fix crash window: both the durable queue and outbox contain the exact stretch.
	s.updateSupervisePending(func(pending map[string]superviseSignal) { pending[g.id()] = g })
	simulateSupervisionRestart(t, s)
	s.restoreSupervisePending(context.Background())
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the queued signal was not reconciled from the outbox: %+v", got)
	}
	s.supervise.mu.Lock()
	_, restored := s.supervise.Pending[g.id()]
	s.supervise.mu.Unlock()
	if restored {
		t.Fatal("the queued signal was restored for a second delivery")
	}
}

// A real send succeeded but its ACK was lost. On restart an offline dedup hit retries the real send instead of stranding it.
func TestOfflineLeaderDedupHitRetriesPending(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "dedup-after-restart", At: time.Now()}
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	s.signal(g)
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	if !s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{g}, testWeb, time.Now()) {
		t.Fatal("the initial real send failed")
	}
	s.updateSupervisePending(func(pending map[string]superviseSignal) { pending[g.id()] = g }) // ACK lost after that send
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusOffline})
	simulateSupervisionRestart(t, s)
	s.restoreSupervisePending(context.Background())
	s.supervise.mu.Lock()
	s.supervise.Pending = map[string]superviseSignal{} // sendDigest took the stretch out for this delivery attempt
	s.supervise.mu.Unlock()
	if s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{g}, testWeb, time.Now()) {
		t.Fatal("the deduplicated offline retry is not synchronous delivery")
	}
	waitFor(t, "the offline dedup retry's real-send acknowledgment", func() bool { return len(storedSupervisePending(t, s)) == 0 })
}

// The crash window after a real send's outbox ACK but before its turn receipt is recovered by the next dedup hit.
// Signals filtered as moot need the same receipt; neither path may wait for the dedup window to expire and replay.
func TestLeaderEmptyDeliveryMarksTurnToldAfterRestart(t *testing.T) {
	for _, mode := range []string{"dedup hit", "moot"} {
		t.Run(mode, func(t *testing.T) {
			st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
			s, f, todo := newSupervisedServiceOn(t, st)
			s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
			ctx := context.Background()
			if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
				t.Fatal(err)
			}
			g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "leader-empty-" + strings.ReplaceAll(mode, " ", "-"), At: time.Now()}
			s.signal(g)
			markLeaderTurnSignalled(t, s, g)
			f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
			if mode == "dedup hit" {
				reserveUndelivered(t, s, g)
				s.ackSupervisePending([]superviseSignal{g}) // the real send's ACK landed; its turn receipt did not
			} else {
				closed := todoNow(s, todo.ID)
				now := time.Now().UTC()
				closed.DoneAt = &now
				putTodo(s, closed)
			}
			lead := TodoAgent{MachineID: "box", SessionID: "s1"}
			if s.deliverToLeaderAgent(ctx, lead, []superviseSignal{g}, testWeb, time.Now()) {
				t.Fatal("an empty dedup/moot batch must not report a new send")
			}
			requireLeaderTurnToldAfterRestart(t, s, g)
		})
	}
}

// reserveUndelivered simulates a crash after dedup was reserved but before any delivery or queue admission.
func reserveUndelivered(t *testing.T, s *Service, g superviseSignal) {
	t.Helper()
	entry, ok := s.digestEntry(context.Background(), g, testWeb)
	if !ok {
		t.Fatal("the test signal is not renderable")
	}
	s.supervise.dedupMu.Lock()
	defer s.supervise.dedupMu.Unlock()
	// sendDigest takes the stretch out of the in-memory gather before reserving it; only the durable outbox then
	// records that it has not been delivered or admitted to the relay queue.
	s.supervise.mu.Lock()
	delete(s.supervise.Pending, g.id())
	s.supervise.Sent[g.id()] = g.Key
	s.supervise.mu.Unlock()
	_, _, _, err := s.reserveSupervision(context.Background(), []prompts.SuperviseEntry{entry}, []superviseSignal{g}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
}

// A dedup reservation is not delivery evidence: a still-pending needs-user signal must be delivered after restart.
func TestConversationDedupReservationDoesNotErasePending(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "reserved-not-delivered", Detail: "要用户决定：选择发布方式", At: time.Now()}
	s.signal(g)
	reserveUndelivered(t, s, g)
	simulateSupervisionRestart(t, s)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	s.sendDigest(context.Background())
	if got := strings.Join(f.noticesTo("conv1"), "\n"); !strings.Contains(got, "选择发布方式") {
		t.Fatalf("a dedup reservation erased the undelivered signal:\n%s", got)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the delivered signal stayed pending: %+v", got)
	}
}

func TestLegacyReservedEscalationSurvivesRestartAndReview(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	freezeDigestTimers(t.Context(), s)
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, SupervisorUp: true, To: "conv1", Key: "reserved-warning", Detail: "Check this assignment", At: time.Now()}
	s.signal(g)
	reserveUndelivered(t, s, g)
	var rs relayState
	if _, err := st.Setting(t.Context(), relayKey, &rs); err != nil {
		t.Fatal(err)
	}
	rs.SupervisePending[todo.ID+"|worker_fault"] = rs.SupervisePending[g.id()]
	delete(rs.SupervisePending, g.id())
	if err := st.PutSetting(t.Context(), relayKey, rs); err != nil {
		t.Fatal(err)
	}
	simulateSupervisionRestart(t, s)
	s.sendDigest(t.Context())
	if got := f.noticesTo("conv1"); len(got) != 1 || !strings.Contains(got[0], todo.ID) {
		t.Fatalf("replayed warning = %v", got)
	}
	if pending := storedSupervisePending(t, s); len(pending) != 0 {
		t.Fatalf("unacknowledged: %+v", pending)
	}
	g.Key = "next-warning"
	s.signal(g)
	if taken := s.takePending(todo.ID, sigWorkerFault); len(taken) != 1 || taken[0].Key != g.Key {
		t.Fatalf("review missed warning: %+v", taken)
	}
}

// A newer stretch can replace the outbox after an older reservation but before delivery. Its different Key must not
// make that unproven reservation look like a successful send after a restart.
func TestNewerPendingAfterUndeliveredReservationIsNotDeduplicated(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	first := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "reserved-old", Detail: "要用户决定：选择发布方式", At: time.Now()}
	s.signal(first)
	reserveUndelivered(t, s, first)
	newer := first
	newer.Key = "pending-new"
	s.signal(newer)
	simulateSupervisionRestart(t, s)
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	s.sendDigest(context.Background())
	if got := strings.Join(f.noticesTo("conv1"), "\n"); !strings.Contains(got, newer.Detail) {
		t.Fatalf("the older undelivered reservation hid its newer pending replacement:\n%s", got)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the delivered replacement stayed pending: %+v", got)
	}
}

// A replacement gathered after the predecessor's real send but before its ACK is an ordinary duplicate. The ACK must
// remove that predecessor's retry evidence without acknowledging the newer stretch itself.
func TestDeliveredPredecessorDoesNotAcknowledgeASeparateTurn(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	first := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "sent-old", Detail: "要用户决定：选择发布方式", At: time.Now()}
	s.signal(first)
	reserveUndelivered(t, s, first)
	newer := first
	newer.Key = "replacement-after-send"
	s.signal(newer)
	s.ackSupervisePending([]superviseSignal{first}) // the real send succeeded; only its ACK was delayed
	s.superviseTimes = superviseTimings{gather: 1, every: 1, urgent: 1}
	s.sendDigest(context.Background())
	if got := strings.Join(f.noticesTo("conv1"), "\n"); !strings.Contains(got, newer.Detail) {
		t.Fatalf("a distinct replacement turn did not wake Main:\n%s", got)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the deduplicated replacement stayed pending: %+v", got)
	}
}

// One member's dedup hit cannot hide it in a mixed batch nor let another member's delivery acknowledge it.
func TestMixedDedupBatchDeliversEveryPending(t *testing.T) {
	ctx := t.Context()
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	freezeDigestTimers(ctx, s)
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "mixed-old", Detail: "旧的用户决定", At: time.Now()}
	newer := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "mixed-new", Detail: "新的未判断停止", At: time.Now()}
	s.signal(old)
	reserveUndelivered(t, s, old)
	s.signal(newer)
	// The first stretch was already extracted for its undelivered attempt; a restart restores both durable members.
	simulateSupervisionRestart(t, s)
	s.sendDigest(ctx)
	got := strings.Join(f.noticesTo("conv1"), "\n")
	if !strings.Contains(got, old.Detail) || !strings.Contains(got, newer.Detail) {
		t.Fatalf("the mixed batch dropped a pending member:\n%s", got)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the mixed batch left delivered members pending: %+v", got)
	}
}

// Task leaders use the same rule for mixed batches, including an older dedup-reserved member.
func TestTaskLeaderMixedDedupBatchDeliversEveryPending(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.supervise.digestMu.Lock() // a worker fault is due at once, whatever the timings: only the test's own delivery sends it
	defer s.supervise.digestMu.Unlock()
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "leader-mixed-old", Detail: "旧的 worker 决定", At: time.Now()}
	newer := superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "leader-mixed-new", Detail: "新的 worker 停止", At: time.Now()}
	s.signal(old)
	reserveUndelivered(t, s, old)
	s.signal(newer)
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	s.supervise.dedupMu.Lock()
	delivered := s.deliverToLeaderAgent(context.Background(), lead, []superviseSignal{old, newer}, testWeb, time.Now())
	s.supervise.dedupMu.Unlock()
	if !delivered {
		t.Fatal("the mixed leader batch was not delivered")
	}
	messages := deliveredTo(f, "s1")
	if len(messages) == 0 || !strings.Contains(messages[len(messages)-1], old.Detail) || !strings.Contains(messages[len(messages)-1], newer.Detail) {
		t.Fatalf("the leader's mixed batch dropped a member: %q", messages)
	}
	if got := storedSupervisePending(t, s); len(got) != 0 {
		t.Fatalf("the leader's mixed batch left delivered members pending: %+v", got)
	}
}

// A mixed real send also covers the members suppressed by dedup. Their pre-reservation ledger receipts must land with
// the delivered member's receipt, including on the leader path's asynchronous recovery.
func TestLeaderMixedDeliveryMarksDedupHitTurnTold(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	other := Todo{ID: "other-worker", Title: "Other worker", Origin: "conv1", Supervision: &Supervision{Supervisor: "box/s1", State: reviewPending}}
	putTodo(s, other)
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "leader-mixed-acknowledged", At: time.Now()}
	newer := superviseSignal{Todo: other.ID, Kind: sigWorkerStopped, Key: "leader-mixed-new-send", At: time.Now()}
	s.signal(old)
	markLeaderTurnSignalled(t, s, old)
	reserveUndelivered(t, s, old)
	s.ackSupervisePending([]superviseSignal{old})
	s.signal(newer)
	markLeaderTurnSignalled(t, s, newer)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, State: proto.StateWorking})
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	if !s.deliverToLeaderAgent(ctx, lead, []superviseSignal{old, newer}, testWeb, time.Now()) {
		t.Fatal("the mixed leader batch's new member was not delivered")
	}
	requireLeaderTurnToldAfterRestart(t, s, old)
	requireLeaderTurnToldAfterRestart(t, s, newer)
}

func TestRetiredPRSignalsAreDiscardedFromPendingAndQueuedDelivery(t *testing.T) {
	s, _, todo := newSupervisedServiceOn(t, newMemRepoStore())
	ctx := t.Context()
	old := []superviseSignal{
		{Todo: todo.ID, Kind: "pr_merged", Key: "test-merge"},
		{Todo: todo.ID, Kind: "pr_conflict", Key: "test-conflict"},
		{Todo: todo.ID, Kind: "pr_event", Key: "test-event"},
		{Todo: todo.ID, Kind: "draft_pr", Key: "test-draft"},
		{Todo: todo.ID, Kind: "review", Key: "external-pr@test"},
	}
	current := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "test-report"}
	s.updateSupervisePending(func(pending map[string]superviseSignal) {
		for _, g := range old {
			pending[g.id()] = g
		}
		pending[current.id()] = current
	})
	simulateSupervisionRestart(t, s)
	s.restoreSupervisePending(ctx)
	if pending := storedSupervisePending(t, s); len(pending) != 1 || pending[current.id()].Key != current.Key {
		t.Fatalf("restored outbox = %+v", pending)
	}
	if _, stale, keep := s.recheckQueuedDigest(ctx, "conv1", relayMsg{Tool: superviseTool, Signals: encodeDigestSignals(old)}); !stale || keep {
		t.Fatalf("retired PR digest: stale=%v keep=%v", stale, keep)
	}
}
