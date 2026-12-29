package hub

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCodexInventoryLegacyHandoff(t *testing.T) {
	const thread = "c0de-11111111222222223333333344444444"
	ctx := context.Background()
	h := newTestHub(t)
	h.store = &settingsStore{vals: map[string][]byte{codexInventoryKey("box"): []byte(`{
 "discovery":true,"legacy_home":"/data/me/.codex","blocked_homes":["/data/me/bots/*"],
 "homes":["/data/me/retired","/data/me/bots/old"],
 "servers":[{"id":"one","home":"/data/me/retired","endpoint":"unix:///one"},
 {"id":"one","home":"/data/me/retired","endpoint":"unix:///two"}],
 "joined":{"c0de-11111111222222223333333344444444":"one"}}`)}}
	active := proto.CodexServer{ID: "one", Home: "/data/me/work", Endpoint: "unix:///current"}
	m := newMachine(h, MachineConfig{ID: "box", CodexDiscovery: proto.Bool(false),
		CodexHomes:   []string{"~/bots/configured", "/home/me/bots/another"},
		CodexServers: []proto.CodexServer{{ID: "bot", Home: "~/bots/configured", Endpoint: "unix:///hidden"}, active}})
	m.info.Home, m.info.HomeReal = "/home/me", "/data/me"
	var handed proto.CodexConfig
	reply := h.machineConnected(ctx, m, time.Unix(1, 0))
	if err := json.Unmarshal(reply.Configure["codex"], &handed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(handed.Homes, []string{"/data/me/retired"}) || !slices.Equal(handed.Servers, []proto.CodexServer{active}) || handed.UsageHomes == nil || !slices.Equal(*handed.UsageHomes, []string{active.Home}) {
		t.Errorf("node.configure exposed a blocked or superseded input: %s", reply.Configure["codex"])
	}
	registry := proto.CodexConfig{Servers: []proto.CodexServer{{ID: "one", Home: "/data/me/local", Endpoint: "unix:///local"}}}
	codex.MergeInventory(&registry, handed, "/data/me", "/data/me/.codex", false)
	if registry.Discovery == nil || *registry.Discovery || !slices.Equal(registry.Servers, []proto.CodexServer{active}) || registry.Joined[thread] != "one" {
		t.Errorf("configured server did not win at node: %+v", registry)
	}
}

func TestCodexInventoryReconnectDuringDeferredWrite(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	h.store = &settingsStore{vals: map[string][]byte{}}
	at := time.Unix(1, 0)
	m := newMachine(h, MachineConfig{ID: "box"})
	m.managed, m.connected, m.connectedAt = true, true, at
	h.machineConnected(ctx, m, at)
	m.onEvent("codex.inventory", json.RawMessage(`{"homes":["/srv/bots/old"]}`))
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	m.onEvent("codex.inventory", json.RawMessage(`{"blocked_homes":["/srv/bots/*"],"joined":{"c0de-11111111222222223333333344444444":"one"}}`))
	m.connectedAt = at.Add(time.Minute)
	m.onEvent("codex.inventory", json.RawMessage(`{}`))
	reply := h.machineConnected(ctx, m, m.connectedAt)
	var next proto.CodexConfig
	if err := json.Unmarshal(reply.Configure["codex"], &next); err != nil {
		t.Fatal(err)
	}
	if len(next.Homes) != 0 || next.Joined["c0de-11111111222222223333333344444444"] != "one" {
		t.Errorf("stale handoff: %s", reply.Configure["codex"])
	}
	if stale := h.machineConnected(ctx, m, at); stale.Configure["codex"] != nil {
		t.Error("late connection received the current inventory")
	}
	m.onEvent("codex.inventory", json.RawMessage(`{"legacy_home":"/new","joined":{"c0de-11111111222222223333333344444444":"one"}}`))
	h.quiesce.resume()
	h.resumeCodexInventory()
	h.nodeWorkers.Wait()
	var got proto.CodexConfig
	if ok, err := h.store.Setting(ctx, codexInventoryKey("box"), &got); err != nil || !ok || got.LegacyHome != "/new" || got.Joined["c0de-11111111222222223333333344444444"] != "one" {
		t.Errorf("late handshake displaced newer generation: %+v %v", got, err)
	}
}

type inventoryReadStore struct {
	*settingsStore
	beforeRead func()
}

func (s *inventoryReadStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == codexInventoryKey("box") {
		s.beforeRead()
	}
	return s.settingsStore.Setting(ctx, key, out)
}

func TestCodexInventoryReportWhileLoading(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	m := newMachine(h, MachineConfig{ID: "box"})
	m.managed, m.connected, m.connectedAt = true, true, time.Unix(1, 0)
	h.store = &inventoryReadStore{
		settingsStore: &settingsStore{vals: map[string][]byte{codexInventoryKey("box"): []byte(`{"joined":{"aaaaaaaa":"one"}}`)}},
		beforeRead:    func() { m.onEvent("codex.inventory", json.RawMessage(`{}`)) },
	}
	var got proto.CodexConfig
	raw := h.machineConnected(ctx, m, m.connectedAt).Configure["codex"]
	if err := json.Unmarshal(raw, &got); err != nil || got.Joined["aaaaaaaa"] != "one" {
		t.Errorf("empty before handoff replaced saved thread: %s %v", raw, err)
	}
}

func TestCodexInventoryUnreadableRecordIsNotEmpty(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	m := newMachine(h, MachineConfig{ID: "box", CodexHomes: []string{"/blocked"}})
	m.managed, m.connected, m.connectedAt = true, true, time.Unix(1, 0)
	h.store = &settingsStore{vals: map[string][]byte{codexInventoryKey("box"): []byte(`{`)}}
	if raw := h.machineConnected(ctx, m, m.connectedAt).Configure["codex"]; raw != nil {
		t.Errorf("unreadable policy handed out as %s", raw)
	}
	m.onEvent("codex.inventory", json.RawMessage(`{}`))
	if h.store.(*settingsStore).puts != 0 {
		t.Error("an unconfigured node replaced unreadable inventory")
	}
}

func TestCodexInventoryBlockedWinnerAcrossIngress(t *testing.T) {
	ctx := context.Background()
	event := json.RawMessage(`{"blocked_homes":["/blocked"],"servers":[
 {"id":"one","home":"/allowed","endpoint":"unix:///superseded"},
 {"id":"one","home":"/blocked","endpoint":"unix:///hidden"}]}`)
	h := newTestHub(t)
	h.store = &settingsStore{vals: map[string][]byte{}}
	m := newMachine(h, MachineConfig{ID: "box"})
	m.onEvent("codex.inventory", event)
	var saved proto.CodexConfig
	if ok, err := h.store.Setting(ctx, codexInventoryKey("box"), &saved); err != nil || !ok || len(saved.Servers) != 0 {
		t.Errorf("event restored a superseded server: %v %v", saved.Servers, err)
	}
	var cfg proto.CodexConfig
	if err := json.Unmarshal(event, &cfg); err != nil {
		t.Fatal(err)
	}
	registry := proto.CodexConfig{BlockedHomes: cfg.BlockedHomes}
	codex.MergeInventory(&registry, cfg, "/home/me", "/home/me/.codex", false)
	if len(registry.Servers) != 0 {
		t.Errorf("node restored a superseded server: %v", registry.Servers)
	}
}
