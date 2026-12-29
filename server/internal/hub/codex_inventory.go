package hub

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy/codexinventory"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type codexSaveEntry struct {
	mu      sync.Mutex // serializes PutSetting writes for this machine
	pending bool
	cfg     proto.CodexConfig
	gen     uint64
}

func codexInventoryKey(machine string) string { return "codex_inventory/" + machine }

// codexConfig reads the last accepted report, including a write still in flight
// or deferred by quiescence. Only the first handoff needs the persisted record.
func (m *Machine) codexConfig(ctx context.Context) *proto.CodexConfig {
	h := m.hub
	var kept proto.CodexConfig
	h.codexPendingMu.Lock()
	entry := h.codexPending[m.cfg.ID]
	if entry != nil {
		kept = entry.cfg
	}
	h.codexPendingMu.Unlock()
	if entry == nil && h.store != nil {
		if _, err := h.store.Setting(ctx, codexInventoryKey(m.cfg.ID), &kept); err != nil {
			h.logf("[%s] read Codex inventory: %v", m.cfg.ID, err)
			return nil
		}
	}
	m.mu.Lock()
	home, real := m.info.Home, m.info.HomeReal
	m.mu.Unlock()
	cfg := codexinventory.Configure(kept, proto.CodexConfig{
		Discovery: m.cfg.CodexDiscovery, Homes: m.cfg.CodexHomes, Servers: m.cfg.CodexServers,
	}, home, real)
	return &cfg
}

// handInventory publishes the handoff only after the record is ready, and
// only for the reported connection. A delayed devices.connected cannot replace
// a newer connection's acknowledgement.
func (m *Machine) handInventory(ctx context.Context, at time.Time, fields map[string]json.RawMessage) {
	cfg := m.codexConfig(ctx)
	if cfg == nil {
		return
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.managed && (!m.connected || !at.Equal(m.connectedAt)) {
		return
	}
	fields[codexinventory.Config] = raw
	m.hookedAt = at
}

const sessionInventoryEvent = codexinventory.Event

func (m *Machine) rememberCodexInventory(raw json.RawMessage) {
	h := m.hub
	if h.store == nil {
		return
	}
	m.mu.Lock()
	at, home, real := m.connectedAt, m.info.Home, m.info.HomeReal
	handed := !m.managed || m.connected && !at.IsZero() && m.hookedAt.Equal(at)
	m.mu.Unlock()
	if !handed {
		h.logf("[%s] Codex inventory from a connection the hub has not handed its own yet: not kept", m.cfg.ID)
		return
	}
	var cfg proto.CodexConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return
	}
	cfg = codexinventory.Report(cfg, home, real)

	// Pin admission to the connection that sent the report. The store write
	// itself is serialized separately and runs without the machine lock.
	m.mu.Lock()
	if !m.connectedAt.Equal(at) || m.managed && !m.connected {
		m.mu.Unlock()
		return
	}
	h.codexPendingMu.Lock()
	if h.codexPending == nil {
		h.codexPending = map[string]*codexSaveEntry{}
	}
	e := h.codexPending[m.cfg.ID]
	if e == nil {
		e = &codexSaveEntry{}
		h.codexPending[m.cfg.ID] = e
	}
	e.cfg = cfg
	e.pending = true
	e.gen++
	h.codexPendingMu.Unlock()
	m.mu.Unlock()
	h.flushCodexInventory(m.cfg.ID, e)
}

func (h *Hub) flushCodexInventory(mid string, e *codexSaveEntry) {
	if h.store == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for {
		h.codexPendingMu.Lock()
		if !e.pending {
			h.codexPendingMu.Unlock()
			return
		}
		cfg := e.cfg
		gen := e.gen
		e.pending = false
		h.codexPendingMu.Unlock()
		if !h.quiesce.beginOrDefer(func() {
			h.codexPendingMu.Lock()
			if e.gen == gen {
				e.pending = true
			}
			h.codexPendingMu.Unlock()
		}) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		// Updates come from this authenticated node, not public endpoint URLs. The node never reports credentials.
		if err := h.store.PutSetting(ctx, codexInventoryKey(mid), cfg); err != nil {
			h.logf("[%s] remember Codex inventory: %v", mid, err)
		}
		cancel()
		h.quiesce.end()
	}
}

func (h *Hub) resumeCodexInventory() {
	if h.store == nil {
		return
	}
	type item struct {
		mid string
		e   *codexSaveEntry
	}
	h.codexPendingMu.Lock()
	var todo []item
	for mid, e := range h.codexPending {
		if e.pending {
			todo = append(todo, item{mid: mid, e: e})
		}
	}
	h.codexPendingMu.Unlock()
	if len(todo) == 0 {
		return
	}
	h.nodeWorkers.Go(func() {
		for _, it := range todo {
			h.flushCodexInventory(it.mid, it.e)
		}
	})
}
