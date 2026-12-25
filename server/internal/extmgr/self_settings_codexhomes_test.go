package extmgr

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// codexHomesNode is a node that records the codex_homes_blocked of each node.configure it gets.
type codexHomesNode struct {
	mu   sync.Mutex
	sent [][]string
}

func (f *codexHomesNode) got() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

func connectCodexHomesNode(t *testing.T, h *Manager, id string) *codexHomesNode {
	t.Helper()
	f := &codexHomesNode{}
	m := newMachine(h, MachineConfig{ID: id, Name: id})
	h.byID[id] = m
	h.machines = append(h.machines, m)
	hubIn, nodeOut := io.Pipe()
	nodeIn, hubOut := io.Pipe()
	hubPeer, nodePeer := rpc.New("h", hubOut), rpc.New("n", nodeOut)
	nodePeer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var c map[string]json.RawMessage
		_ = json.Unmarshal(raw, &c)
		if method == "node.configure" && c["codex_homes_blocked"] != nil {
			var patterns []string
			_ = json.Unmarshal(c["codex_homes_blocked"], &patterns)
			f.mu.Lock()
			f.sent = append(f.sent, patterns)
			f.mu.Unlock()
		}
		return map[string]any{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = hubOut.Close(); _ = nodeOut.Close() })
	go func() { _ = hubPeer.Serve(ctx, hubIn) }()
	go func() { _ = nodePeer.Serve(ctx, nodeIn) }()
	m.mu.Lock()
	m.peer, m.online = hubPeer, true
	m.mu.Unlock()
	return f
}

// persona_settings agents.blocked_codex_homes keeps each computer's patterns and hands them to its node: at once when
// it is online, and with every new connection (Own), also before the extensions are loaded.
func TestBlockedCodexHomesSetting(t *testing.T) {
	h := newTestManager(t)
	h.store = newMemStore()
	node := connectCodexHomesNode(t, h, "box")
	h.byID["laptop"] = newMachine(h, MachineConfig{ID: "laptop", Name: "laptop"}) // offline
	h.machines = append(h.machines, h.byID["laptop"])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tool := func(args string) (string, error) {
		t.Helper()
		return h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(args))
	}
	own := func(machine string) string { return string(h.Own(ctx, machine)["codex_homes_blocked"]) }

	out, err := h.hubCall(ctx, extwire.HubSettingsList, nil)
	if raw, _ := json.Marshal(out); err != nil || !strings.Contains(string(raw), `"key":"agents.blocked_codex_homes"`) {
		t.Fatalf("list: %v %s", err, raw)
	}
	if got := own("box"); got != "[]" {
		t.Fatalf("a new connection is told %s before any block, want []", got)
	}

	out2, err := tool(`{"action":"add","key":"agents.blocked_codex_homes","value":{"machine":"box","pattern":" ~/.automation/*/ "}}`)
	if err != nil || !strings.Contains(out2, "Blocked ~/.automation/* on box.") {
		t.Fatalf("add: %q %v", out2, err)
	}
	if sent := node.got(); len(sent) != 1 || !slices.Equal(sent[0], []string{"~/.automation/*"}) {
		t.Fatalf("the online node was handed %v", sent)
	}
	if got := own("box"); got != `["~/.automation/*"]` {
		t.Fatalf("a new connection is told %s", got)
	}
	h.started = make(chan struct{}) // the extensions loading again: the patterns go all the same
	if got := own("box"); got != `["~/.automation/*"]` {
		t.Fatalf("while the extensions load a new connection is told %s", got)
	}
	if got, err := tool(`{"action":"get","key":"agents.blocked_codex_homes"}`); err != nil ||
		!strings.Contains(got, "box (box): blocked ~/.automation/*") || !strings.Contains(got, "laptop (laptop): blocked") {
		t.Fatalf("get: %q %v", got, err)
	}
	for _, bad := range []string{`"*"`, `"~"`, `"relative/dir"`, `"/*"`} {
		if _, err := tool(`{"action":"add","key":"agents.blocked_codex_homes","value":{"machine":"box","pattern":` + bad + `}}`); err == nil {
			t.Errorf("pattern %s was taken", bad)
		}
	}
	if got, err := tool(`{"action":"add","key":"agents.blocked_codex_homes","value":{"machine":"laptop","pattern":"*sidecar*"}}`); err != nil ||
		!strings.Contains(got, "applies when it connects") || own("laptop") != `["*sidecar*"]` {
		t.Fatalf("offline add: %q %v, then told %s", got, err, own("laptop"))
	}

	if got, err := tool(`{"action":"remove","key":"agents.blocked_codex_homes","id":"box:~/.automation/*"}`); err != nil || !strings.Contains(got, "Unblocked") {
		t.Fatalf("remove: %q %v", got, err)
	}
	if sent := node.got(); len(sent) != 2 || len(sent[1]) != 0 {
		t.Fatalf("the online node was not handed [] (null would keep its patterns): %v", sent)
	}
	if got := own("box"); got != "[]" {
		t.Fatalf("after remove a new connection is told %s", got)
	}
}
