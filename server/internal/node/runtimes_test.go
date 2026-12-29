package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/herdr"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// runtimeHub is the hub end of a node under test: the events it got and how it answers interactions.
type runtimeHub struct {
	modeSets []proto.ModeSetEvent
	mu       sync.Mutex
	events   []string
	lists    [][]proto.Session
	items    []json.RawMessage
	deltas   []json.RawMessage
	cancels  []string
	asked    []proto.Interaction
	resolve  func(proto.Interaction) proto.Resolution
	nodePeer *rpc.Peer
	cancel   context.CancelFunc
	// drop ends the link from the hub's side: the node's connection closes, as when the hub goes away.
	drop func()
	// answer takes the other hub calls (mcp.tools, assistant.context…); handled false: an unexpected call.
	answer func(method string, params json.RawMessage) (res any, err error, handled bool)
}

func (b *runtimeHub) lastList() []proto.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.lists) == 0 {
		return nil
	}
	return b.lists[len(b.lists)-1]
}

// runtimeNode is a node with a runtime socket in a short temp dir (unix socket paths are short on macOS) and a fake hub.
func runtimeNode(t *testing.T) (*Node, *runtimeHub) {
	t.Helper()
	return runtimeNodeOn(t, nil)
}

// runtimeNodeOn is runtimeNode serving a hub connection on a resident node's shared runtime host (nil: its own socket).
func runtimeNodeOn(t *testing.T, shared *RuntimeHost) (*Node, *runtimeHub) {
	t.Helper()
	return runtimeNodeTapped(t, shared, nil)
}

// runtimeNodeTapped is runtimeNodeOn writing whatever the node writes to the hub to tap first (nil: no tap). A write
// that fails on tap fails, and the hub does not get it.
func runtimeNodeTapped(t *testing.T, shared *RuntimeHost, tap io.Writer) (*Node, *runtimeHub) {
	t.Helper()
	dir := testhome.ShortDir(t)
	n, _ := testNode(t)
	n.logger = log.New(io.Discard, "", 0)
	n.runtimes = newRuntimeRegistry()
	n.runtimeSock = filepath.Join(dir, "h.sock")
	n.hosts = herdrHosts(&herdr.Client{Bin: filepath.Join(dir, "no-herdr")}) // herdr unreachable: no socket, no binary
	// No running claude to find: the real scan found the hub's assistant, and the list read its transcripts.
	n.cdirs = newClaudeDirs()
	n.cdirs.scan = func() map[int]procEnv { return nil }
	n.metas, n.bgScans = map[string]quickMeta{}, map[string]*bgScan{}
	n.modes = map[string]sessionModes{}

	ctx, cancel := context.WithCancel(context.Background())
	n2hR, n2hW := io.Pipe()
	h2nR, h2nW := io.Pipe()
	var toHub io.Writer = n2hW
	if tap != nil {
		toHub = io.MultiWriter(tap, n2hW)
	}
	n.peer = rpc.New("n", toHub)
	n.peer.OnRequest = n.handle
	peer := n.peer // served below: a test may give the node another connection later
	hub := rpc.New("h", h2nW)
	end := &runtimeHub{nodePeer: hub, cancel: cancel, resolve: func(proto.Interaction) proto.Resolution { return proto.Resolution{Dismiss: true} },
		drop: func() { _ = h2nW.Close() }}
	hub.OnEvent = func(event string, params json.RawMessage) {
		end.mu.Lock()
		defer end.mu.Unlock()
		end.events = append(end.events, event)
		switch event {
		case proto.EventModeSet:
			var e proto.ModeSetEvent
			_ = json.Unmarshal(params, &e)
			end.modeSets = append(end.modeSets, e)
		case "sessions.changed":
			var p struct {
				Sessions []proto.Session `json:"sessions"`
			}
			_ = json.Unmarshal(params, &p)
			end.lists = append(end.lists, p.Sessions)
		case "session.items":
			end.items = append(end.items, params)
		case "session.delta":
			end.deltas = append(end.deltas, params)
		case "interaction.cancel":
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			end.cancels = append(end.cancels, p.ID)
		}
	}
	hub.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "interaction.create":
			var p struct {
				Interaction proto.Interaction `json:"interaction"`
			}
			_ = json.Unmarshal(params, &p)
			end.mu.Lock()
			end.asked = append(end.asked, p.Interaction)
			resolve := end.resolve
			end.mu.Unlock()
			return resolve(p.Interaction), nil
		}
		end.mu.Lock()
		answer := end.answer
		end.mu.Unlock()
		if answer != nil {
			if res, err, handled := answer(method, params); handled {
				return res, err
			}
		}
		return nil, errors.New("unexpected hub call " + method)
	}
	go func() { _ = hub.Serve(ctx, n2hR) }()
	go func() { _ = peer.Serve(ctx, h2nR) }()
	if shared != nil {
		n.runtimeSock = shared.path
		shared.attach(n)
	} else if rh, err := n.listenRuntimeSocket(ctx); err != nil {
		t.Fatal(err)
	} else {
		// A runtime that leaves has the node push one last list, which reads what the next test may replace.
		t.Cleanup(func() {
			left := make(chan struct{})
			go func() { rh.serving.Wait(); close(left) }()
			select {
			case <-left:
			case <-time.After(10 * time.Second):
				t.Error("a runtime's connection did not end with its node")
			}
		})
	}
	t.Cleanup(func() { cancel(); _ = n2hW.Close(); _ = h2nW.Close() })
	return n, end
}

// fakeRuntime is a runtime: what it was asked, and how it answers.
type fakeRuntime struct {
	peer   *rpc.Peer
	conn   net.Conn
	mu     sync.Mutex
	calls  []string
	params map[string][]json.RawMessage
	answer func(method string, params json.RawMessage) (any, error)
	events []string       // event names the node pushed, in order
	hubs   []bool         // runtime.hub pushes: whether a hub is connected
	driven []string       // runtime.driven pushes: the sessions the hub started through another runtime
	helloR map[string]any // what runtime.hello answered
	closed chan struct{}  // closed when the connection ends (helloAt)
}

func (f *fakeRuntime) got(method string) []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]json.RawMessage(nil), f.params[method]...)
}

func dialRuntime(t *testing.T, n *Node, hello map[string]any) *fakeRuntime {
	t.Helper()
	return dialRuntimeAt(t, n.runtimeSock, hello)
}

// dialRuntimeAt connects a fake runtime to the runtime socket at path and says hello.
func dialRuntimeAt(t *testing.T, path string, hello map[string]any) *fakeRuntime {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRuntime{conn: c, params: map[string][]json.RawMessage{}}
	f.peer = rpc.New("d", c)
	f.peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		f.mu.Lock()
		f.calls = append(f.calls, method)
		f.params[method] = append(f.params[method], params)
		answer := f.answer
		f.mu.Unlock()
		if answer != nil {
			return answer(method, params)
		}
		return map[string]any{"ok": true}, nil
	}
	f.peer.OnEvent = func(event string, params json.RawMessage) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, event)
		if event == "runtime.hub" {
			var p struct {
				Connected bool `json:"connected"`
			}
			_ = json.Unmarshal(params, &p)
			f.hubs = append(f.hubs, p.Connected)
		}
		if event == "runtime.driven" {
			var p struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal(params, &p)
			f.driven = append(f.driven, p.SessionID)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = f.peer.Serve(ctx, c) }()
	t.Cleanup(func() { cancel(); _ = c.Close() })
	var res map[string]any
	cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer ccancel()
	if err := f.peer.Call(cctx, "runtime.hello", hello, &res); err != nil {
		t.Fatal(err)
	}
	if p, _ := res["protocol"].(float64); int(p) != RuntimeProtocol {
		t.Fatalf("protocol %v", res["protocol"])
	}
	f.helloR = res
	return f
}

func dshHello() map[string]any {
	return map[string]any{"runtime": "dsh", "name": "DSH", "version": "test", "launcher": "dsh", "launcher_model": "DeepSeek",
		"caps": map[string]any{"start": true, "send": true, "interrupt": true, "rename": true}}
}

// nodeCall is a current-manager call: an existing assistant conversation gets an explicit ordinary origin decision
// unless the fixture sets origin_known itself. nodeCallWithoutAttestation exercises older-manager/store-error upgrades.
func nodeCall(t *testing.T, n *Node, method string, params any) (json.RawMessage, error) {
	t.Helper()
	raw, _ := json.Marshal(params)
	if method == "assistant.send" || method == "session.send" {
		var p map[string]any
		if json.Unmarshal(raw, &p) == nil && p["session_id"] != "" && p["session_id"] != nil {
			if _, set := p["origin_known"]; !set {
				p["origin_known"] = true
				raw, _ = json.Marshal(p)
			}
		}
	}
	return nodeCallRaw(t, n, method, raw)
}

func nodeCallWithoutAttestation(t *testing.T, n *Node, method string, params any) (json.RawMessage, error) {
	t.Helper()
	raw, _ := json.Marshal(params)
	return nodeCallRaw(t, n, method, raw)
}

func nodeCallRaw(t *testing.T, n *Node, method string, raw json.RawMessage) (json.RawMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := n.handle(ctx, method, raw)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res)
	return b, nil
}

func listed(t *testing.T, n *Node) map[string]proto.Session {
	t.Helper()
	raw, err := nodeCall(t, n, "sessions.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Sessions []proto.Session `json:"sessions"`
	}
	_ = json.Unmarshal(raw, &res)
	out := map[string]proto.Session{}
	for _, s := range res.Sessions {
		out[s.SessionID] = s
	}
	return out
}

func TestRuntimeCloseCapabilityIsIndependentOfTerminal(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprint(allowed), func(t *testing.T) {
			n, _ := runtimeNode(t)
			hello := dshHello()
			hello["caps"].(map[string]any)["close"] = allowed
			host := dialRuntime(t, n, hello)
			_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "close-capability", "status": "working"}}})
			waitFor(t, "runtime session listed", func() bool { _, ok := listed(t, n)["close-capability"]; return ok })
			caps := listed(t, n)["close-capability"].Capabilities
			if caps == nil || caps.Close == nil || *caps.Close != allowed || caps.Terminal {
				t.Fatalf("close %v listed as %+v", allowed, caps)
			}
		})
	}
}

// A runtime row says whether it can be renamed (#6294): what the runtime declared, for its own sessions; a session
// another one started never says so, whatever the runtime declared.
func TestRuntimeRenameCapability(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprint(allowed), func(t *testing.T) {
			n, _ := runtimeNode(t)
			hello := dshHello()
			hello["caps"].(map[string]any)["rename"] = allowed
			host := dialRuntime(t, n, hello)
			_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
				{"session_id": "rename-capability", "status": "idle"},
				{"session_id": "rename-child", "status": "idle", "is_subagent": true, "parent_session_id": "rename-capability"},
			}})
			waitFor(t, "runtime sessions listed", func() bool { _, ok := listed(t, n)["rename-child"]; return ok })
			got := listed(t, n)
			if caps := got["rename-capability"].Capabilities; caps == nil || caps.Rename == nil || *caps.Rename != allowed || caps.Terminal {
				t.Fatalf("rename %v listed as %+v", allowed, caps)
			}
			if caps := got["rename-child"].Capabilities; caps == nil || caps.Rename == nil || *caps.Rename {
				t.Fatalf("a sub-Agent's row lists rename: %+v", caps)
			}
		})
	}
}

func TestRuntimeSessionsAreListedAndPushed(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "session-0a1b", "title": "fix the build", "cwd": "/w/app", "status": "working", "space_name": "app"},
		{"session_id": "../etc", "title": "not a valid id"},
	}})
	waitFor(t, "sessions.changed with the host's session", func() bool {
		for _, s := range hub.lastList() {
			if s.SessionID == "session-0a1b" {
				return true
			}
		}
		return false
	})
	s := listed(t, n)["session-0a1b"]
	if s.Agent != "dsh" || s.AgentLabel != "DSH" || s.SpaceKind != "dsh" || s.Status != proto.StatusWorking || s.Title != "fix the build" || s.SpaceName != "app" {
		t.Fatalf("listed as %+v", s)
	}
	// The source fields the apps gate controls on (as for Codex app-server sessions): what the runtime declared.
	c := s.Capabilities
	if s.SourceKind != proto.SourceRuntime || s.SourceInstanceID != "dsh" || c == nil || !c.Read || !c.Send || !c.Interrupt || !c.Approve ||
		c.Terminal || c.Attach || s.ReadOnlyReason != "" {
		t.Fatalf("source %q/%q caps %+v reason %q", s.SourceKind, s.SourceInstanceID, c, s.ReadOnlyReason)
	}
	if _, bad := listed(t, n)["../etc"]; bad {
		t.Fatal("an invalid id was listed")
	}
	if s.PaneID != "" {
		t.Fatal("a runtime session has no pane")
	}
}

// A runtime that hosts an agent the apps know (here Claude Code) says so: its sessions carry that agent and no label of
// the runtime's; a runtime without a name is labelled by its id; a hello without a runtime id is refused.
func TestRuntimeAgentAndLabel(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, map[string]any{"runtime": "acme-cloud", "agent": "claude"})
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "c1", "status": "idle"},
		{"session_id": "c2", "agent": "acme-cloud", "status": "idle"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["c2"]; return ok })
	got := listed(t, n)
	if s := got["c1"]; s.Agent != "claude" || s.AgentLabel != "" || s.SpaceKind != "acme-cloud" {
		t.Fatalf("c1 %+v", s)
	}
	if s := got["c2"]; s.AgentLabel != "acme-cloud" {
		t.Fatalf("c2 %+v", s)
	}

	c, err := net.Dial("unix", n.runtimeSock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := rpc.New("x", c)
	go func() { _ = p.Serve(context.Background(), c) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Call(ctx, "runtime.hello", map[string]any{"name": "No id"}, nil); err == nil {
		t.Fatal("a hello without a runtime id was taken")
	}
}

func TestRuntimeLeavingTakesItsSessions(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-1", "status": "idle"}}})
	pushed := func() bool {
		return slices.ContainsFunc(hub.lastList(), func(s proto.Session) bool { return s.SessionID == "session-1" })
	}
	waitFor(t, "present in the pushed list", pushed)
	_ = host.conn.Close()
	waitFor(t, "gone from the pushed list", func() bool { return !pushed() })
	if _, ok := listed(t, n)["session-1"]; ok {
		t.Fatal("still listed after its host left")
	}
}

func TestRuntimeForwardsSessionCalls(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	host.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.items" {
			var items []proto.Item
			for i := 1; i <= 4; i++ { // four tool calls with results: folded on a page counted back from the end
				items = append(items,
					proto.Item{ID: "u", Seq: i * 2, Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "c" + string(rune('0'+i)), ToolName: "bash"},
					proto.Item{ID: "r", Seq: i*2 + 1, Role: "user", Kind: proto.KindToolResult, ToolUseID: "c" + string(rune('0'+i)), Text: "ok"})
			}
			items = append([]proto.Item{{ID: "p", Seq: 1, Role: "user", Kind: proto.KindText, Text: "run it"}}, items...)
			return map[string]any{"items": items, "has_more": false, "history": "h1", "to_seq": 9}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-2", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-2"]; return ok })

	for i := 0; i < 2; i++ { // the same client_msg_id twice (an app retry): sent once
		if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-2", "text": "hi", "client_msg_id": "m-1"}); err != nil {
			t.Fatal(err)
		}
	}
	if sent := host.got("session.send"); len(sent) != 1 {
		t.Fatalf("host got %d sends", len(sent))
	} else {
		var p struct {
			Text        string `json:"text"`
			ClientMsgID string `json:"client_msg_id"`
		}
		_ = json.Unmarshal(sent[0], &p)
		if p.Text != "hi" || p.ClientMsgID != "m-1" {
			t.Fatalf("sent %s", sent[0])
		}
	}
	if _, err := nodeCall(t, n, "session.interrupt", map[string]any{"session_id": "session-2"}); err != nil || len(host.got("session.interrupt")) != 1 {
		t.Fatalf("interrupt: %v", err)
	}

	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "session-2", "turns": 2, "fold_work": true, "lazy_images": true})
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items   []proto.Item `json:"items"`
		History string       `json:"history"`
		ToSeq   int          `json:"to_seq"`
	}
	_ = json.Unmarshal(raw, &page)
	if page.History != "h1" || page.ToSeq != 9 || len(page.Items) != 2 || page.Items[1].Kind != proto.KindFold {
		t.Fatalf("page %s", raw)
	}
	raw, _ = nodeCall(t, n, "session.items", map[string]any{"session_id": "session-2", "after_seq": 3})
	_ = json.Unmarshal(raw, &page)
	if len(page.Items) != 9 {
		t.Fatalf("an after_seq page is not folded: %d items", len(page.Items))
	}

	_, err = nodeCall(t, n, "session.keys", map[string]any{"session_id": "session-2", "keys": []string{"esc"}})
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != "unsupported" {
		t.Fatalf("keys: %v", err)
	}
	if raw, err := nodeCall(t, n, "session.rename", map[string]any{"session_id": "session-2", "tab_name": "x"}); err != nil || len(host.got("session.rename")) != 0 {
		t.Fatalf("a tab name goes nowhere: %s %v", raw, err)
	}
	if _, err := nodeCall(t, n, "session.rename", map[string]any{"session_id": "session-2", "title": "New name"}); err != nil || len(host.got("session.rename")) != 1 {
		t.Fatalf("rename: %v", err)
	}
}

// A runtime that ends with a message in its hands may have taken it. Its node says so over the wire, and the runtime that
// comes back is not given the same message again.
func TestASendItsRuntimeLeftUnansweredMayHaveArrived(t *testing.T) {
	n, hub := runtimeNode(t)
	const id = "01a1b2c3-0000-7000-8000-000000000009"
	connect := func(answer func(r *fakeRuntime)) *fakeRuntime {
		r := dialRuntime(t, n, map[string]any{"runtime": "codex-fixture", "name": "Codex", "agent": "codex",
			"caps": map[string]any{"send": true, "send_model_settings": true}})
		r.mu.Lock()
		r.answer = func(method string, raw json.RawMessage) (any, error) {
			if method == "session.send" {
				var input map[string]any
				if json.Unmarshal(raw, &input) != nil || input["client_msg_id"] != "m-1" || input["model"] != "selected" || input["effort"] != "high" {
					t.Errorf("input before reply loss = %s", raw)
				}
				answer(r)
			}
			return map[string]bool{"ok": true}, nil
		}
		r.mu.Unlock()
		_ = r.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "agent": "codex", "status": proto.StatusIdle}}})
		waitFor(t, "the Agent listed", func() bool { return n.runtimes.ownerOf(id) != nil })
		return r
	}
	send := func() {
		t.Helper()
		err := hub.nodePeer.Call(t.Context(), "session.send", map[string]any{"session_id": id, "text": "Deploy", "client_msg_id": "m-1",
			"agent_send_settings": true, "model": "selected", "effort": "high"}, nil)
		var re *rpc.Error
		if !errors.As(err, &re) || string(re.Data) != `{"delivered":"unknown"}` {
			t.Fatalf("the node answered %v, want a delivery that is not known", err)
		}
	}
	first := connect(func(r *fakeRuntime) {
		r.peer.Close(errors.New("the runtime ended"))
		_ = r.conn.Close()
	})
	send()
	waitFor(t, "the runtime gone", func() bool { return n.runtimes.ownerOf(id) == nil })
	send()
	again := connect(func(*fakeRuntime) {})
	send()
	if len(first.got("session.send")) != 1 || len(again.got("session.send")) != 0 {
		t.Fatalf("the message was given %d and %d times, want once", len(first.got("session.send")), len(again.got("session.send")))
	}
}

func TestRuntimeSendRefusedWithoutTheCap(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, map[string]any{"runtime": "dsh"})
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-3"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-3"]; return ok })
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-3", "text": "hi"}); err == nil {
		t.Fatal("sent without the send cap")
	}
	if len(host.got("session.send")) != 0 {
		t.Fatal("the host was asked to send")
	}
	if s := listed(t, n)["session-3"]; s.Capabilities == nil || s.Capabilities.Send || s.ReadOnlyReason == "" {
		t.Fatalf("a runtime without send is listed read-only with a reason: %+v %q", s.Capabilities, s.ReadOnlyReason)
	}
}

// A row narrows modes and model for its own session as it narrows rewind (#8133): an agent the runtime keeps archived
// takes none of them (the runtime refuses them), and the efforts a row lists go with its modes. A row that says nothing
// keeps what the runtime declared, as an older bridge's rows do; a runtime that declared no modes lists no efforts.
func TestRuntimeRowNarrowsModesAndModel(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := paseoHello()
	hello["caps"].(map[string]any)["modes"] = true
	hello["caps"].(map[string]any)["model"] = true
	h := dialRuntime(t, n, hello)
	archived := map[string]any{"rewind": false, "rewind_code": false, "modes": false, "model": false}
	_ = h.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "live-claude", "status": "idle", "agent": "claude", "capabilities": map[string]any{"rewind": true}},
		{"session_id": "archived-claude", "status": "offline", "agent": "claude", "capabilities": archived},
		{"session_id": "live-grok", "status": "idle", "agent": "grok", "efforts": []string{"low", "high"}},
		{"session_id": "archived-grok", "status": "offline", "agent": "grok", "efforts": []string{"low"}, "capabilities": archived},
		{"session_id": "older-bridge", "status": "idle", "agent": "claude"},
	}})
	waitFor(t, "rows listed", func() bool { _, ok := listed(t, n)["older-bridge"]; return ok })
	rows := listed(t, n)
	caps := func(id string) (modes, model bool) {
		c := rows[id].Capabilities
		if c == nil || c.Modes == nil || c.Model == nil {
			t.Fatalf("%s: modes and model said: %+v", id, c)
		}
		return *c.Modes, *c.Model
	}
	for _, c := range []struct {
		id           string
		modes, model bool
		efforts      []string
	}{
		{"live-claude", true, true, nil},
		{"archived-claude", false, false, nil},
		{"live-grok", false, true, []string{"low", "high"}}, // an agent other than Claude Code takes no Claude modes, its efforts all the same
		{"archived-grok", false, false, nil},
		{"older-bridge", true, true, nil},
	} {
		if modes, model := caps(c.id); modes != c.modes || model != c.model || !slices.Equal(rows[c.id].Efforts, c.efforts) {
			t.Errorf("%s: modes %v model %v efforts %v, want %v %v %v", c.id, modes, model, rows[c.id].Efforts, c.modes, c.model, c.efforts)
		}
	}
	// A runtime that declared no modes: the node refuses session.modes for its sessions, so none lists efforts.
	other := dialRuntime(t, n, map[string]any{"runtime": "acme-cloud", "caps": map[string]any{"send": true}})
	_ = other.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "no-modes", "status": "idle", "efforts": []string{"low"},
		"capabilities": map[string]any{"permission_modes": []string{"default", "bypassPermissions"}}}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["no-modes"]; return ok })
	if s := listed(t, n)["no-modes"]; s.Efforts != nil || s.Capabilities.PermissionModes != 0 {
		t.Fatalf("efforts %v, permission modes %v on a runtime without modes", s.Efforts, s.Capabilities.PermissionModes)
	}
}

// A row of an agent that is not Claude Code lists the permission modes session.modes takes for it (#8261): Persona's
// own, each once, beside capabilities.modes false (older apps show no Claude Code chips there). None where the Claude
// Code chips stand or where the row takes its modes away (archived); and a switch between them reaches the runtime.
func TestRuntimeRowListsItsPermissionModes(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := paseoHello()
	hello["caps"].(map[string]any)["modes"] = true
	h := dialRuntime(t, n, hello)
	both := []string{"default", "bypassPermissions"}
	listedModes := map[string]any{"permission_modes": []string{"default", "yolo", "bypassPermissions", "default"}}
	_ = h.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "grok", "status": "idle", "agent": "grok", "capabilities": listedModes},
		{"session_id": "pi", "status": "idle", "agent": "kimi", "capabilities": map[string]any{"permission_modes": []string{"default"}}},
		{"session_id": "claude", "status": "idle", "agent": "claude", "capabilities": listedModes},
		{"session_id": "archived", "status": "offline", "agent": "grok",
			"capabilities": map[string]any{"modes": false, "permission_modes": both}},
		{"session_id": "older-bridge", "status": "idle", "agent": "grok"},
	}})
	waitFor(t, "rows listed", func() bool { _, ok := listed(t, n)["older-bridge"]; return ok })
	rows := listed(t, n)
	for _, c := range []struct {
		id    string
		modes bool
		want  []string
	}{
		{"grok", false, both},
		{"pi", false, []string{"default"}},
		{"claude", true, nil},
		{"archived", false, nil},
		{"older-bridge", false, nil},
	} {
		got := rows[c.id].Capabilities
		if got == nil || got.Modes == nil || *got.Modes != c.modes || got.PermissionModes != proto.PermissionModeSetOf(c.want...) {
			t.Errorf("%s: %+v, want modes %v and permission modes %v", c.id, got, c.modes, c.want)
		}
	}
	if _, err := nodeCall(t, n, "session.modes", map[string]any{"session_id": "grok", "permission_mode": "bypassPermissions"}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(h.got("session.modes")[0], &m)
	if m["session_id"] != "grok" || m["permission_mode"] != "bypassPermissions" {
		t.Fatalf("modes %v", m)
	}
}

// session.info of a runtime's session whose counts nobody gives (no transcript here) says they are unknown, so the
// apps leave them out (#8261); the zeros stay for older apps, which decode them as required numbers.
func TestRuntimeSessionInfoSaysItsCountsAreUnknown(t *testing.T) {
	n, _ := runtimeNode(t)
	h := dialRuntime(t, n, paseoHello())
	_ = h.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "grok", "status": "idle", "agent": "paseo", "model": "grok-5", "permission_mode": "bypassPermissions"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["grok"]; return ok })
	raw, err := nodeCall(t, n, "session.info", map[string]any{"session_id": "grok"})
	if err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	_ = json.Unmarshal(raw, &info)
	if info["usage_unknown"] != true || info["turns"] != float64(0) || info["context_tokens"] != float64(0) || info["model"] != "grok-5" ||
		info["permission_mode"] != "bypassPermissions" {
		t.Fatalf("info %s", raw)
	}
}

func TestRuntimeItemsAndDeltasReachTheHub(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-4"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-4"]; return ok })
	if _, err := nodeCall(t, n, "session.watch", map[string]any{"session_id": "session-4", "since_seq": 5}); err != nil {
		t.Fatal(err)
	}
	if w := host.got("session.watch"); len(w) != 1 {
		t.Fatal("watch not forwarded")
	}
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "session-4", "from_seq": 5, "to_seq": 7, "history": "h", "update": true,
		"items": []proto.Item{{ID: "a", Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "done"}}})
	_ = host.peer.Notify("session.delta", map[string]any{"session_id": "session-4", "text": "do"})
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "someone-else", "to_seq": 1})
	waitFor(t, "items and delta", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.items) == 1 && len(hub.deltas) == 1
	})
	time.Sleep(50 * time.Millisecond)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.items) != 1 {
		t.Fatalf("items for a session the host does not list were forwarded: %d", len(hub.items))
	}
	var pushed struct {
		Update bool `json:"update"`
	}
	if err := json.Unmarshal(hub.items[0], &pushed); err != nil || !pushed.Update {
		t.Fatalf("in-place update flag lost: %s (%v)", hub.items[0], err)
	}
	if n.runtimes.watching["session-4"] != 7 {
		t.Fatalf("watched seq %d", n.runtimes.watching["session-4"])
	}
}

func TestRuntimeRewatchesWhenItComesBack(t *testing.T) {
	n, _ := runtimeNode(t)
	first := dialRuntime(t, n, dshHello())
	_ = first.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-5"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-5"]; return ok })
	if _, err := nodeCall(t, n, "session.watch", map[string]any{"session_id": "session-5", "since_seq": 12}); err != nil {
		t.Fatal(err)
	}
	_ = first.conn.Close()
	waitFor(t, "unlisted", func() bool { _, ok := listed(t, n)["session-5"]; return !ok })

	second := dialRuntime(t, n, dshHello())
	_ = second.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-5"}}})
	waitFor(t, "watched again", func() bool { return len(second.got("session.watch")) == 1 })
	var p struct {
		SinceSeq int `json:"since_seq"`
	}
	_ = json.Unmarshal(second.got("session.watch")[0], &p)
	if p.SinceSeq != 12 {
		t.Fatalf("rewatched since %d", p.SinceSeq)
	}
}

func TestRuntimeInterruptWithdrawsOwnedRequests(t *testing.T) {
	for _, kind := range []string{proto.IxPermission, proto.IxQuestion, proto.IxPlan} {
		t.Run(kind, func(t *testing.T) {
			n, hub := runtimeNode(t)
			hello := dshHello()
			hello["caps"].(map[string]any)["interrupt"] = true
			host := dialRuntime(t, n, hello)
			const sid = "interrupt-worker"
			if err := host.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{{SessionID: sid, Status: proto.StatusBlocked}}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "worker listed", func() bool { _, ok := listed(t, n)[sid]; return ok })

			release := make(chan struct{})
			defer close(release)
			requested := make(chan proto.Interaction, 1)
			hub.mu.Lock()
			hub.resolve = func(ix proto.Interaction) proto.Resolution {
				requested <- ix
				<-release
				return proto.Resolution{Dismiss: true}
			}
			hub.mu.Unlock()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			replied := make(chan error, 1)
			go func() {
				replied <- host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": proto.Interaction{
					SessionID: sid, Kind: kind, ToolName: "Bash", ToolUseID: "call-1",
				}}, nil)
			}()
			var ix proto.Interaction
			select {
			case ix = <-requested:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			_, err := request(t, n, "session.interrupt", map[string]any{"session_id": sid})
			if kind == proto.IxPlan {
				if runtimeadapter.ErrorCode(err) != proto.CodeInteractionPending || len(host.got("session.interrupt")) != 0 {
					t.Fatalf("plan interrupt: %v, runtime calls %d", err, len(host.got("session.interrupt")))
				}
				return
			}
			if err != nil || len(host.got("session.interrupt")) != 1 {
				t.Fatalf("permission interrupt: %v, runtime calls %d", err, len(host.got("session.interrupt")))
			}
			select {
			case err := <-replied:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			waitFor(t, "only the interrupted permission withdrawn", func() bool {
				hub.mu.Lock()
				defer hub.mu.Unlock()
				return slices.Equal(hub.cancels, []string{ix.ID})
			})
		})
	}
}

func TestRuntimeInteractionGoesToThePhone(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-6", "title": "deploy", "cwd": "/w/app"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-6"]; return ok })
	allow := true
	hub.mu.Lock()
	hub.resolve = func(ix proto.Interaction) proto.Resolution { return proto.Resolution{Allow: &allow} }
	hub.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var res proto.Resolution
	err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
		"kind": "permission", "session_id": "session-6", "tool_name": "bash", "tool_use_id": "call_1",
		"tool_input": map[string]any{"command": "rm -rf build"}, "summary": "rm -rf build"}}, &res)
	if err != nil {
		t.Fatal(err)
	}
	if res.Allow == nil || !*res.Allow {
		t.Fatalf("resolution %+v", res)
	}
	hub.mu.Lock()
	ix := hub.asked[0]
	hub.mu.Unlock()
	if ix.ID == "" || ix.SessionTitle != "deploy" || ix.Cwd != "/w/app" || !ix.Resumable || ix.ExpiresAt.IsZero() {
		t.Fatalf("asked %+v", ix)
	}
	if ix.Agent != "dsh" || ix.AgentLabel != "DSH" { // drawn as DSH's card, not Claude's (whose "Always Allow in Session" DSH cannot keep)
		t.Fatalf("agent %q label %q", ix.Agent, ix.AgentLabel)
	}

	// Asked again for the same tool call (through the next node): the same id, so the hub hangs it on the same card.
	_ = host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
		"kind": "permission", "session_id": "session-6", "tool_name": "bash", "tool_use_id": "call_1"}}, &res)
	hub.mu.Lock()
	again := hub.asked[1].ID
	hub.mu.Unlock()
	if again != ix.ID {
		t.Fatalf("ids %s / %s", ix.ID, again)
	}

	hub.mu.Lock()
	hub.resolve = func(proto.Interaction) proto.Resolution { return proto.Resolution{Dismiss: true} }
	hub.mu.Unlock()
	res = proto.Resolution{}
	_ = host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
		"kind": "question", "session_id": "session-6", "questions": []map[string]any{{"question": "Which?", "options": []map[string]any{{"label": "A"}}}}}}, &res)
	if !res.Dismiss {
		t.Fatalf("a dismissed card answers dismiss: %+v", res)
	}
	if err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
		"kind": "permission", "session_id": "not-listed"}}, &res); err == nil {
		t.Fatal("asked for a session the host does not list")
	}

	hub.mu.Lock()
	hub.resolve = func(ix proto.Interaction) proto.Resolution {
		if ix.Kind != proto.IxElicitation || ix.MCPServerName != "example-mcp" || ix.Elicitation == nil || ix.Elicitation.Mode != "form" {
			t.Errorf("unexpected elicitation card forwarded to hub: %+v", ix)
		}
		return proto.Resolution{Action: "accept", Content: map[string]any{"token": "ok"}}
	}
	hub.mu.Unlock()
	res = proto.Resolution{}
	if err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
		"kind": "elicitation", "session_id": "session-6", "mcp_server_name": "example-mcp", "summary": "Enter token",
		"elicitation": map[string]any{"mode": "form", "message": "Enter token", "requested_schema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}}, &res); err != nil {
		t.Fatalf("elicitation interaction.create failed: %v", err)
	}
	if res.Action != "accept" || res.Content["token"] != "ok" {
		t.Fatalf("elicitation resolution = %+v", res)
	}
}

// A card under an id the runtime chose is resumable, as one with a tool call id is: the runtime SDK asks the next node
// with the same card. So the hub keeps it through a hub link drop, and the drop answers node_gone (the runtime asks
// again once a hub is back), never a dismiss: that reached the runtime before it heard the hub was gone, and the Paseo
// bridge took a Codex or ACP card, which carries no tool call id, for one the user handed back (#8128). A card with
// neither id is still dismissed: its next ask would be another card.
func TestRuntimeCardSurvivesAHubLinkDrop(t *testing.T) {
	for _, tc := range []struct {
		name, id, toolUseID string
		resumable           bool
	}{
		{name: "the runtime's own id", id: "paseo-0123456789abcdef", resumable: true},
		{name: "a tool call id", toolUseID: "call_9", resumable: true},
		{name: "neither", resumable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, hub := runtimeNode(t)
			host := dialRuntime(t, n, dshHello())
			_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-7", "title": "build"}}})
			waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-7"]; return ok })
			asked, release := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(release) })
			hub.mu.Lock()
			hub.resolve = func(proto.Interaction) proto.Resolution { // on the phone, unanswered, until the link drops
				close(asked)
				<-release
				return proto.Resolution{Dismiss: true}
			}
			hub.mu.Unlock()

			var res proto.Resolution
			done := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				ix := map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "shell", "summary": "make"}
				if tc.id != "" {
					ix["id"] = tc.id
				}
				if tc.toolUseID != "" {
					ix["tool_use_id"] = tc.toolUseID
				}
				done <- host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": ix}, &res)
			}()
			select {
			case <-asked:
			case <-time.After(5 * time.Second):
				t.Fatal("the card never reached the hub")
			}
			hub.mu.Lock()
			ix := hub.asked[0]
			hub.mu.Unlock()
			if ix.Resumable != tc.resumable || (tc.id != "" && ix.ID != tc.id) {
				t.Fatalf("asked %s resumable %v (want %v)", ix.ID, ix.Resumable, tc.resumable)
			}

			hub.drop() // the hub link drops under the card
			var err error
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the runtime got no answer after the hub link dropped")
			}
			var re *rpc.Error
			gone := errors.As(err, &re) && re.Code == "node_gone"
			if tc.resumable && !gone {
				t.Fatalf("a resumable card under a dropped hub link: %v, %+v (want node_gone: the runtime asks the next hub)", err, res)
			}
			if !tc.resumable && (err != nil || !res.Dismiss) {
				t.Fatalf("a card with no stable id under a dropped hub link: %v, %+v (want a dismiss)", err, res)
			}
		})
	}
}

func TestRuntimeStartFromTheLauncher(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	host.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{"session": map[string]any{"session_id": "session-new", "cwd": "/w/app", "status": "idle"}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	launcherCache.Lock()
	launcherCache.at, launcherCache.list = time.Now(), []proto.Launcher{{Name: "claude"}}
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.at, launcherCache.list = time.Time{}, nil
		launcherCache.Unlock()
	})
	raw, err := nodeCall(t, n, "launchers.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var ls struct {
		Launchers []proto.Launcher `json:"launchers"`
	}
	_ = json.Unmarshal(raw, &ls)
	if len(ls.Launchers) != 2 || ls.Launchers[1].Name != "dsh" || ls.Launchers[1].Source != "dsh" || ls.Launchers[1].Agent != "dsh" {
		t.Fatalf("launchers %s", raw)
	}
	raw, err = nodeCall(t, n, "session.start", map[string]any{"cwd": "/w/app", "launcher": "dsh", "async": true})
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		Session proto.Session `json:"session"`
	}
	_ = json.Unmarshal(raw, &started)
	if started.Session.SessionID != "session-new" || started.Session.Agent != "dsh" {
		t.Fatalf("started %s", raw)
	}
	if _, ok := listed(t, n)["session-new"]; !ok {
		t.Fatal("not listed right after the start")
	}
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-new", "text": "go"}); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeStartForwardsAntigravityImageOnlyPrompt(t *testing.T) {
	node, _ := runtimeNode(t)
	hello := map[string]any{"runtime": "agy", "launcher": "agy", "version": "test", "caps": map[string]any{"start": true}}
	host := dialRuntime(t, node, hello)
	host.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{"session": proto.Session{SessionID: "agy-new", Cwd: "/work"}}, nil
		}
		return nil, nil
	}
	images := []proto.Image{{Mime: "image/png", Data: "aW1hZ2U="}}
	_, err := nodeCall(t, node, "session.start", map[string]any{"cwd": "/work", "host": proto.HostAgy,
		"launcher": "agy", "client_msg_id": "start-photo", "images": images})
	if err != nil {
		t.Fatal(err)
	}
	starts := host.got("session.start")
	var start struct {
		Prompt      string        `json:"prompt"`
		ClientMsgID string        `json:"client_msg_id"`
		Images      []proto.Image `json:"images"`
	}
	if len(starts) != 1 || json.Unmarshal(starts[0], &start) != nil || start.Prompt != "" ||
		start.ClientMsgID != "start-photo" || !slices.Equal(start.Images, images) {
		t.Fatalf("runtime starts: %s", starts)
	}
}

// A runtime's session can list the subagents and background tasks it left running (DSH's subagents, workflows,
// background shells): the rows keep the valid ones, each subagent readable as "<session>@<child>"; the calls and
// pushes about a subagent go to (and come from) the runtime of its parent, whatever it is not.
func TestRuntimeSubagentsAndBackground(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	host.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.items" {
			return map[string]any{"items": []proto.Item{{ID: "1#0", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "from the child"}},
				"has_more": false, "history": "dsh:session-7@child-1", "to_seq": 1}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	started := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "session-7", "status": "done",
		"subagents": []map[string]any{
			{"id": "child-1", "session_id": "whatever", "description": "Map the code", "running": true, "tool_use_id": "call-1", "started_at": started,
				"model": strings.Repeat("m", runtimeadapter.MaxTaskText+1), "tokens": 1234},
			{"id": "../bad", "description": "not a valid id", "running": true},
			{"id": "child-1", "description": "the same child twice"},
			{"id": "child-2", "description": "done already", "running": false},
		},
		"background": []map[string]any{
			{"id": "workflow-1", "kind": "agent", "description": "review", "output_file": "/etc/passwd", "started_at": started},
			{"id": "bash-1", "kind": "anything", "command": "sleep 60"},
			{"id": " ", "kind": "shell"},
		},
	}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-7"]; return ok })
	s := listed(t, n)["session-7"]
	if len(s.Subagents) != 2 || s.Subagents[0].SessionID != "session-7@child-1" || !s.Subagents[0].Running ||
		s.Subagents[0].ToolUseID != "call-1" || !s.Subagents[0].StartedAt.Equal(started) || s.Subagents[1].SessionID != "session-7@child-2" {
		t.Fatalf("subagents %+v", s.Subagents)
	}
	if a := s.Subagents[0]; a.Model != strings.Repeat("m", runtimeadapter.MaxTaskText)+"…" || a.Tokens != 1234 { // #5030: its model clipped like its text
		t.Fatalf("subagent model %q tokens %d", a.Model, a.Tokens)
	}
	if len(s.Background) != 2 || s.Background[0].Kind != "agent" || s.Background[0].OutputFile != "" || s.Background[1].Kind != "shell" {
		t.Fatalf("background %+v", s.Background)
	}

	// Paging and watching the subagent go to the parent's runtime with the subagent's id.
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "session-7@child-1", "turns": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "from the child") {
		t.Fatalf("page %s", raw)
	}
	var p struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(host.got("session.items")[0], &p)
	if p.SessionID != "session-7@child-1" {
		t.Fatalf("asked the runtime about %q", p.SessionID)
	}
	if _, err := nodeCall(t, n, "session.watch", map[string]any{"session_id": "session-7@child-1", "since_seq": 0}); err != nil {
		t.Fatal(err)
	}
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "session-7@child-1", "from_seq": 1, "to_seq": 2, "history": "h",
		"items": []proto.Item{{ID: "2#0", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "more"}}})
	_ = host.peer.Notify("session.delta", map[string]any{"session_id": "session-7@child-1", "text": "mo"})
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "session-8@child-1", "to_seq": 1}) // not its session
	waitFor(t, "the subagent's items and live text at the hub", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.items) == 1 && len(hub.deltas) == 1
	})
	time.Sleep(50 * time.Millisecond)
	hub.mu.Lock()
	got := len(hub.items)
	hub.mu.Unlock()
	if got != 1 {
		t.Fatalf("pushes for a subagent of a session the runtime does not list went through: %d", got)
	}

	// An id that only looks like a subagent's is no runtime's.
	for _, id := range []string{"session-7@", "@child-1", "session-7@a/b"} {
		if h, _, _ := n.runtimes.belongs(id); h != nil {
			t.Fatalf("%q belongs to a runtime", id)
		}
	}
}

// A session of a runtime's that another of its sessions started (is_subagent, parent_session_id: an agent another
// Paseo agent created, #4494) is listed under it, with its root filled in, however deep. One that waits for the user
// is a row of its own while it does: it names no parent, so no app folds it away or leaves it out of a count; it names
// the parent it asks for instead (asking_parent_session_id, #5120). The runtime's started_at is kept; what the rows
// fold under is the manager's, whatever the runtime says.
func TestRuntimeSessionAnotherStarted(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, paseoHello())
	rows := func(leaf string) []map[string]any {
		return []map[string]any{
			{"session_id": "lead", "status": "idle", "cwd": "/w/app", "started_at": "2026-11-12T08:00:00Z",
				"folded_under": "x", "children": map[string]any{"total": 9}, "asking_parent_session_id": "y"},
			{"session_id": "mid", "status": "idle", "cwd": "/w/app", "is_subagent": true, "parent_session_id": "lead"},
			{"session_id": "leaf", "status": leaf, "cwd": "/w/app", "is_subagent": true, "parent_session_id": "mid", "root_session_id": "lead"},
		}
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": rows("working")})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["leaf"]; return ok })
	got := listed(t, n)
	if mid, leaf := got["mid"], got["leaf"]; !mid.IsSubagent || mid.ParentSessionID != "lead" || mid.RootSessionID != "lead" ||
		!leaf.IsSubagent || leaf.ParentSessionID != "mid" || leaf.RootSessionID != "lead" || got["lead"].IsSubagent {
		t.Fatalf("mid under %q (root %q), leaf under %q (root %q)", mid.ParentSessionID, mid.RootSessionID, leaf.ParentSessionID, leaf.RootSessionID)
	}
	if lead := got["lead"]; !lead.StartedAt().Equal(time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC)) || lead.FoldedUnder() != "" ||
		lead.Children() != (proto.SessionChildren{}) || lead.AskingParentSessionID() != "" {
		t.Fatalf("the runtime's started_at, and none of the rest of the hierarchy: %+v", lead.Hierarchy)
	}
	if leaf := got["leaf"]; leaf.AskingParentSessionID() != "" {
		t.Fatalf("a working child asks for no parent: %+v", leaf.Hierarchy)
	}

	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": rows("blocked")})
	waitFor(t, "waiting for the user", func() bool { return listed(t, n)["leaf"].Status == proto.StatusBlocked })
	got = listed(t, n)
	if leaf := got["leaf"]; leaf.IsSubagent || leaf.ParentSessionID != "" || leaf.RootSessionID != "" {
		t.Fatalf("a session that waits for the user still names a parent: %+v", leaf)
	}
	if leaf := got["leaf"]; leaf.AskingParentSessionID() != "mid" {
		t.Fatalf("a session that waits for the user names the parent it asks for: %+v", leaf.Hierarchy)
	}
	if mid := got["mid"]; !mid.IsSubagent || mid.ParentSessionID != "lead" {
		t.Fatalf("the others keep theirs: %+v", mid)
	}

	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": rows("idle")})
	waitFor(t, "answered: under its parent again", func() bool { s := listed(t, n)["leaf"]; return s.ParentSessionID == "mid" && s.RootSessionID == "lead" })
	if leaf := listed(t, n)["leaf"]; leaf.AskingParentSessionID() != "" {
		t.Fatalf("answered, it asks for no parent: %+v", leaf.Hierarchy)
	}
}

// "Always Allow in Session" on a runtime's card (#3974): the node names the grant, never the runtime: one key for this runtime's
// tool, only on a permission card that offers it, never in the health space or on a card with fields.
func TestRuntimeAskAlwaysKeys(t *testing.T) {
	n, hub := runtimeNode(t)
	hello := dshHello()
	hello["caps"].(map[string]any)["keep_always"] = true // DSH asks the hub to keep it (caps.keep_always)
	host := dialRuntime(t, n, hello)
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "session-7", "title": "deploy", "cwd": "/w/app"},
		{"session_id": "session-h", "title": "health", "cwd": "/home/me/.persona/tracks/qa-private"},
	}})
	waitFor(t, "listed", func() bool { m := listed(t, n); _, a := m["session-7"]; _, b := m["session-h"]; return a && b })
	allow := true
	hub.mu.Lock()
	hub.resolve = func(proto.Interaction) proto.Resolution { return proto.Resolution{Allow: &allow, Always: true} }
	hub.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ask := func(ix map[string]any) proto.Interaction {
		t.Helper()
		var res proto.Resolution
		if err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": ix}, &res); err != nil {
			t.Fatal(err)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.asked[len(hub.asked)-1]
	}
	for _, c := range []struct {
		name string
		ix   map[string]any
		want []string
	}{
		{"offered", map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "Bash", "tool_use_id": "c1",
			"always_label": "本会话不再问 Bash"}, []string{"runtime:dsh:tool:Bash"}},
		{"the runtime's own keys are dropped", map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "Bash",
			"tool_use_id": "c2", "always_label": "本会话不再问 Bash", "always_keys": []string{"tool:*", "runtime:dsh:tool:Edit"}},
			[]string{"runtime:dsh:tool:Bash"}},
		{"not offered", map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "Bash", "tool_use_id": "c3",
			"always_keys": []string{"runtime:dsh:tool:Bash"}}, nil},
		{"explicit refusal", map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "Bash",
			"tool_use_id": "declined", "always_label": "Always", "always_honored": false}, nil},
		{"no tool", map[string]any{"kind": "permission", "session_id": "session-7", "tool_use_id": "c4", "always_label": "x"}, nil},
		{"a card with fields", map[string]any{"kind": "permission", "session_id": "session-7", "tool_name": "Bash", "tool_use_id": "c5",
			"always_label": "x", "fields": []map[string]any{{"key": "pw", "label": "密码", "secret": true}}}, nil},
		{"the health space", map[string]any{"kind": "permission", "session_id": "session-h", "tool_name": "Bash", "tool_use_id": "c6",
			"always_label": "x"}, nil},
		{"a question", map[string]any{"kind": "question", "session_id": "session-7", "tool_use_id": "c7", "always_label": "x",
			"always_keys": []string{"runtime:dsh:tool:Bash"},
			"questions":   []map[string]any{{"question": "Which?", "options": []map[string]any{{"label": "A"}}}}}, nil},
	} {
		got := ask(c.ix)
		if !slices.Equal(got.AlwaysKeys, c.want) {
			t.Errorf("%s: always keys %q, want %q", c.name, got.AlwaysKeys, c.want)
		}
		scope := proto.AlwaysNone
		if len(c.want) != 0 {
			scope = proto.AlwaysTool
		}
		if got.Kind == proto.IxPermission && (got.AlwaysScope != scope || scope == proto.AlwaysNone && got.AlwaysLabel != "") {
			t.Errorf("%s: scope %q, label %q, want %q", c.name, got.AlwaysScope, got.AlwaysLabel, scope)
		}
	}
}

// A runtime that did not ask the hub to keep its grants gets no key, whatever its card offers: opencode's always is its
// own save rule and Paseo's its suggestions (Bash(npm test)), narrower than the whole tool (#3974 review).
func TestRuntimeAskAlwaysKeysOnlyWhenAsked(t *testing.T) {
	for _, c := range []struct {
		runtime, label string
	}{
		{"opencode", "总是允许 npm test *"},
		{"paseo", "这个项目不再问：Bash(npm test)"},
		{"dsh", "本会话不再问 Bash"}, // an older DSH plugin, without caps.keep_always
	} {
		t.Run(c.runtime, func(t *testing.T) {
			n, hub := runtimeNode(t)
			host := dialRuntime(t, n, map[string]any{"runtime": c.runtime, "name": c.runtime, "version": "test",
				"caps": map[string]any{"send": true}})
			_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-8", "cwd": "/w/app"}}})
			waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-8"]; return ok })
			allow := true
			hub.mu.Lock()
			hub.resolve = func(proto.Interaction) proto.Resolution { return proto.Resolution{Allow: &allow, Always: true} }
			hub.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var res proto.Resolution
			if err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
				"kind": "permission", "session_id": "session-8", "tool_name": "Bash", "tool_use_id": "c1",
				"always_label": c.label, "always_keys": []string{"runtime:" + c.runtime + ":tool:Bash"}}}, &res); err != nil {
				t.Fatal(err)
			}
			hub.mu.Lock()
			got := hub.asked[len(hub.asked)-1]
			hub.mu.Unlock()
			if len(got.AlwaysKeys) != 0 {
				t.Fatalf("always keys %q, want none", got.AlwaysKeys)
			}
			if got.AlwaysLabel != c.label || got.AlwaysScope != proto.AlwaysNamed {
				t.Fatalf("the runtime's own always offer was changed: %q", got.AlwaysLabel)
			}
		})
	}
}

func TestRuntimeResumeKeepsIdentityAndForwardsModelSettings(t *testing.T) {
	n, hub := runtimeNode(t)
	hello := dshHello()
	hello["caps"].(map[string]any)["tool_preparation"] = map[string]any{"resume_existing": true}
	runtime := dialRuntime(t, n, hello)
	const session = "runtime-existing"
	if err := runtime.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": session, "cwd": n.home, "status": proto.StatusOffline,
	}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the existing runtime session", func() bool { return listed(t, n)[session].SessionID == session })
	n.state.Put(session, sessions.Record{Launcher: "dsh", Cwd: n.home, StopCause: proto.StopIdle})
	hub.mu.Lock()
	hub.answer = func(method string, _ json.RawMessage) (any, error, bool) {
		if method == "state.load" {
			row, _ := n.state.Get(session)
			return map[string]any{"sessions": map[string]sessions.Record{session: row}}, nil, true
		}
		return nil, nil, false
	}
	hub.mu.Unlock()
	runtime.mu.Lock()
	runtime.answer = func(method string, _ json.RawMessage) (any, error) {
		if method == "session.resume" {
			return map[string]any{"session": proto.Session{SessionID: session, Cwd: n.home, Status: proto.StatusWorking}}, nil
		}
		return nil, fmt.Errorf("unexpected runtime method %s", method)
	}
	runtime.mu.Unlock()
	_, err := nodeCall(t, n, "session.start", map[string]any{"resume_session_id": session, "resume_automatic": true,
		"agent_send_settings": true, "model": "gemini-4-neon-xhigh", "effort": "xhigh", "prompt": "Continue"})
	if err != nil {
		t.Fatal(err)
	}
	sends := runtime.got("session.resume")
	var call map[string]any
	if len(sends) != 1 || json.Unmarshal(sends[0], &call) != nil || call["resume_session_id"] != session ||
		call["model"] != "gemini-4-neon-xhigh" || call["effort"] != "xhigh" || call["prompt"] != "Continue" {
		t.Fatalf("native resume = %s", sends)
	}
	if len(runtime.got("session.start")) != 0 {
		t.Fatal("resuming an existing conversation created another one")
	}
}

func TestNativeAntigravityStopRoutesBeforeTerminalIDValidation(t *testing.T) {
	n, _ := testNode(t)
	node, runtime := net.Pipe()
	t.Cleanup(func() { node.Close(); runtime.Close() })
	const id = "agy-11111111-2222-4333-8444-555555555555"
	n.runtimes = newRuntimeRegistry()
	client, server := rpc.New("node", node), rpc.New("native", runtime)
	n.runtimes.owner[id] = &runtimeConn{peer: client, builtinAgy: true}
	server.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		var request struct {
			ID     string `json:"session_id"`
			Retire bool   `json:"retire"`
		}
		if err := json.Unmarshal(params, &request); err != nil || method != "session.stop" || request.ID != id || request.Retire {
			return nil, fmt.Errorf("unexpected stop RPC %s: %+v, %v", method, request, err)
		}
		return nil, nil
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), runtime) }()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if stopped, err := n.stopWithCause(ctx, id, false, proto.StopUser); err != nil || !stopped {
		t.Fatalf("native stop = %t, %v", stopped, err)
	}
}

func TestRuntimeSendSettingsAreIndependentOfSessionModes(t *testing.T) {
	for _, tc := range []struct {
		name          string
		inline, modes bool
		want          []string
	}{
		{"inline only", true, false, []string{"session.send"}},
		{"modes only", false, true, []string{"session.modes", "session.send"}},
		{"neither", false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, home := testNode(t)
			n.runtimes = newRuntimeRegistry()
			var calls []string
			h := switchRuntimeFixture(t, n, "fixture", func(method string, p map[string]any) (any, error) {
				calls = append(calls, method)
				if method == "session.modes" || tc.inline {
					if p["model"] != "next-model" || p["effort"] != "high" {
						t.Errorf("%s lost settings: %v", method, p)
					}
				}
				return nil, nil
			})
			h.hello.Caps.SendModelSettings = &tc.inline
			h.hello.Caps.Modes, h.hello.Caps.Model = tc.modes, tc.modes
			n.runtimes.setSessions(h, []proto.Session{{SessionID: "idle-agent", Cwd: home, Status: proto.StatusIdle}})
			_, err := request(t, n, "session.send", map[string]any{"session_id": "idle-agent", "text": "Continue",
				"agent_send_settings": true, "model": "next-model", "effort": "high"})
			if !slices.Equal(calls, tc.want) || (err == nil) != (len(tc.want) > 0) {
				t.Fatalf("calls = %v, error = %v", calls, err)
			}
		})
	}
}

func TestRuntimeEffortChangePreservesTheModelUntilAnExplicitReset(t *testing.T) {
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	model := "selected-model"
	h := switchRuntimeFixture(t, n, "fixture", func(method string, p map[string]any) (any, error) {
		if method == "session.modes" {
			if value, ok := p["model"].(string); ok {
				model = value
			}
		} else if method != "session.send" || model != "selected-model" {
			t.Errorf("%s with model %q", method, model)
		}
		return nil, nil
	})
	h.hello.Caps.Modes, h.hello.Caps.Model = true, true
	n.runtimes.setSessions(h, []proto.Session{{SessionID: "agent", Cwd: home, Model: model, Status: proto.StatusOffline}})
	if _, err := request(t, n, "session.send", map[string]any{"session_id": "agent", "text": "Continue",
		"agent_send_settings": true, "model": "", "effort": "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := request(t, n, "session.modes", map[string]any{"session_id": "agent", "model": ""}); err != nil || model != "" {
		t.Fatalf("explicit reset = %q, %v", model, err)
	}
}

// A message that brings an effort with it passes any well-formed level on, as a change of the running session's effort
// does: the runtime knows the levels of its models (Antigravity's minimal is none of Claude Code's).
func TestSendPassesTheRuntimesOwnEffort(t *testing.T) {
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	sent := make(chan any, 4)
	h := switchRuntimeFixture(t, n, agyAgent, func(method string, request map[string]any) (any, error) {
		if method != "session.send" {
			return nil, &rpc.Error{Code: "unsupported"}
		}
		sent <- request["effort"]
		return map[string]any{"delivered": "sent"}, nil
	})
	h.hello.Caps.Modes, h.hello.Caps.Model = true, true
	row := proto.Session{SessionID: "agy-11111111-2222-4333-8444-555555555555", Agent: agyAgent, Launcher: agyAgent, Cwd: home, Status: proto.StatusIdle}
	n.runtimes.setSessions(h, []proto.Session{row})
	send := func(effort string) error {
		_, err := request(t, n, "session.send", map[string]any{"session_id": row.SessionID, "text": "Continue " + effort,
			"agent_send_settings": true, "effort": effort})
		return err
	}
	if err := send("minimal"); err != nil {
		t.Fatal(err)
	}
	if got := <-sent; got != "minimal" {
		t.Fatalf("the runtime got effort %v", got)
	}
	if err := send("not a level"); rpcCode(err) != "invalid_argument" || len(sent) != 0 {
		t.Fatalf("a malformed level = %v, %d sent", err, len(sent))
	}
}

func TestNativeAntigravitySendReturnsTheNativeReceipt(t *testing.T) {
	n, _ := testNode(t)
	node, runtime := net.Pipe()
	t.Cleanup(func() { node.Close(); runtime.Close() })
	const id = "agy-11111111-2222-4333-8444-555555555555"
	n.runtimes = newRuntimeRegistry()
	client, server := rpc.New("node", node), rpc.New("native", runtime)
	h := &runtimeConn{peer: client, builtinAgy: true}
	h.hello.Runtime, h.hello.Agent, h.hello.Caps.Send = "agy", "agy", true
	n.runtimes.owner[id] = h
	server.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "session.send" {
			return nil, fmt.Errorf("unexpected RPC %s", method)
		}
		return map[string]any{"delivered": "sent"}, nil
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), runtime) }()
	body, _ := json.Marshal(map[string]string{"session_id": id, "text": "during this turn"})
	out, err, handled := n.runtimeHandle(t.Context(), h, "session.send", body)
	reply, _ := out.(map[string]any)
	if err != nil || !handled || reply["queued"] != nil || reply["delivered"] != "sent" {
		t.Fatalf("native send = %+v, %v, %t", out, err, handled)
	}
}

func TestColdAntigravityUUIDStopsThroughTheNativeLauncher(t *testing.T) {
	n, _ := testNode(t)
	const id = "agy-11111111-2222-4333-8444-555555555555"
	n.runtimes = newRuntimeRegistry()
	if stopped, err := n.stopWithCause(t.Context(), id, false, proto.StopUser); stopped || rpcCode(err) != "runtime_away" {
		t.Fatalf("unconnected native stop = %t, %v", stopped, err)
	}
	node, runtime := net.Pipe()
	t.Cleanup(func() { node.Close(); runtime.Close() })
	client, server := rpc.New("node", node), rpc.New("native", runtime)
	h := n.runtimes.add(nil)
	h.peer, h.ready, h.builtinAgy = client, true, true
	h.hello.Runtime, h.hello.Agent, h.hello.Launcher, h.hello.Caps.Start = "agy", "agy", "agy", true
	server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || method != "session.stop" || p.ID != id {
			return nil, fmt.Errorf("unexpected cold stop: %s %q %v", method, p.ID, err)
		}
		return nil, nil
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), runtime) }()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if stopped, err := n.stopWithCause(ctx, id, false, proto.StopUser); err != nil || !stopped {
		t.Fatalf("connected unregistered native stop = %t, %v", stopped, err)
	}
}

// A Codex companion's session id is no UUID: session.stop goes to its runtime and stops the run there, whether or not a
// runtime lists it yet, and says so when none is connected.
func TestCodexCompanionStopReachesItsRuntime(t *testing.T) {
	const id = "codex-0123456789abcdef0123456789abcdef"
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed=%v", listed), func(t *testing.T) {
			n, _ := testNode(t)
			n.runtimes = newRuntimeRegistry()
			if _, err := request(t, n, "session.stop", map[string]any{"session_id": id}); rpcCode(err) != "runtime_away" {
				t.Fatalf("a stop nothing could take = %v", err)
			}
			node, runtime := net.Pipe()
			t.Cleanup(func() { node.Close(); runtime.Close() })
			client, server := rpc.New("node", node), rpc.New("native", runtime)
			h := n.runtimes.add(nil)
			h.peer, h.ready, h.builtin = client, true, "codex"
			h.hello.Runtime, h.hello.Agent, h.hello.Launcher, h.hello.Caps.Start = "codex", "codex", "codex", true
			if listed {
				h.sessions = []proto.Session{{SessionID: id, Agent: "codex", Status: proto.StatusWorking}}
				n.runtimes.owner[id] = h
			}
			var stops atomic.Int32
			var refuse atomic.Bool
			server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
				var p struct {
					ID string `json:"session_id"`
				}
				if err := json.Unmarshal(raw, &p); err != nil || method != "session.stop" || p.ID != id {
					return nil, fmt.Errorf("unexpected %s %s", method, raw)
				}
				if refuse.Load() {
					return nil, &rpc.Error{Code: "not_stopped", Message: "still running"}
				}
				stops.Add(1)
				return map[string]bool{"settled": true}, nil
			}
			go func() { _ = client.Serve(t.Context(), node) }()
			go func() { _ = server.Serve(t.Context(), runtime) }()
			res, err := request(t, n, "session.stop", map[string]any{"session_id": id})
			if err != nil || res["stopped"] != true || stops.Load() != 1 {
				t.Fatalf("stop = %+v, %v after %d calls", res, err, stops.Load())
			}
			refuse.Store(true)
			if _, err := request(t, n, "session.stop", map[string]any{"session_id": id}); rpcCode(err) != "not_stopped" {
				t.Fatalf("a stop the runtime refused = %v", err)
			}
		})
	}
	n, _ := testNode(t)
	if _, err := n.stopWithCause(t.Context(), "codex-not-an-id", false, proto.StopUser); err == nil || !strings.Contains(err.Error(), "invalid session id") {
		t.Fatalf("a made-up id = %v", err)
	}
}

func TestModeValidationReturnsAClientError(t *testing.T) {
	for _, choice := range [][2]string{{"unknown-mode", ""}, {"", "unknown-effort"}} {
		if err := validModes(choice[0], choice[1]); rpcCode(err) != "invalid_argument" {
			t.Fatalf("invalid modes %v = %v", choice, err)
		}
	}
}

func TestMissingFileQueriesReturnNotFound(t *testing.T) {
	n, _ := testNode(t)
	missing := filepath.Join(t.TempDir(), "removed-workspace")
	for method, params := range map[string]map[string]any{
		"file.thumb": {"cwd": missing, "path": "example.png"},
		"file.read":  {"cwd": missing, "path": "example.png"},
		"file.chunk": {"cwd": missing, "path": "example.png"},
		"git.status": {"cwd": missing, "identity_only": true},
	} {
		if _, err := request(t, n, method, params); rpcCode(err) != proto.CodeNotFound || strings.Contains(err.Error(), missing) {
			t.Errorf("%s returned %v for a missing workspace", method, err)
		}
	}
}

func TestManagedIdleStopChecksQueuedInputAndPreservesResume(t *testing.T) {
	n, _ := testNode(t)
	node, driver := net.Pipe()
	t.Cleanup(func() { node.Close(); driver.Close() })
	client, server := rpc.New("node", node), rpc.New("driver", driver)
	const id = "codex-session"
	n.runtimes = newRuntimeRegistry()
	h := &runtimeConn{peer: client, builtin: "codex", ready: true, sessions: []proto.Session{{SessionID: id, Status: proto.StatusIdle, StartedByPersona: true, Queued: []string{"wait"}}}}
	h.hello.Caps.ToolPreparation.ResumeExisting = true
	n.runtimes.owner[id] = h
	server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var req runtimeCallParams
		if err := json.Unmarshal(raw, &req); err != nil || method != "session.close" || req.SessionID != id || !req.OnlyIdle {
			return nil, fmt.Errorf("unexpected %s %s", method, raw)
		}
		return nil, nil
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), driver) }()
	if stopped, err := n.stopWithCause(t.Context(), id, true, proto.StopIdle); err != nil || stopped {
		t.Fatal(stopped, err)
	}
	h.sessions[0].Queued = nil
	if stopped, err := n.stopWithCause(t.Context(), id, true, proto.StopIdle); err != nil || !stopped || n.stopCause(id) != proto.StopIdle {
		t.Fatal(stopped, err, n.stopCause(id))
	}
}
