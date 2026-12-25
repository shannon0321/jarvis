// Package execution governs admission after a session repeats an unchanged observation.
package execution

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

const (
	SoftLimit  = 4
	HardLimit  = 8
	MaxLimit   = 64
	window     = 3 * time.Minute
	maxPending = 64
)

type Key struct{ Machine, Session string }

type Decision uint8

const (
	NoAction Decision = iota
	Warn
	Pause
)

type call struct {
	tool  string
	input [32]byte
}

type observation struct {
	call
	output [32]byte
	failed bool
}

type state struct {
	history string
	seq     int
	at      time.Time
	last    observation
	hits    []time.Time
	warned  bool
	pending map[string]call
}

type Domain struct {
	mu       sync.Mutex
	sessions map[Key]*state
	watches  map[Key]bool
	now      func() time.Time
}

func New(now func() time.Time) *Domain {
	return &Domain{sessions: make(map[Key]*state), watches: make(map[Key]bool), now: now}
}

// Observe returns a control decision only for new, complete tool call/result pairs.
// It uses canonical tool kinds and never stores command text or tool output.
func (d *Domain) Observe(key Key, history string, items []proto.Item, limit int) (Decision, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	st := d.sessions[key]
	if st == nil || history != "" && st.history != history || now.Sub(st.at) > window {
		for id, previous := range d.sessions {
			if now.Sub(previous.at) > window {
				delete(d.sessions, id)
			}
		}
		st = &state{history: history, seq: -1, pending: make(map[string]call)}
		d.sessions[key] = st
	}
	st.at = now
	progress := false
	for _, item := range items {
		if item.Seq <= st.seq || item.TS.IsZero() || now.Sub(item.TS) > window {
			continue
		}
		st.seq = item.Seq
		switch item.Kind {
		case proto.KindToolUse:
			if len(st.pending) >= maxPending {
				clear(st.pending)
				st.clearStreak()
			}
			if observationTool(item) && item.ToolUseID != "" {
				st.pending[item.ToolUseID] = call{tool: turnmodel.NameOf(item.ToolName), input: fingerprint(item.ToolInput)}
			} else {
				st.clearStreak()
			}
		case proto.KindToolResult:
			c, found := st.pending[item.ToolUseID]
			delete(st.pending, item.ToolUseID)
			if !found || item.FullSize > 0 || item.Stored != nil || item.Outcome != nil && (item.Outcome.Persisted != nil ||
				item.Outcome.Status == proto.OutcomeBackground || item.Outcome.Status == proto.OutcomeInterrupted ||
				item.Outcome.Status == proto.OutcomeTimedOut) {
				st.clearStreak()
				continue
			}
			next := observation{call: c, output: sha256.Sum256([]byte(item.Text)), failed: item.IsError}
			if st.last != next {
				st.last = next
				st.clearStreak()
			}
			st.hits = slices.DeleteFunc(st.hits, func(at time.Time) bool { return item.TS.Sub(at) > window })
			if len(st.hits) < MaxLimit {
				st.hits = append(st.hits, item.TS)
			}
			progress = true

		case proto.KindText:
			if ownerInput(item) {
				clear(st.pending)
				st.clearStreak()
			}
		}
	}
	count := len(st.hits)
	if progress && count >= limit {
		return Pause, count
	}
	if progress && count >= SoftLimit && !st.warned {
		st.warned = true
		return Warn, count
	}
	return NoAction, count
}

func (st *state) clearStreak() {
	st.hits = st.hits[:0]
	st.warned = false
}

// Reset starts a fresh allowance while retaining the cursor against replay.
func (d *Domain) Reset(key Key) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.sessions[key]; st != nil {
		clear(st.pending)
		st.clearStreak()
	}
}

func fingerprint(raw json.RawMessage) [32]byte {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) == nil {
		if normalized, err := json.Marshal(value); err == nil {
			return sha256.Sum256(normalized)
		}
	}
	return sha256.Sum256(raw)
}

func ownerInput(item proto.Item) bool {
	return item.Role == "user" && prompts.TranscriptInjection(item) == nil && prompts.ItemSource(item) == nil
}

func observationTool(item proto.Item) bool {
	switch turnmodel.ToolKind(item) {
	case proto.ToolKindRead, proto.ToolKindSearch, proto.ToolKindFetch, proto.ToolKindWebSearch:
		return true
	}
	name := strings.ToLower(item.ToolName)
	short := name
	if i := strings.LastIndex(name, "__"); i >= 0 {
		short = name[i+2:]
	}
	return short == "watch_list" || short == "lease_list" || short == "todo_get" || short == "a2a_sessions" ||
		turnmodel.IsObservationTool(name, item.ToolInput)
}

// SyncWatches reconciles one machine's control subscriptions. It is called by
// the same ordered event queue that feeds Observe.
func (d *Domain) SyncWatches(machine string, sessions []proto.Session, active func(string) bool, watch func(Key, bool)) {
	d.mu.Lock()
	desired := make(map[string]bool)
	for _, row := range sessions {
		if !row.Archived && row.ReadOnlyReason == "" && active(row.SessionID) {
			desired[row.SessionID] = true
		}
	}
	var changed []Key
	for key := range d.watches {
		if key.Machine == machine && !desired[key.Session] {
			changed = append(changed, key)
			delete(d.watches, key)
			delete(d.sessions, key)
		}
	}
	for id := range desired {
		key := Key{machine, id}
		if !d.watches[key] {
			changed = append(changed, key)
			d.watches[key] = true
		}
	}
	d.mu.Unlock()
	for _, key := range changed {
		watch(key, desired[key.Session])
	}
}

func (d *Domain) Watching(key Key) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.watches[key]
}
