package assistant

import (
	"context"
	"encoding/json"
	"errors"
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

const watchedPull = "https://code.example.com/team/repo/pull/9"

// watchStore keeps the condition engine's state beside the repository links.
type watchStore struct {
	*memRepoStore
	cmu   sync.Mutex
	state json.RawMessage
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

// argsDevs are computers whose nodes take condition probes, with per-watch arguments and/or delivery_link when set.
type argsDevs struct {
	*fleetDevs
	args         bool
	deliveryLink bool
}

func (d argsDevs) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.Conditions ||
		d.args && capability == nodeproto.ConditionArgs ||
		d.deliveryLink && capability == nodeproto.ConditionDeliveryLink
}

// acceptedWithPull is a closed to-do whose delivery is the pull request watchedPull, on an assistant whose computer
// answers the delivery_link probe with state (an error when state is "").
func acceptedWithPull(t *testing.T, args, deliveryLink bool, state *string) (*Service, *watchStore, Todo, *int) {
	t.Helper()
	st := &watchStore{memRepoStore: newMemRepoStore()}
	s, f := newQuietServiceOn(t, st)
	ctx := context.Background()
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	s.devs = argsDevs{fleetDevs: newFleetDevs(), args: args, deliveryLink: deliveryLink}
	probes := 0
	f.answerNode(proto.MethodConditionProbe, func(device string, raw json.RawMessage) (any, error) {
		var p proto.ConditionProbe
		_ = json.Unmarshal(raw, &p)
		probes++
		if device != "server" || p.Command != "delivery_link" || len(p.Args) != 3 || p.Args[2] != watchedPull {
			t.Errorf("probe on %s: %+v", device, p)
		}
		if *state == "" {
			return nil, errors.New("probe is not configured on this node")
		}
		return proto.ConditionSample{State: "exit:0", Matched: true, Value: *state}, nil
	})
	todo, err := s.createTodo(ctx, "Fix the export", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTodoRepositoryLinks(ctx, todo.ID, "repo_team_repo", repository.LinksInput{Links: []repository.LinkInput{
		{URL: watchedPull}, {URL: "https://code.example.com/team/repo/pull/10", Role: "reference"}}}); err != nil {
		t.Fatal(err)
	}
	if closed, err := s.closeTodo(ctx, todo.ID, reviewClose(true, "accepted"), nil); err != nil || !closed {
		t.Fatalf("close: %v, %v", closed, err)
	}
	return s, st, todoNow(s, todo.ID), &probes
}

func TestAnAcceptedTodosOpenRequestIsWatchedPastItsClosureAndToldOncePerState(t *testing.T) {
	state := `{"state":"open","review":"pending"}`
	s, st, todo, probes := acceptedWithPull(t, true, true, &state)
	holdDigests(s) // inspect each queued update before the background dispatcher consumes it
	ctx := context.Background()
	s.watchDelivery(ctx, todo)
	s.watchDelivery(ctx, todo) // accepted again after a reopen: still one watch
	watches := st.streams(t)
	if len(watches) != 1 || watches[0].Label != watchedPull || watches[0].Owner.Todo != todo.ID || *probes != 1 {
		t.Fatalf("watches %+v after %d probes", watches, *probes)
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

func TestAnAcceptedTodoWithoutTheCapabilityAProbeOrAnOpenRequestIsNotWatched(t *testing.T) {
	for _, c := range []struct {
		name         string
		args         bool
		deliveryLink bool
		state        string
		wantProbes   int
	}{
		{"node without per-watch arguments", false, true, `{"state":"open"}`, 0},
		{"node without delivery_link capability", true, false, "", 0},
		{"configured probe failed at runtime", true, true, "", 1},
		{"request merged already", true, true, `{"state":"merged"}`, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, st, todo, probes := acceptedWithPull(t, c.args, c.deliveryLink, &c.state)
			s.watchDelivery(context.Background(), todo)
			if got := st.streams(t); len(got) != 0 || *probes != c.wantProbes {
				t.Fatalf("watches=%+v probes=%d (want %d)", got, *probes, c.wantProbes)
			}
		})
	}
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
