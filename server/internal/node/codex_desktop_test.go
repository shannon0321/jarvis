package node

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// fakeCodexBus plays the Codex App's IPC bus: it answers initialize, asks the new client a discovery question (as the
// App does for other clients' requests), and has one window owning `owned`.
type fakeCodexBus struct {
	owned  string
	opened atomic.Bool // the App was asked to open `later`: from then on it owns it too
	later  string
	turns  chan map[string]any
	stops  chan map[string]any // interrupt requests the owning window took
	asked  chan bool           // the client answered the bus's discovery question

	// The owning window's thread settings (codex_desktop_effort.go): the updates it took, the effort it reads back,
	// and how it answers an update (an error, not applied, applied but read back unchanged).
	settings   chan map[string]any
	mu         sync.Mutex
	model      string
	effort     *string
	refuse     string
	notApplied bool
	unchanged  bool
}

// holds: the window owns the request's thread.
func (b *fakeCodexBus) holds(params map[string]any) bool {
	return params["conversationId"] == b.owned || b.opened.Load() && params["conversationId"] == b.later
}

func startFakeCodexBus(t *testing.T, owned string) (home string, bus *fakeCodexBus) {
	t.Helper()
	// The home of an App: its sidebar state is there (on Windows the bus is found only next to one). A test that
	// wants another writes its own.
	home, l := listenFakeCodexBus(t) // codex_desktop_unix_test.go, codex_desktop_windows_test.go
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	bus = &fakeCodexBus{owned: owned, turns: make(chan map[string]any, 1), stops: make(chan map[string]any, 1), asked: make(chan bool, 1),
		settings: make(chan map[string]any, 4)}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go bus.serve(conn)
		}
	}()
	return home, bus
}

func busWrite(conn net.Conn, v any) {
	b, _ := json.Marshal(v)
	head := make([]byte, 4)
	binary.LittleEndian.PutUint32(head, uint32(len(b)))
	conn.Write(append(head, b...))
}

func busRead(conn net.Conn) (map[string]any, error) {
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, err
	}
	b := make([]byte, binary.LittleEndian.Uint32(head))
	if _, err := io.ReadFull(conn, b); err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

func (b *fakeCodexBus) serve(conn net.Conn) {
	defer conn.Close()
	for {
		m, err := busRead(conn)
		if err != nil {
			return
		}
		id, _ := m["requestId"].(string)
		method, _ := m["method"].(string)
		version, _ := m["version"].(float64)
		params, _ := m["params"].(map[string]any)
		ok := func(result any) {
			busWrite(conn, map[string]any{"type": "response", "requestId": id, "resultType": "success", "method": method, "handledByClientId": "window", "result": result})
		}
		fail := func() {
			busWrite(conn, map[string]any{"type": "response", "requestId": id, "resultType": "error", "error": "no-client-found"})
		}
		switch {
		case m["type"] == "client-discovery-response":
			select { // one is enough to tell; a later connection's must not hold the bus
			case b.asked <- true:
			default:
			}
		case method == "initialize":
			ok(map[string]any{"clientId": "persona"})
			busWrite(conn, map[string]any{"type": "client-discovery-request", "requestId": "q1", "request": map[string]any{"method": "ide-context"}})
		case method == "thread-owner-discovery" && version == 1 && (params["conversationId"] == b.owned || b.opened.Load() && params["conversationId"] == b.later):
			ok(map[string]any{"supportsUntrustedAppInput": true})
		case method == "thread-follower-start-turn" && version == 2 && m["targetClientId"] == "window" && (params["conversationId"] == b.owned || b.opened.Load() && params["conversationId"] == b.later):
			b.turns <- params
			ok(map[string]any{"result": map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}}})
		case method == "thread-follower-interrupt-turn" && version == 4 && m["targetClientId"] == "window" && params["conversationId"] == b.owned:
			b.stops <- params
			ok(map[string]any{"interruptedTurnId": "turn-1", "ok": true})
		case method == "thread-follower-update-thread-settings" && version == 2 && m["targetClientId"] == "window" && b.holds(params):
			b.settings <- params
			b.mu.Lock()
			refuse, applied := b.refuse, !b.notApplied
			ts, _ := params["threadSettings"].(map[string]any)
			if refuse == "" && applied && !b.unchanged {
				if mod, _ := ts["model"].(string); mod != "" {
					b.model = mod
				}
				if e, _ := ts["effort"].(string); e != "" {
					b.effort = &e
				}
			}
			b.mu.Unlock()
			if refuse != "" {
				busWrite(conn, map[string]any{"type": "response", "requestId": id, "resultType": "error", "error": refuse})
				continue
			}
			ok(map[string]any{"applied": applied})
		case method == "thread-follower-read-model-settings" && version == 1 && m["targetClientId"] == "window" && b.holds(params):
			b.mu.Lock()
			mod, e := cmp.Or(b.model, "gpt-x"), b.effort
			b.mu.Unlock()
			ok(map[string]any{"settings": map[string]any{"model": mod, "reasoningEffort": e, "modelProvider": "openai"}})
		default:
			fail()
		}
	}
}

func TestSendCodexDesktopRunsTurnInOwningWindow(t *testing.T) {
	home, bus := startFakeCodexBus(t, "thread-a")
	if !codexDesktopAvailable(home) {
		t.Fatal("the bus socket is not seen")
	}
	n := &Node{dir: t.TempDir()}
	if err := n.sendCodexDesktop(context.Background(), codexSource{home: home, thread: "thread-a"}, "hello", nil); err != nil {
		t.Fatal(err)
	}
	p := <-bus.turns
	req := p["turnStart"].(map[string]any)["request"].(map[string]any)
	in := req["input"].([]any)[0].(map[string]any)
	if req["threadId"] != "thread-a" || in["type"] != "text" || in["text"] != "hello" || req["clientUserMessageId"] == "" {
		t.Fatalf("turn request = %v", req)
	}
	select {
	case <-bus.asked:
	default:
		t.Fatal("the bus's discovery question was not answered")
	}
}

func TestCodexDesktopAvailableNeedsTheSocket(t *testing.T) {
	noFakeCodexBus(t)
	if codexDesktopAvailable(t.TempDir()) || codexDesktopAvailable("") {
		t.Fatal("no App bus here")
	}
}

func TestCodexDesktopTurnFromRolloutTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	write := func(lines ...string) {
		f, _ := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		for _, l := range lines {
			f.WriteString(l + "\n")
		}
		f.Close()
	}
	write(`{"type":"session_meta","payload":{}}`, `{"type":"event_msg","payload":{"type":"task_started"}}`)
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusWorking {
		t.Fatalf("running turn = %s", got)
	}
	write(`{"type":"event_msg","payload":{"type":"task_complete"}}`)
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusDone {
		t.Fatalf("finished turn = %s", got)
	}
}

func TestCodexDesktopLongTurnKeepsItsState(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	start := "{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\"}}\n"
	work := "{\"type\":\"response_item\",\"payload\":{\"text\":\"" + strings.Repeat("x", 300<<10) + "\"}}\n"
	if err := os.WriteFile(p, []byte(start+work), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusWorking {
		t.Fatalf("running turn whose start is outside the tail = %s", got)
	}
	appendText := func(text string) {
		t.Helper()
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	appendText(work)
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusWorking {
		t.Fatalf("appended work lost the running state = %s", got)
	}
	appendText(`{"type":"event_msg","payload":{"type":"task_comp`)
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusWorking {
		t.Fatalf("partial event changed the running state = %s", got)
	}
	appendText("lete\"}}\n" + work)
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusDone {
		t.Fatalf("completed turn whose end is outside the tail = %s", got)
	}
	if err := os.WriteFile(p, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := desktopCatalog.RolloutTurn(p); got != proto.StatusWorking {
		t.Fatalf("truncated rollout kept the previous state = %s", got)
	}
}

func TestCodexOriginTellsAppChatsFromCLIAndSubagents(t *testing.T) {
	home, _ := startFakeCodexBus(t, "x")
	write := func(name, meta string) codexSource {
		p := filepath.Join(home, name+".jsonl")
		os.WriteFile(p, []byte(`{"type":"session_meta","payload":`+meta+"}\n"), 0o600)
		return codexSource{home: home, thread: name, path: p}
	}
	os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte(`{"projectless-thread-ids":["app","work"]}`), 0o600)
	app := write("app", `{"originator":"Codex Desktop","source":"vscode"}`)
	work := write("work", `{"originator":"codex_work_desktop","source":"vscode"}`)
	tool := write("tool", `{"originator":"Codex Desktop","source":"vscode"}`)
	workTool := write("work-tool", `{"originator":"codex_work_desktop","source":"vscode"}`)
	cli := write("cli", `{"originator":"codex-tui","source":"cli"}`)
	sub := write("sub", `{"originator":"Codex Desktop","source":{"subagent":{"thread_spawn":{"parent_thread_id":"app","depth":1}}}}`)
	workSub := write("work-sub", `{"originator":"codex_work_desktop","source":{"subagent":{"thread_spawn":{"parent_thread_id":"work","depth":1}}}}`)
	if !codexDesktopChat(app) || !codexDesktopChat(work) || codexDesktopChat(cli) || codexDesktopChat(sub) || codexDesktopChat(workSub) || codexDesktopChat(tool) || codexDesktopChat(workTool) {
		t.Fatal("only a chat the App lists goes through its bus")
	}
	if o := codexOrigins.Read(cli.path); !o.CLI || o.Desktop {
		t.Fatalf("cli origin = %+v", o)
	}
	if o := codexOrigins.Read(sub.path); o.Parent != "app" || !o.Desktop {
		t.Fatalf("subagent origin = %+v", o)
	}
	if o := codexOrigins.Read(workSub.path); o.Parent != "work" || !o.Desktop {
		t.Fatalf("work subagent origin = %+v", o)
	}
}

func TestFileFollowsAMovedTranscript(t *testing.T) {
	n, home := testNode(t)
	id := "0e000000-0000-4000-8000-000000000001"
	a, b := filepath.Join(home, "a.jsonl"), filepath.Join(home, "b.jsonl")
	os.WriteFile(a, []byte(`{"type":"session_meta","payload":{}}`+"\n"), 0o600)
	n.paths[id] = a
	f, err := n.file(id)
	if err != nil {
		t.Fatal(err)
	}
	os.Rename(a, b)
	n.paths[id] = b
	if g, _ := n.file(id); g != f || g.Where() != b {
		t.Fatalf("still reading %s", f.Where())
	}
}

// A turn running in a thread the App owns stops from the phone in the owning window, as with the App's stop button.
func TestInterruptCodexDesktopStopsTheTurnInTheOwningWindow(t *testing.T) {
	home, bus := startFakeCodexBus(t, "thread-a")
	n := &Node{dir: t.TempDir()}
	if err := n.interruptCodexDesktop(context.Background(), codexSource{home: home, thread: "thread-a"}); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-bus.stops:
		if p["conversationId"] != "thread-a" || p["mode"] != "user-stop" {
			t.Fatalf("interrupt request = %v", p)
		}
	default:
		t.Fatal("no interrupt reached the owning window")
	}
}

// A thread no App window has loaded runs no turn there: refused, and not opened in the App to be stopped.
func TestInterruptCodexDesktopRefusesAThreadTheAppHasNotLoaded(t *testing.T) {
	home, bus := startFakeCodexBus(t, "thread-a")
	defer func(f func(string) error) { openCodexThread = f }(openCodexThread)
	openCodexThread = func(thread string) error { t.Errorf("opened %s in the App", thread); return nil }
	n := &Node{dir: t.TempDir()}
	err := n.interruptCodexDesktop(context.Background(), codexSource{home: home, thread: "thread-b"})
	if code, _ := refusalOf(t, err); code != "codex_read_only" {
		t.Fatalf("refusal = %s (%v)", code, err)
	}
	select {
	case p := <-bus.stops:
		t.Fatalf("interrupted %v", p)
	default:
	}
}

// session.interrupt for a chat of the App goes to the App, as a message does.
func TestInterruptCodexSendsAnAppChatsStopToTheApp(t *testing.T) {
	home, bus := startFakeCodexBus(t, appChat)
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte(`{"projectless-thread-ids":["`+appChat+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "rollout.jsonl")
	meta := `{"type":"session_meta","payload":{"id":"` + appChat + `","originator":"Codex Desktop","source":"vscode"}}` + "\n"
	if err := os.WriteFile(path, []byte(meta+`{"type":"event_msg","payload":{"type":"task_started"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := remoteTestNode(t)
	id := n.registerCodex(home, appChat, path)
	if err := n.interruptCodex(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-bus.stops:
		if p["conversationId"] != appChat {
			t.Fatalf("stopped %v", p["conversationId"])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no interrupt reached the App")
	}
}
