package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devices/rollout"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// testNode is a node in this process: it answers what the manager asks, records it, and can send events and
// requests of its own.
type testNode struct {
	mu       sync.Mutex
	calls    []string // "method params"
	sessions []proto.Session
	peer     *rpc.Peer
	refuse   error // every call fails with it (a node error)
	// events are the one-way events it read; stall, when set, keeps it from reading on after one (a node that stopped
	// taking them) until closed.
	events []string
	stall  chan struct{}
	// info, when set, is what node.info answers (a node that announces the handshake's capabilities).
	info *proto.NodeInfo
	// refuseWatch: how many more session.watch calls of a session it refuses (a node just started, #6372).
	refuseWatch map[string]int
	// unknown: the methods it does not have (a node from before them).
	unknown map[string]bool
	// sessionsListHook can hold or fail the list response before the handler takes n.mu, forcing the manager to observe
	// the call before its answer has landed.
	sessionsListHook func() error
	// fileStarted / fileCancelled hold one file call until its RPC context ends, for cancellation tests.
	fileStarted, fileCancelled chan struct{}
	// lanes: it can frame its connection when asked, as a node does (rpc.Peer.EnableLanes).
	lanes bool
}

func (n *testNode) dial(context.Context) (net.Conn, error) {
	managerSide, nodeSide := net.Pipe()
	p := rpc.New("n", nodeSide)
	if n.lanes {
		p.EnableLanes(nodeproto.ControlLane, nodeproto.BulkLane)
	}
	p.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method == "sessions.list" && n.sessionsListHook != nil {
			if err := n.sessionsListHook(); err != nil {
				return nil, err
			}
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		n.calls = append(n.calls, method+" "+string(params))
		if n.unknown[method] {
			return nil, errors.New("unknown method " + method)
		}
		if (method == "file.copy" || method == "file.zip") && n.fileStarted != nil {
			close(n.fileStarted)
			<-ctx.Done()
			close(n.fileCancelled)
			return nil, ctx.Err()
		}
		switch method {
		case "node.info":
			if n.info != nil {
				return *n.info, nil
			}
			return proto.NodeInfo{Hostname: "box", OS: "linux", Arch: "amd64", Home: "/home/me", Version: "test"}, nil
		case "sessions.list":
			return map[string]any{"sessions": n.sessions}, nil
		case "session.watch":
			var w struct {
				SessionID string `json:"session_id"`
			}
			if _ = json.Unmarshal(params, &w); n.refuseWatch[w.SessionID] > 0 {
				n.refuseWatch[w.SessionID]--
				return nil, errors.New("transcript for session " + w.SessionID + " not found")
			}
		}
		if n.refuse != nil {
			return nil, n.refuse
		}
		return map[string]any{"ok": true, "method": method}, nil
	}
	p.OnEvent = func(event string, params json.RawMessage) {
		n.mu.Lock()
		n.events = append(n.events, event+" "+string(params))
		stall := n.stall
		n.mu.Unlock()
		if stall != nil {
			<-stall
		}
	}
	n.mu.Lock()
	n.peer = p
	n.mu.Unlock()
	go func() { _ = p.Serve(context.Background(), nodeSide); nodeSide.Close() }()
	return managerSide, nil
}

func (n *testNode) eventsSeen() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string{}, n.events...)
}

func (n *testNode) seen(prefix string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []string
	for _, c := range n.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func (n *testNode) current() *rpc.Peer {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.peer
}

// connectedMachine runs machine id of d on node n and waits until it is connected.
func connectedMachine(t *testing.T, d *Devices, id string, n *testNode) *Machine {
	t.Helper()
	m := newMachine(d, MachineConfig{ID: id, Name: id, Kind: "ssh"})
	m.dialNode = n.dial
	d.addEntry(m)
	runMachine(t, m)
	eventually(t, 5*time.Second, id+" connected", func() bool { return m.reachable() && len(n.seen("sessions.list")) > 0 })
	return m
}

// runMachine runs m until the test ends (or the returned cancel) and waits for run to return in t.Cleanup: a run left
// behind would still read package vars that a later test swaps. A run that does not end fails the test rather than
// hanging the package.
func runMachine(t *testing.T, m *Machine) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("[%s] run did not return after its context ended", m.cfg.ID)
		}
	})
	return cancel
}

// A call from the hub reaches the node; what goes wrong is coded so the hub knows it again: no such machine, the node
// offline, the node's own refusal as it is.
func TestCallCodesErrorsForTheHub(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{}
	connectedMachine(t, d, "box", n)
	out, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "box", Method: "fs.list", Params: json.RawMessage(`{"path":"/"}`), TimeoutMS: 2000})
	if err != nil || !strings.Contains(string(out), `"fs.list"`) {
		t.Fatalf("call: %s %v", out, err)
	}
	var re *rpc.Error
	if _, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "nope", Method: "fs.list"}); !errors.As(err, &re) || re.Code != devicewire.CodeNoDevice {
		t.Fatalf("no machine: %v", err)
	}
	n.mu.Lock()
	n.refuse = &rpc.Error{Code: "input_draft", Message: "a draft is in the way"}
	n.mu.Unlock()
	if _, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "box", Method: "session.send"}); !errors.As(err, &re) || re.Code != "input_draft" {
		t.Fatalf("the node's own refusal: %v", err)
	}
	off := newMachine(d, MachineConfig{ID: "off", Name: "off"})
	d.addEntry(off)
	if _, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "off", Method: "fs.list"}); !errors.As(err, &re) || re.Code != devicewire.CodeMachineOffline {
		t.Fatalf("offline: %v", err)
	}
	// The assistant's own calls (device.call, made here) keep the hub's kinds.
	if _, err := d.CallNode(context.Background(), "off", "fs.list", nil); !errors.Is(err, apierr.ErrOffline) {
		t.Fatalf("offline, from the manager itself: %v", err)
	}
	// What may have reached the node (its connection dropped with the call out, the time ran out) is coded apart
	// from what never left.
	for err, code := range map[error]string{rpc.ErrDropped: devicewire.CodeNodeClosed, context.DeadlineExceeded: devicewire.CodeDeadline,
		context.Canceled: devicewire.CodeNodeClosed, rpc.ErrClosed: devicewire.CodeMachineOffline} {
		if !errors.As(wireError(fmt.Errorf("box: %w", err)), &re) || re.Code != code {
			t.Fatalf("%v coded %v, want %s", err, wireError(err), code)
		}
	}
}

// Every event of a node goes on to the hub, in order; what is the manager's alone (state.put) is kept here and not
// sent on; its session list is the manager's too.
func TestEventsGoToTheHubAsTheyCame(t *testing.T) {
	d := newTestDevices(t)
	st := &nodeStates{memStore: newMemStore()}
	d.opts.Store = st
	n := &testNode{}
	m := connectedMachine(t, d, "box", n)
	m.noteWatch("session.watch", json.RawMessage(`{"session_id":"s1"}`)) // the hub watches s1: its last seq is kept
	p := n.current()
	_ = p.Notify("sessions.changed", map[string]any{"sessions": []proto.Session{{SessionID: "s1", Status: proto.StatusWorking}}})
	_ = p.Notify("session.items", map[string]any{"session_id": "s1", "items": []proto.Item{{Seq: 7, Kind: "user", Text: "hi"}}})
	_ = p.Notify("terminal.frame", map[string]any{"session_id": "s1", "seq": 1})
	_ = p.Notify("state.put", map[string]any{"session_id": "s1", "state": map[string]any{}})
	_ = p.Notify("stream.data", map[string]any{"id": "x", "data": "AA=="})
	f := d.host()
	eventually(t, 5*time.Second, "the events at the hub", func() bool { return len(f.eventsOf("box", "stream.data")) == 1 })
	f.mu.Lock()
	var names []string
	for _, e := range f.events {
		if e.MachineID == "box" {
			names = append(names, e.Event)
		}
	}
	f.mu.Unlock()
	want := []string{"sessions.changed", "sessions.changed", "session.items", "terminal.frame", "stream.data"}
	if !slices.Equal(names, want) { // the first: the list as the node gave it on connecting
		t.Fatalf("forwarded %v, want %v", names, want)
	}
	if s, ok := m.session("s1"); !ok || s.Status != proto.StatusWorking {
		t.Fatalf("the manager's list: %+v", m.sessionList())
	}
	eventually(t, 2*time.Second, "state.put kept", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.puts == 1
	})
	m.mu.Lock()
	seq := m.lastSeq["s1"]
	m.mu.Unlock()
	if seq != 7 {
		t.Fatalf("last seq %d", seq)
	}
}

// nodeStates keeps state.put in memory.
type nodeStates struct {
	*memStore
	mu   sync.Mutex
	puts int
}

func (s *nodeStates) PutNodeSession(context.Context, string, string, managerstore.NodeSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts++
	return nil
}

func (s *nodeStates) NodeSessions(context.Context, string) (map[string]managerstore.NodeSession, error) {
	return map[string]managerstore.NodeSession{"s1": {}}, nil
}

// A node's requests: what is the manager's it answers (its sessions' state, the assistant's own), the rest goes to
// the hub with the machine's id.
func TestNodeRequests(t *testing.T) {
	d := newTestDevices(t)
	d.opts.Store = &nodeStates{memStore: newMemStore()}
	d.opts.Answer = func(_ context.Context, machine, method string, _ json.RawMessage) (any, bool, error) {
		if method == "assistant.context" {
			return map[string]any{"text": "now on " + machine}, true, nil
		}
		return nil, false, nil
	}
	f := d.host()
	f.request = func(_ context.Context, p devicewire.NodeCall) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"from": "hub", "machine": p.MachineID, "method": p.Method})
	}
	n := &testNode{}
	connectedMachine(t, d, "box", n)
	p := n.current()
	ask := func(method string) map[string]any {
		t.Helper()
		var out map[string]any
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := p.Call(ctx, method, map[string]any{}, &out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return out
	}
	if out := ask("interaction.create"); out["from"] != "hub" || out["machine"] != "box" || out["method"] != "interaction.create" {
		t.Fatalf("to the hub: %v", out)
	}
	if out := ask("assistant.context"); out["text"] != "now on box" {
		t.Fatalf("the assistant's own: %v", out)
	}
	if out := ask("state.load"); out["sessions"] == nil {
		t.Fatalf("state.load: %v", out)
	}
}

// A node's request the hub is still on when the node's connection ends: the hub is told (devices.request_end, the
// request's key), as it learnt from a node of its own that its connection ended.
func TestARequestEndsWithItsConnection(t *testing.T) {
	d := newTestDevices(t)
	f := d.host()
	got := make(chan string, 1)
	f.request = func(ctx context.Context, p devicewire.NodeCall) (json.RawMessage, error) {
		got <- p.Request
		<-ctx.Done() // the bus client gives up when ctx does
		return nil, ctx.Err()
	}
	n := &testNode{}
	m := connectedMachine(t, d, "box", n)
	go func() { _ = n.current().Call(context.Background(), "interaction.create", map[string]any{}, nil) }()
	var key string
	select {
	case key = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("the request never reached the hub")
	}
	if key == "" {
		t.Fatal("the request has no key")
	}
	m.reconnect()
	eventually(t, 3*time.Second, "devices.request_end", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.ended) == 1 && f.ended[0] == devicewire.RequestEnd{MachineID: "box", Request: key}
	})
}

// What the hub opened on a node through the last bus connection ends on the node when a new one says hello (the hub
// restarted, or the bus dropped): its port streams close, its terminals are unwatched; what already ended is left.
func TestANewBusConnectionEndsWhatTheLastOneOpened(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{}
	connectedMachine(t, d, "box", n)
	call := func(method, params string) {
		t.Helper()
		if _, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: "box", Method: method, Params: json.RawMessage(params)}); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	call("port.dial", `{"id":"p1","port":8080}`)
	call("port.dial", `{"id":"p2","port":8081}`)
	call("terminal.watch", `{"session_id":"s1"}`)
	call("terminal.watch", `{"session_id":"s2"}`)
	_ = n.current().Notify("stream.close", map[string]any{"id": "p2"})                          // the node closed it
	_ = n.current().Notify("terminal.end", map[string]any{"session_id": "s2"})                  // and ended this one
	_ = n.current().Notify("terminal.end", map[string]any{"session_id": "s1", "control": true}) // only its control
	eventually(t, 2*time.Second, "the node's events", func() bool { return len(d.host().eventsOf("box", "terminal.end")) == 2 })
	d.Hello(json.RawMessage(`{}`))
	eventually(t, 2*time.Second, "the stream closed and the terminal unwatched on the node", func() bool {
		return slices.Contains(n.eventsSeen(), `stream.close {"id":"p1"}`) &&
			slices.Contains(n.seen("terminal.unwatch"), `terminal.unwatch {"session_id":"s1"}`)
	})
	time.Sleep(50 * time.Millisecond)
	if got := n.seen("terminal.unwatch"); len(got) != 1 || slices.Contains(n.eventsSeen(), `stream.close {"id":"p2"}`) {
		t.Fatalf("what had ended was ended again: %v %v", got, n.eventsSeen())
	}
	d.Hello(json.RawMessage(`{}`)) // nothing left
	time.Sleep(50 * time.Millisecond)
	if len(n.seen("terminal.unwatch")) != 1 {
		t.Fatal("ended twice")
	}
}

// What the nodes keep listing is the assistant's to say: every node is told the first time, then those whose list
// changed; a node that connects later gets it with its configuration.
func TestSetKeepTellsTheNodes(t *testing.T) {
	d := newTestDevices(t)
	a, b := &testNode{}, &testNode{}
	connectedMachine(t, d, "a", a)
	connectedMachine(t, d, "b", b)
	d.SetKeep(map[string][]string{"a": {"main-1"}})
	eventually(t, 3*time.Second, "both told", func() bool {
		return slices.Contains(a.seen("node.configure"), `node.configure {"keep_sessions":["main-1"]}`) &&
			slices.Contains(b.seen("node.configure"), `node.configure {"keep_sessions":[]}`)
	})
	d.SetKeep(map[string][]string{"a": {"main-1"}, "b": {"task-2"}})
	eventually(t, 3*time.Second, "b told", func() bool {
		return slices.Contains(b.seen("node.configure"), `node.configure {"keep_sessions":["task-2"]}`)
	})
	time.Sleep(100 * time.Millisecond)
	if n := len(a.seen(`node.configure {"keep_sessions"`)); n != 1 {
		t.Fatalf("a told %d times", n)
	}
	c := &testNode{}
	d.SetKeep(map[string][]string{"c": {"main-9"}})
	connectedMachine(t, d, "c", c)
	if got := c.seen("node.configure"); len(got) == 0 || !strings.Contains(got[0], `"keep_sessions":["main-9"]`) {
		t.Fatalf("c configured with %v", got)
	}
}

// The hub's part of a connection is in the node's configuration and the calls right after it, before its sessions
// are listed; the manager's own settings stay its own.
func TestTheHubsPartOfAConnection(t *testing.T) {
	d := newTestDevices(t)
	f := d.host()
	f.reply = devicewire.ConnectedReply{Configure: map[string]json.RawMessage{"codex": json.RawMessage(`{"discovery":true}`),
		"machine_id": json.RawMessage(`"not-this"`)},
		Calls: []devicewire.NodeCall{{Method: "launchers.managed", Params: json.RawMessage(`{"launchers":[]}`)}}}
	n := &testNode{}
	connectedMachine(t, d, "box", n)
	var order []string
	for _, c := range n.seen("") {
		order = append(order, strings.Fields(c)[0])
	}
	i, j, k := slices.Index(order, "node.configure"), slices.Index(order, "launchers.managed"), slices.Index(order, "sessions.list")
	if i < 0 || j < i || k < j {
		t.Fatalf("calls %v", order)
	}
	cfg := n.seen("node.configure")[0]
	if !strings.Contains(cfg, `"codex":{"discovery":true}`) || !strings.Contains(cfg, `"machine_id":"box"`) {
		t.Fatalf("configured %s", cfg)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.connected) != 1 || f.connected[0].MachineID != "box" || f.connected[0].ConnectedAt.IsZero() {
		t.Fatalf("the hub heard %+v", f.connected)
	}
}

// A machine the hub says is another manager's now (devices.connected refused no_device: it moved away while this
// manager still had it) gets nothing of this manager's: not its launchers with their keys (NodeCalls), not its
// extensions' part (Own). One that is its own gets both.
func TestNothingOfTheManagersOnAnotherManagersMachine(t *testing.T) {
	d := newTestDevices(t)
	d.opts.NodeCalls = func(_ context.Context, machine string) []devicewire.NodeCall {
		return []devicewire.NodeCall{{MachineID: machine, Method: "launchers.managed", Params: json.RawMessage(`{"launchers":[{"name":"MY KEY"}]}`)}}
	}
	d.opts.Own = func(context.Context, string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"cua": json.RawMessage(`"MINE"`)}
	}
	f := d.host()
	f.theirs = map[string]bool{"moved": true}
	moved, mine := &testNode{}, &testNode{}
	connectedMachine(t, d, "moved", moved)
	connectedMachine(t, d, "mine", mine)
	if len(moved.seen("launchers.managed")) != 0 || strings.Contains(strings.Join(moved.seen("node.configure"), ""), "MINE") {
		t.Fatalf("another manager's machine got this one's: %v", moved.seen(""))
	}
	if len(moved.seen("node.configure")) == 0 {
		t.Fatal("not configured at all")
	}
	if got := mine.seen("launchers.managed"); len(got) != 1 || !strings.Contains(got[0], "MY KEY") ||
		!strings.Contains(strings.Join(mine.seen("node.configure"), ""), "MINE") {
		t.Fatalf("its own machine: %v", mine.seen(""))
	}
}

// A connection's call a node from before it does not have goes as its fallback instead (launchers.catalog, then
// launchers.managed); a node that has it gets only the call.
func TestAConnectionsCallFallsBackForAnOlderNode(t *testing.T) {
	d := newTestDevices(t)
	d.opts.NodeCalls = func(_ context.Context, machine string) []devicewire.NodeCall {
		return []devicewire.NodeCall{{MachineID: machine, Method: "launchers.catalog", Params: json.RawMessage(`{"launchers":[]}`),
			Fallback: &devicewire.NodeCall{MachineID: machine, Method: "launchers.managed", Params: json.RawMessage(`{"launchers":[]}`)}}}
	}
	older, newer := &testNode{unknown: map[string]bool{"launchers.catalog": true}}, &testNode{}
	connectedMachine(t, d, "older", older)
	connectedMachine(t, d, "newer", newer)
	if len(older.seen("launchers.catalog")) != 1 || len(older.seen("launchers.managed")) != 1 {
		t.Fatalf("older node: %v", older.seen(""))
	}
	if len(newer.seen("launchers.catalog")) != 1 || len(newer.seen("launchers.managed")) != 0 {
		t.Fatalf("newer node: %v", newer.seen(""))
	}
}

// A BusUp while the connection's first sessions.list is still in flight must not turn an unknown list into an empty
// replay. The connection's normal snapshot arrives once the node answers.
func TestBusUpDoesNotInventSessionsBeforeTheFirstList(t *testing.T) {
	d := newTestDevices(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	releaseList := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseList)
	n := &testNode{
		sessions: []proto.Session{{SessionID: "s1"}},
		sessionsListHook: func() error {
			startOnce.Do(func() { close(started) })
			<-release
			return nil
		},
	}
	m := newMachine(d, MachineConfig{ID: "box", Name: "box", Kind: "ssh"})
	m.dialNode = n.dial
	d.addEntry(m)
	runMachine(t, m)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the initial sessions.list did not start")
	}

	f := d.host()
	f.mu.Lock()
	f.states, f.events, f.connected = nil, nil, nil
	f.mu.Unlock()
	configured := len(n.seen("node.configure"))
	d.BusUp()
	releaseList()
	eventually(t, 3*time.Second, "the hub's part again", func() bool { return len(n.seen("node.configure")) > configured })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 || f.events[0].Event != "sessions.changed" || !strings.Contains(string(f.events[0].Params), `"s1"`) {
		t.Fatalf("events %+v", f.events)
	}
}

// A failed first list is still unknown, not an empty snapshot. Repeated BusUps keep it unknown; the existing Relist
// path can later supply the real list, which subsequent BusUps replay.
func TestBusUpKeepsFailedListsUnknown(t *testing.T) {
	d := newTestDevices(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseList := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseList)
	var calls atomic.Int32
	n := &testNode{
		sessions: []proto.Session{{SessionID: "s1"}},
		sessionsListHook: func() error {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return errors.New("the first list failed")
			}
			return nil
		},
	}
	m := newMachine(d, MachineConfig{ID: "box", Name: "box", Kind: "ssh"})
	m.dialNode = n.dial
	d.addEntry(m)
	runMachine(t, m)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the initial sessions.list did not start")
	}

	f := d.host()
	f.mu.Lock()
	f.states, f.events, f.connected = nil, nil, nil
	f.mu.Unlock()
	configured := len(n.seen("node.configure"))
	d.BusUp()
	releaseList()
	eventually(t, 3*time.Second, "the rehook after the failed list", func() bool {
		return len(n.seen("node.configure")) > configured
	})
	assertNoNodeEvents := func() {
		t.Helper()
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.events) != 0 {
			t.Fatalf("failed lists became events %+v", f.events)
		}
	}
	assertNoNodeEvents()

	configured = len(n.seen("node.configure"))
	d.BusUp()
	eventually(t, 3*time.Second, "another rehook with the list still unknown", func() bool {
		return len(n.seen("node.configure")) > configured
	})
	assertNoNodeEvents()

	if err := d.Relist(context.Background(), "box"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.events = nil // Relist forwarded too: the next event must come from BusUp's replay.
	f.mu.Unlock()
	configured = len(n.seen("node.configure"))
	d.BusUp()
	eventually(t, 3*time.Second, "the rehook after the existing Relist", func() bool {
		return len(n.seen("node.configure")) > configured
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 || f.events[0].Event != "sessions.changed" || !strings.Contains(string(f.events[0].Params), `"s1"`) {
		t.Fatalf("events %+v", f.events)
	}
}

// When the connection to the hub is up again, the hub gets every machine and its sessions, and does its part of
// every live connection again (it may have restarted).
func TestBusUpTellsTheHubEverything(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{sessions: []proto.Session{{SessionID: "s1"}}}
	connectedMachine(t, d, "box", n)
	f := d.host()
	f.mu.Lock()
	f.states, f.events, f.connected = nil, nil, nil
	f.mu.Unlock()
	configured := len(n.seen("node.configure"))
	d.BusUp()
	eventually(t, 3*time.Second, "the hub's part again", func() bool { return len(n.seen("node.configure")) > configured })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.states) == 0 || len(f.states[0].Machines) != 1 || !f.states[0].Machines[0].Connected {
		t.Fatalf("states %+v", f.states)
	}
	if len(f.events) == 0 || f.events[0].Event != "sessions.changed" || !strings.Contains(string(f.events[0].Params), `"s1"`) {
		t.Fatalf("events %+v", f.events)
	}
}

// The hub's own machine goes first in the automatic update; an old resident there, which cannot stage a build while
// it works, is passed: it updates with the hub.
func TestAnOldResidentOnTheHubsOwnMachineIsPassed(t *testing.T) {
	d := newTestDevices(t)
	d.cfg.HubVersion = "v2"
	d.cfg.AutoUpdateNodes = true
	box := newMachine(d, MachineConfig{ID: "box", Name: "Box", Kind: kindLink})
	box.online, box.info.Version = true, "v1"
	d.addEntry(box)
	local := newMachine(d, MachineConfig{ID: "hub", Name: "Hub", Kind: "local"})
	local.online, local.info.Version = true, "v1"
	d.addEntry(local)
	if c := (nodeFleet{d}).Computers(); len(c) != 2 || c[0].ID != "hub" || c[1].ID != "box" || c[0].Current {
		t.Fatalf("the hub's own first: %+v", c)
	}
	if err := (nodeFleet{d}).Update(context.Background(), "hub", "v2", func() {}); !errors.Is(err, rollout.ErrNotSent) {
		t.Fatal(err)
	}
	if s := local.snapshot(); s.Deploying || s.DeployError != "" {
		t.Fatalf("tried to deploy to the hub's own machine: %+v", s)
	}
}

// A Follow whose session.watch the node refused is not remembered: the next one asks the node again. The same for an
// unwatch.
func TestAFailedFollowIsAskedAgain(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{}
	connectedMachine(t, d, "box", n)
	ctx := context.Background()
	refuse := func(err error) { n.mu.Lock(); n.refuse = err; n.mu.Unlock() }
	refused := errors.New("no")

	refuse(refused)
	if err := d.Follow(ctx, "box", "s1", true); err == nil {
		t.Fatal("follow: no error from a refusing node")
	}
	refuse(nil)
	if err := d.Follow(ctx, "box", "s1", true); err != nil {
		t.Fatal(err)
	}
	if got := len(n.seen("session.watch")); got != 2 {
		t.Fatalf("session.watch sent %d times, want 2", got)
	}
	if err := d.Follow(ctx, "box", "s1", true); err != nil || len(n.seen("session.watch")) != 2 {
		t.Fatalf("followed again: %v, %v", err, n.seen("session.watch"))
	}

	refuse(refused)
	if err := d.Follow(ctx, "box", "s1", false); err == nil {
		t.Fatal("unfollow: no error from a refusing node")
	}
	refuse(nil)
	if err := d.Follow(ctx, "box", "s1", false); err != nil {
		t.Fatal(err)
	}
	if got := len(n.seen("session.unwatch")); got != 2 {
		t.Fatalf("session.unwatch sent %d times, want 2", got)
	}
}

// Relist asks a machine's node for its sessions again and passes the list on (what it leaves out changed: the
// extensions' agent filters).
func (d *Devices) Relist(ctx context.Context, id string) error {
	m := d.machineByID(id)
	if m == nil {
		return ErrNoMachine
	}
	var list struct {
		Sessions []proto.Session `json:"sessions"`
	}
	snapshot := new(sessionSnapshot)
	if err := m.callWithSnapshot(ctx, "sessions.list", json.RawMessage(`{}`), &list, snapshot); err != nil {
		return err
	}
	m.acceptSessionsList(snapshot, list.Sessions, true)
	return nil
}

func TestWireRoutesAreServed(t *testing.T) {
	h := newTestDevices(t)
	herdrMac(t, h, "mac", false)
	fellThrough := false
	mux := h.Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { fellThrough = true }))
	for _, pattern := range devicewire.Routes {
		method, path, _ := strings.Cut(pattern, " ")
		if method == "POST" || strings.HasSuffix(path, "/deploy") {
			continue // they act on the machine; that they are routed is enough to know from the PUTs and GETs
		}
		fellThrough = false
		req := httptest.NewRequest(method, strings.ReplaceAll(path, "{mid}", "mac"), strings.NewReader("{}"))
		mux.ServeHTTP(httptest.NewRecorder(), req)
		if fellThrough {
			t.Errorf("%s is relayed but not served", pattern)
		}
	}
}
