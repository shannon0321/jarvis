package hub

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCodexHTTPUnknownDeliverySurvivesReconnect(t *testing.T) {
	h := newTestHub(t)
	h.store = newSentStore()
	var sends atomic.Int32
	pipeNode(t, h, "box", func(context.Context) error {
		sends.Add(1)
		return &rpc.Error{Code: "delivery_unknown", Message: "synthetic lost response", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	})
	m := h.byID["box"]
	m.mu.Lock()
	m.sessions = []proto.Session{{SessionID: "s1", SourceKind: "codex_app_server", Capabilities: &proto.SessionCapabilities{Send: true}}}
	m.mu.Unlock()
	body := `{"text":"合成请求","client_msg_id":"codex-message"}`
	for range 2 {
		code, _ := call(t, h.routes(), "POST", sendPath, h.cfg.Token, body)
		if code == 200 {
			t.Fatal("unknown send reported delivered")
		}
	}
	// A new hub has no in-memory flight; the persisted operation still prevents a second send.
	h.sends = sendLog{}
	code, _ := call(t, h.routes(), "POST", sendPath, h.cfg.Token, body)
	if code == 200 || sends.Load() != 1 {
		t.Fatalf("after reconnect: code %d sends %d", code, sends.Load())
	}
}

func TestCodexHTTPRequiresDurableOperation(t *testing.T) {
	h := newTestHub(t)
	h.store = nil
	var sends atomic.Int32
	pipeNode(t, h, "box", func(context.Context) error { sends.Add(1); return nil })
	m := h.byID["box"]
	m.mu.Lock()
	m.sessions = []proto.Session{{SessionID: "s1", SourceKind: "codex_app_server"}}
	m.mu.Unlock()
	for _, body := range []string{`{"text":"synthetic"}`, `{"text":"synthetic","client_msg_id":"one"}`} {
		code, _ := call(t, h.routes(), "POST", sendPath, h.cfg.Token, body)
		if code == 200 {
			t.Fatal("unguarded send accepted")
		}
	}
	if sends.Load() != 0 {
		t.Fatal("sent without deduplication guard")
	}
}

func TestCodexInventoryRememberedOutsideNodeSessions(t *testing.T) {
	h := newTestHub(t)
	h.store = &settingsStore{vals: map[string][]byte{}}
	m := newMachine(h, MachineConfig{ID: "box", CodexHomes: []string{t.TempDir()}})
	cfg := proto.CodexConfig{LegacyHome: t.TempDir(), Homes: []string{t.TempDir()}, Joined: map[string]string{"c0de-11111111222222223333333344444444": "one"}}
	raw, _ := json.Marshal(cfg)
	m.rememberCodexInventory(raw)
	restored := m.codexConfig(context.Background())
	if restored.LegacyHome != cfg.LegacyHome || len(restored.Homes) != 2 || len(restored.Joined) != 1 {
		t.Fatalf("inventory not retained: %+v", restored)
	}
}

// A home the hub remembered before the user blocked it (an automation's CODEX_HOME, found from its processes) came
// back from the kept inventory on every connection: the hub merged it in, handed it to the node, and it never went
// away. Once the node reports the patterns it holds to, the hub keeps none of it and hands none of it, nor its
// app-servers, also while hub.json still lists the home and when a report racing the patterns still names it; nothing
// has to clear the store by hand.
func TestBlockedCodexHomeLeavesTheKeptInventory(t *testing.T) {
	h := newTestHub(t)
	store := &settingsStore{vals: map[string][]byte{}}
	h.store = store
	own, bot := "/home/u/.codex", "/home/u/.automation/bot/.codex"
	m := newMachine(h, MachineConfig{ID: "box", CodexHomes: []string{bot}})
	ctx := context.Background()
	before, _ := json.Marshal(proto.CodexConfig{LegacyHome: own, Homes: []string{own, bot},
		Servers: []proto.CodexServer{{ID: "bot", Home: bot, Endpoint: "ws://127.0.0.1:9"}, {ID: "own", Home: own, Endpoint: "unix:///run/codex.sock"}}})
	m.rememberCodexInventory(before)
	if got := m.codexConfig(ctx); len(got.Homes) != 2 || len(got.Servers) != 2 {
		t.Fatalf("fixture: %+v", got)
	}

	m.rememberCodexInventory(json.RawMessage(`{"blocked_homes":["/home/u/.automation/*"],"legacy_home":"/home/u/.codex",
		"homes":["/home/u/.codex","/home/u/.automation/bot/.codex"],
		"servers":[{"id":"bot","home":"/home/u/.automation/bot/.codex","endpoint":"ws://127.0.0.1:9"},
			{"id":"own","home":"/home/u/.codex","endpoint":"unix:///run/codex.sock"}]}`))
	check := func(what string, c proto.CodexConfig) {
		t.Helper()
		if len(c.Homes) != 1 || c.Homes[0] != own || len(c.Servers) != 1 || c.Servers[0].ID != "own" {
			t.Fatalf("%s: homes %v, servers %v; want only %s and its app-server", what, c.Homes, c.Servers, own)
		}
	}
	check("handed to a new connection", *m.codexConfig(ctx))
	var kept proto.CodexConfig
	if ok, err := store.Setting(ctx, codexInventoryKey("box"), &kept); !ok || err != nil {
		t.Fatalf("nothing kept: %v", err)
	}
	check("kept", kept)
}

// The node's report after the user unblocked a home while it was away names no patterns: the hub keeps none, and
// hands the home again.
func TestUnblockedCodexHomeComesBackWithTheNodesReport(t *testing.T) {
	h := newTestHub(t)
	store := &settingsStore{vals: map[string][]byte{}}
	h.store = store
	m := newMachine(h, MachineConfig{ID: "box", CodexHomes: []string{"/home/u/.automation/bot/.codex"}})
	ctx := context.Background()
	m.rememberCodexInventory(json.RawMessage(`{"blocked_homes":["/home/u/.automation/*"],"homes":["/home/u/.codex"]}`))
	if got := m.codexConfig(ctx); len(got.Homes) != 1 {
		t.Fatalf("fixture: %+v", got)
	}
	m.rememberCodexInventory(json.RawMessage(`{"homes":["/home/u/.codex"]}`))
	var kept map[string]any
	if ok, err := store.Setting(ctx, codexInventoryKey("box"), &kept); !ok || err != nil || kept["blocked_homes"] != nil {
		t.Fatalf("kept %v (%v): the old patterns stay", kept, err)
	}
	if got := m.codexConfig(ctx); len(got.Homes) != 2 {
		t.Fatalf("the unblocked home is not handed again: %v", got.Homes)
	}
}
