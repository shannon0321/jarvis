package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	watchedPull  = "https://code.example.com/team/repo/pull/9"
	watchedPull2 = "https://code.example.com/team/repo/pull/11"
)

// watchStore keeps the condition engine's state beside the repository links.
type watchStore struct {
	*memRepoStore
	cmu         sync.Mutex
	state       json.RawMessage
	onReadRepos func()
}

func (w *watchStore) TodoRepositories(ctx context.Context, id string) (repository.TaskSet, error) {
	w.cmu.Lock()
	hook := w.onReadRepos
	w.cmu.Unlock()
	if hook != nil {
		hook()
	}
	return w.memRepoStore.TodoRepositories(ctx, id)
}

func (w *watchStore) LoadConditions(context.Context) (json.RawMessage, error) {
	w.cmu.Lock()
	defer w.cmu.Unlock()
	if w.state == nil {
		return json.RawMessage("{}"), nil
	}
	return w.state, nil
}

func (w *watchStore) SaveConditions(_ context.Context, raw json.RawMessage) error {
	w.cmu.Lock()
	defer w.cmu.Unlock()
	w.state = raw
	return nil
}

func (w *watchStore) streams(t *testing.T) []conditions.Watch {
	t.Helper()
	w.cmu.Lock()
	defer w.cmu.Unlock()
	var st conditions.State
	if w.state != nil {
		if err := json.Unmarshal(w.state, &st); err != nil {
			t.Fatal(err)
		}
	}
	var out []conditions.Watch
	for _, w := range st.Watches {
		if w.Stream {
			out = append(out, w)
		}
	}
	return out
}

type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *logCapture) printf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logCapture) countContaining(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, sub) {
			n++
		}
	}
	return n
}

// argsDevs are computers whose nodes take condition probes, with configurable capabilities and connection timestamp.
type argsDevs struct {
	*fleetDevs
	mu           sync.Mutex
	args         bool
	probeCaps    bool
	deliveryLink bool
	connectedAt  time.Time
}

func (d *argsDevs) NodeAnnounced(_, capability string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return capability == nodeproto.Conditions ||
		d.args && capability == nodeproto.ConditionArgs ||
		d.probeCaps && capability == nodeproto.ConditionProbeCaps ||
		d.deliveryLink && capability == nodeproto.ConditionDeliveryLink
}

func (d *argsDevs) ConnectedAt(string) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.connectedAt
}

func (d *argsDevs) setConnection(args, probeCaps, deliveryLink bool, connectedAt time.Time) {
	d.mu.Lock()
	d.args, d.probeCaps, d.deliveryLink, d.connectedAt = args, probeCaps, deliveryLink, connectedAt
	d.mu.Unlock()
}

type deliveryWatchFixture struct {
	s       *Service
	st      *watchStore
	devs    *argsDevs
	logs    *logCapture
	todo    Todo
	mu      sync.Mutex
	probes  int
	state   string
	probeEr error
	onProbe func()
}

func (fx *deliveryWatchFixture) probeCount() int {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.probes
}

func (fx *deliveryWatchFixture) setProbeResult(state string, err error) {
	fx.mu.Lock()
	fx.state, fx.probeEr = state, err
	fx.mu.Unlock()
}

func (fx *deliveryWatchFixture) setOnProbe(fn func()) {
	fx.mu.Lock()
	fx.onProbe = fn
	fx.mu.Unlock()
}

func newDeliveryWatchService(t testing.TB, st Store, logf func(string, ...any)) (*Service, *fakeHub) {
	t.Helper()
	old := quietNoticeDelay
	quietNoticeDelay = 30 * time.Millisecond
	t.Cleanup(func() { quietNoticeDelay = old })
	f := newFakeHub()
	f.sessions["box"] = nil
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return st }, Logf: logf}))
	s.supervise.digestMu.Lock()
	s.agentReach = agentReachPolicy{2, time.Millisecond, 200 * time.Millisecond}
	s.supervise.digestMu.Unlock()
	shortSupervise(t, s)
	f.mu.Lock()
	f.hello.Assistant.MachineID = "server"
	f.known["conv1"] = true
	f.mu.Unlock()
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	return s, f
}

// acceptedWithPulls is a closed to-do whose delivery links are links (plus a reference link), on an assistant whose
// computer answers delivery_link probes with state/probeErr.
func acceptedWithPulls(t *testing.T, args, probeCaps, deliveryLink bool, state string, probeErr error, links ...string) *deliveryWatchFixture {
	t.Helper()
	st := &watchStore{memRepoStore: newMemRepoStore()}
	logs := &logCapture{}
	s, f := newDeliveryWatchService(t, st, logs.printf)
	ctx := context.Background()
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	devs := &argsDevs{
		fleetDevs:    newFleetDevs(),
		args:         args,
		probeCaps:    probeCaps,
		deliveryLink: deliveryLink,
		connectedAt:  time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}
	s.devs = devs
	fx := &deliveryWatchFixture{s: s, st: st, devs: devs, logs: logs, state: state, probeEr: probeErr}
	if len(links) == 0 {
		links = []string{watchedPull}
	}
	allowed := map[string]bool{}
	repoLinks := make([]repository.LinkInput, 0, len(links)+1)
	for _, u := range links {
		allowed[u] = true
		repoLinks = append(repoLinks, repository.LinkInput{URL: u})
	}
	repoLinks = append(repoLinks, repository.LinkInput{URL: "https://code.example.com/team/repo/pull/10", Role: "reference"})

	f.mu.Lock()
	if f.beforeNodeCall == nil {
		f.beforeNodeCall = map[string]func(){}
	}
	f.beforeNodeCall[proto.MethodConditionProbe] = func() {
		fx.mu.Lock()
		hook := fx.onProbe
		fx.mu.Unlock()
		if hook != nil {
			hook()
		}
	}
	f.mu.Unlock()

	f.answerNode(proto.MethodConditionProbe, func(device string, raw json.RawMessage) (any, error) {
		var p proto.ConditionProbe
		_ = json.Unmarshal(raw, &p)
		fx.mu.Lock()
		fx.probes++
		curState, curErr := fx.state, fx.probeEr
		fx.mu.Unlock()
		if device != "server" || p.Command != "delivery_link" || len(p.Args) != 3 || !allowed[p.Args[2]] {
			t.Errorf("probe on %s: %+v", device, p)
		}
		if curErr != nil {
			return nil, curErr
		}
		return proto.ConditionSample{State: "exit:0", Matched: true, Value: curState}, nil
	})
	todo, err := s.createTodo(ctx, "Fix the export", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTodoRepositoryLinks(ctx, todo.ID, "repo_team_repo", repository.LinksInput{Links: repoLinks}); err != nil {
		t.Fatal(err)
	}
	if closed, err := s.closeTodo(ctx, todo.ID, reviewClose(true, "accepted"), nil); err != nil || !closed {
		t.Fatalf("close: %v, %v", closed, err)
	}
	fx.todo = todoNow(s, todo.ID)
	return fx
}

func TestAnAcceptedTodosOpenRequestIsWatchedPastItsClosureAndToldOncePerState(t *testing.T) {
	fx := acceptedWithPulls(t, true, true, true, `{"state":"open","review":"pending"}`, nil)
	s, st, todo := fx.s, fx.st, fx.todo
	holdDigests(s) // inspect each queued update before the background dispatcher consumes it
	ctx := context.Background()
	s.watchDelivery(ctx, todo)
	s.watchDelivery(ctx, todo) // accepted again after a reopen: still one watch
	watches := st.streams(t)
	if len(watches) != 1 || watches[0].Label != watchedPull || watches[0].Owner.Todo != todo.ID || fx.probeCount() != 1 {
		t.Fatalf("watches %+v after %d probes", watches, fx.probeCount())
	}
	if todoNow(s, todo.ID).DoneAt == nil {
		t.Fatal("the to-do is open")
	}
	host := conditionHost{s}
	observe := func(value string) bool {
		t.Helper()
		terminal, err := host.Observed(ctx, watches[0], proto.ConditionSample{State: "exit:0", Matched: true, Value: value})
		if err != nil {
			t.Fatal(err)
		}
		return terminal
	}
	if observe(`{"state":"open","review":"approved"}`) || observe(`{"review":"approved","state":"open"}`) {
		t.Fatal("an open request ended its watch")
	}
	pendingUpdates := func() (updates []superviseSignal) {
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		for _, g := range s.supervise.Pending {
			if g.Kind == sigDeliveryUpdate {
				updates = append(updates, g)
			}
		}
		return updates
	}
	approved := pendingUpdates()
	if len(approved) != 1 {
		t.Fatalf("updates %+v, want one for the approved state", approved)
	}
	if observe(`{"state":"open","checks":"failing","review":"approved"}`) {
		t.Fatal("an open request ended its watch")
	}
	updates := pendingUpdates()
	if len(updates) != 2 {
		t.Fatalf("updates %+v, want one per distinct state", updates)
	}
	first, _ := supervision.FingerprintKey(supervision.Signal(updates[0]))
	second, _ := supervision.FingerprintKey(supervision.Signal(updates[1]))
	if first == second || updates[0].To != s.conversationAbove(ctx, todo) {
		t.Fatalf("fingerprints %q %q, to %q", first, second, updates[0].To)
	}
	entry, ok := s.digestEntry(ctx, approved[0], "https://persona.example.com")
	if !ok || entry.ID != todo.ID || !strings.Contains(entry.Detail, watchedPull) {
		t.Fatalf("entry of a closed to-do's update: %+v, %v", entry, ok)
	}
	if !observe(`{"state":"merged"}`) || !observe(`{"state":"closed"}`) {
		t.Fatal("a merged or closed request kept its watch")
	}
	entry.ID, entry.Link = "todo_example1", "https://persona.example.com/todos/todo_example1"
	golden(t, "supervise.delivery_update", prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}}))
}

func TestAnAcceptedTodoDeliveryWatchCapabilityMatrix(t *testing.T) {
	openState := `{"state":"open"}`
	runtimeErr := &rpc.Error{Code: "timeout", Message: "probe timed out"}
	for _, c := range []struct {
		name         string
		args         bool
		probeCaps    bool
		deliveryLink bool
		state        string
		probeErr     error
		wantWatches  int
		wantProbes   int
		wantLogs     int
	}{
		{"node without per-watch arguments", false, true, true, openState, nil, 0, 0, 0},
		{"upgraded configured node watches open request", true, true, true, openState, nil, 1, 1, 0},
		{"upgraded unconfigured node skips with zero probes", true, true, false, openState, nil, 0, 0, 0},
		{"upgraded configured node skips merged request", true, true, true, `{"state":"merged"}`, nil, 0, 1, 0},
		{"upgraded configured node logs runtime error", true, true, true, "", runtimeErr, 0, 1, 1},
		{"legacy configured node stays compatible", true, false, false, openState, nil, 1, 1, 0},
		{"legacy unconfigured plain error stays quiet", true, false, false, "", errors.New("probe is not configured on this node"), 0, 1, 0},
		{"legacy unconfigured coded error stays quiet", true, false, false, "", &rpc.Error{Code: nodeproto.CodeProbeNotConfigured, Message: "probe is not configured on this node"}, 0, 1, 0},
		{"legacy different RPC code with legacy text is logged", true, false, false, "", &rpc.Error{Code: "other_error", Message: "probe is not configured on this node"}, 0, 1, 1},
		{"legacy genuine runtime error is logged", true, false, false, "", runtimeErr, 0, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := acceptedWithPulls(t, c.args, c.probeCaps, c.deliveryLink, c.state, c.probeErr)
			fx.s.watchDelivery(context.Background(), fx.todo)
			if gotW, gotP, gotL := len(fx.st.streams(t)), fx.probeCount(), fx.logs.countContaining("not watched"); gotW != c.wantWatches || gotP != c.wantProbes || gotL != c.wantLogs {
				t.Fatalf("watches=%d probes=%d not_watched_logs=%d, want %d/%d/%d", gotW, gotP, gotL, c.wantWatches, c.wantProbes, c.wantLogs)
			}
		})
	}
}

func TestAnAcceptedTodoLegacyUnconfiguredProbeCachesPerConnectionAndResetsOnReconnect(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	t.Run("suppresses repeated probes on same connection and resets on new connection identity", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", errors.New("probe is not configured on this node"), watchedPull, watchedPull2)
		fx.devs.setConnection(true, false, false, t1)

		// First call on t1 probes once across 2 links, caches unconfigured, and logs nothing.
		fx.s.watchDelivery(ctx, fx.todo)
		// Second call on the same connection t1 makes zero probes.
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 || len(fx.st.streams(t)) != 0 || fx.logs.countContaining("not watched") != 0 {
			t.Fatalf("same connection: probes=%d watches=%d logs=%d, want 1/0/0", fx.probeCount(), len(fx.st.streams(t)), fx.logs.countContaining("not watched"))
		}

		// Reconnect with a new connection timestamp (now configured on legacy node) invalidates the cache.
		fx.devs.setConnection(true, false, false, t2)
		fx.setProbeResult(`{"state":"open"}`, nil)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 3 || len(fx.st.streams(t)) != 2 || fx.logs.countContaining("not watched") != 0 {
			t.Fatalf("after reconnect: probes=%d watches=%d logs=%d, want 3/2/0", fx.probeCount(), len(fx.st.streams(t)), fx.logs.countContaining("not watched"))
		}
	})

	t.Run("resets on NodeDetached when disconnected even if reconnect reuses timestamp", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", &rpc.Error{Code: nodeproto.CodeProbeNotConfigured, Message: "probe is not configured on this node"})
		fx.devs.setConnection(true, false, false, t1)
		fx.s.watchDelivery(ctx, fx.todo)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 {
			t.Fatalf("before detach: probes=%d, want 1", fx.probeCount())
		}

		// Real devices.detach clears ConnectedAt before spawning async NodeDetached.
		fx.devs.setConnection(true, false, false, time.Time{})
		fx.s.NodeDetached("server")
		fx.devs.setConnection(true, false, false, t1)
		fx.setProbeResult(`{"state":"open"}`, nil)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 2 || len(fx.st.streams(t)) != 1 {
			t.Fatalf("after detach: probes=%d watches=%d, want 2/1", fx.probeCount(), len(fx.st.streams(t)))
		}
	})

	t.Run("late async NodeDetached does not erase a newer active connection entry", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", errors.New("probe is not configured on this node"))
		fx.devs.setConnection(true, false, false, t2)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 {
			t.Fatalf("initial t2 probe: probes=%d, want 1", fx.probeCount())
		}

		// A late NodeDetached from an older connection arrives while t2 is active and cached.
		fx.s.NodeDetached("server")
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 || fx.logs.countContaining("not watched") != 0 {
			t.Fatalf("after late detach while t2 active: probes=%d logs=%d, want 1/0", fx.probeCount(), fx.logs.countContaining("not watched"))
		}
	})

	t.Run("concurrent accepts on legacy unconfigured node coalesce into one probe", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", errors.New("probe is not configured on this node"))
		fx.devs.setConnection(true, false, false, t1)

		reposRead := make(chan struct{}, 2)
		fx.st.cmu.Lock()
		fx.st.onReadRepos = func() { reposRead <- struct{}{} }
		fx.st.cmu.Unlock()

		probeStarted := make(chan struct{}, 2)
		releaseProbe := make(chan struct{})
		fx.setOnProbe(func() {
			probeStarted <- struct{}{}
			<-releaseProbe
		})

		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				fx.s.watchDelivery(ctx, fx.todo)
			}()
		}

		// Both goroutines pass the fast-path cache check and read repos while the single probe is in flight.
		<-reposRead
		<-reposRead
		<-probeStarted
		close(releaseProbe)
		wg.Wait()

		if fx.probeCount() != 1 || len(fx.st.streams(t)) != 0 || fx.logs.countContaining("not watched") != 0 {
			t.Fatalf("concurrent legacy accepts: probes=%d watches=%d logs=%d, want 1/0/0", fx.probeCount(), len(fx.st.streams(t)), fx.logs.countContaining("not watched"))
		}
	})

	t.Run("genuine runtime error on legacy node is logged and never cached", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", errors.New("command exited 1"))
		fx.devs.setConnection(true, false, false, t1)

		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 || fx.logs.countContaining("not watched") != 1 {
			t.Fatalf("first runtime failure: probes=%d logs=%d, want 1/1", fx.probeCount(), fx.logs.countContaining("not watched"))
		}

		// Recovery on the same connection t1 still probes and watches because runtime errors are not cached.
		fx.setProbeResult(`{"state":"open"}`, nil)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 2 || len(fx.st.streams(t)) != 1 || fx.logs.countContaining("not watched") != 1 {
			t.Fatalf("after recovery on same connection: probes=%d watches=%d logs=%d, want 2/1/1", fx.probeCount(), len(fx.st.streams(t)), fx.logs.countContaining("not watched"))
		}
	})

	t.Run("upgrading from cached legacy node uses authoritative capabilities", func(t *testing.T) {
		fx := acceptedWithPulls(t, true, false, false, "", errors.New("probe is not configured on this node"))
		fx.devs.setConnection(true, false, false, t1)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 {
			t.Fatalf("legacy initial: probes=%d, want 1", fx.probeCount())
		}

		// Upgraded unconfigured node: zero probes and stale cache entry cleared.
		fx.devs.setConnection(true, true, false, t2)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 1 || len(fx.st.streams(t)) != 0 {
			t.Fatalf("upgraded unconfigured: probes=%d watches=%d, want 1/0", fx.probeCount(), len(fx.st.streams(t)))
		}

		// Upgraded configured node: probes and registers watch.
		fx.devs.setConnection(true, true, true, t2.Add(time.Minute))
		fx.setProbeResult(`{"state":"open"}`, nil)
		fx.s.watchDelivery(ctx, fx.todo)
		if fx.probeCount() != 2 || len(fx.st.streams(t)) != 1 {
			t.Fatalf("upgraded configured: probes=%d watches=%d, want 2/1", fx.probeCount(), len(fx.st.streams(t)))
		}
	})
}

func TestOnlyALeaseOwnersUnretriedFailureCountsAsFailed(t *testing.T) {
	s, _ := newQuietServiceOn(t, newMemRepoStore())
	devs := newFleetDevs()
	devs.add("box", "box")
	at := time.Now().Add(-time.Hour).UTC()
	devs.setSessions("box", []proto.Session{
		{SessionID: "crashed", Status: proto.StatusIdle, TurnError: "mediaresolve: request inline media budget exceeded (25165824)", TurnErrorKind: proto.TurnErrorUser, UpdatedAt: at},
		{SessionID: "retrying", Status: proto.StatusIdle, TurnError: "503 service unavailable", TurnErrorKind: proto.TurnErrorTransient, UpdatedAt: at},
		{SessionID: "limited", Status: proto.StatusIdle, TurnError: "usage limit reached", TurnErrorKind: proto.TurnErrorUsageLimit, UpdatedAt: at},
		{SessionID: "resumed", Status: proto.StatusWorking, TurnError: "invalid api key", TurnErrorKind: proto.TurnErrorUser, UpdatedAt: at},
		{SessionID: "fine", Status: proto.StatusIdle, UpdatedAt: at},
	})
	s.devs = devs
	host := conditionHost{s}
	for session, want := range map[string]bool{"crashed": true, "retrying": false, "limited": false, "resumed": false, "fine": false, "gone": false} {
		if when, failed := host.Failed(context.Background(), conditions.Ref{Machine: "box", Session: session}); failed != want || failed && !when.Equal(at) {
			t.Errorf("%s: failed %v at %v, want %v", session, failed, when, want)
		}
	}
}

// A watch that ends while its Agent's computer is away, or has not listed its sessions yet after a restart, wakes the
// Agent once the computer says it is there. An unknown session is not a missing one: its watch was dropped, and the Agent
// waited for good. One that watches such a session sees no change either.
func TestAWatchWaitsForAComputerThatHasNotListedYet(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	fd := newFleetDevs()
	fd.add("server", "server")
	box := fd.add("box", "box")
	box.away, box.unlisted = true, true
	s.devs = fd
	host, waiter := conditionHost{s}, conditions.Ref{Machine: "box", Session: "worker"}
	w := conditions.Watch{WatchSummary: assistantwire.WatchSummary{ID: "watch_1", State: "matched"}, Owner: waiter}
	if _, err := host.WakeReady(t.Context(), waiter, false); err == nil {
		t.Fatal("the wake of a session nobody knows of was taken for done")
	}
	probe := conditions.Probe{ConditionProbe: proto.ConditionProbe{Kind: "event"}, Machine: "box", Subject: "session_id", ID: "worker", Target: "done"}
	if sample, err := host.Probe(t.Context(), waiter, probe); err == nil {
		t.Fatalf("a session nobody knows of was seen as %q", sample.State)
	}
	fd.setSessions("box", []proto.Session{{SessionID: "worker", Agent: "claude", Status: proto.StatusIdle, State: proto.StateIdle}})
	fd.mu.Lock()
	box.away, box.unlisted = false, false
	fd.mu.Unlock()
	if ready, err := host.WakeReady(t.Context(), waiter, false); !ready || err != nil {
		t.Fatalf("returned worker ready=%v, err=%v", ready, err)
	}
	if err := host.Wake(t.Context(), w); err != nil || f.sentOnceTo("worker") != 1 {
		t.Fatalf("its computer is back: %v, woken %d times", err, f.sentOnceTo("worker"))
	}

	// An Agent that has ended, or may have the wake already, takes no later one: the watch is done with.
	for _, code := range []string{proto.CodeAgentStopped, assistantwire.CodeSendInDoubt} {
		f.mu.Lock()
		f.failSendOnce = map[string]error{"box/worker": &rpc.Error{Code: code, Message: code}}
		f.mu.Unlock()
		if err := host.Wake(t.Context(), w); err != nil {
			t.Fatalf("refused as %s: %v, want it let go", code, err)
		}
	}
	f.mu.Lock()
	f.failSendOnce["box/worker"] = &rpc.Error{Code: "agent_busy", Message: "later"}
	f.mu.Unlock()
	if err := host.Wake(t.Context(), w); err == nil {
		t.Fatal("a refusal that passes was taken for the end")
	}

	// Given up after a week: the owner is told of an Agent that still waits, one with a to-do that nobody supervises too. A
	// supervised to-do's is its supervisor's.
	of := func(supervised bool) conditions.Watch {
		todo, err := s.createTodo(t.Context(), "Waits", "Wait.", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if supervised {
			if err := s.superviseTodo(t.Context(), todo.ID, "conv1", []string{"Done"}, 15); err != nil {
				t.Fatal(err)
			}
		}
		theirs := w
		theirs.Owner.Todo = todo.ID
		return theirs
	}
	for _, c := range []struct {
		watch conditions.Watch
		tells int
	}{{w, 1}, {of(false), 1}, {of(true), 0}} {
		before := len(f.pushed())
		host.GaveUp(t.Context(), c.watch)
		if told := f.pushed()[before:]; len(told) != c.tells || c.tells == 1 && (told[0].SessionID != "worker" || told[0].DeviceID != "box" || told[0].Title == "" || told[0].Body == "") {
			t.Fatalf("on to-do %q: the owner was told %+v, want %d", c.watch.Owner.Todo, told, c.tells)
		}
	}
}

func (f *fakeHub) sentOnceTo(session string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.sentOnce {
		if p["session_id"] == session {
			n++
		}
	}
	return n
}
