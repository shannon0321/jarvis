package runnergen

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// Moves holds each session's epoch, the number of times it moved between generations, and the moves under way. The
// host is the one writer of the epochs (path): a runner gives back the epoch a release or adoption was asked with,
// and an answer for another epoch is not applied. A call about a session waits while it moves (Wait), so its next
// message reaches the generation it moved to.
type Moves struct {
	path   string
	write  func(string, []byte, os.FileMode) error
	mu     sync.Mutex
	epochs map[string]epoch
	moving map[string]chan struct{}
}

type epoch struct {
	N  int64     `json:"n"`
	At time.Time `json:"at"`
	// Pending is a move cut between the release and the adoption (the host went away, or the new runner refused and
	// the old one could not take it back): the record a pass gives the current runner of its kind.
	Pending *Pending      `json:"pending,omitempty"`
	Handoff *handoff      `json:"handoff,omitempty"`
	Wait    *adoptionWait `json:"adoption_wait,omitempty"`
}

// Pending keeps the source record until the handover is confirmed.
type Pending struct {
	From    int64           `json:"from,omitempty"`
	Kind    string          `json:"kind"`
	Record  json.RawMessage `json:"record"`
	Offline bool            `json:"offline,omitempty"`
	Before  *string         `json:"before,omitempty"`
}

// An adoption refusal belongs to the released epoch. Keep it across host
// reconnects, alongside the record that only a successful adoption can retire.
type adoptionWait struct {
	Pair                 handoff
	Manual               bool
	Listed, SourceListed bool
}

func (m *Moves) waitForAdoption(id string) *adoptionWait {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[id].Wait
}

// Wait snapshots are immutable. A concurrent explicit move invalidates a
// background observation of the prior wait, even before its epoch advances.
func (m *Moves) setAdoptionWait(id string, expected, next *adoptionWait) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.epochs[id]
	if e.Wait != expected || sameWait(expected, next) {
		return nil
	}
	e.Wait = next
	m.epochs[id] = e
	return m.saveLocked()
}

func sameWait(a, b *adoptionWait) bool { return a == b || a != nil && b != nil && *a == *b }

// KeepEpochs bounds how many sessions' epochs are kept: the least recently moved go first.
const KeepEpochs = 4096

// Open is the moves kept at path ("": not kept).
func Open(path string) *Moves {
	m := &Moves{path: path, write: managerconf.WriteFileAtomic, epochs: map[string]epoch{}, moving: map[string]chan struct{}{}}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &m.epochs)
	}
	return m
}

// Epoch is session id's epoch now.
func (m *Moves) Epoch(id string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[id].N
}

// Begin starts moving id at its epoch; false while it already moves.
func (m *Moves) Begin(id string) (int64, bool) { return m.begin(id, nil) }

func (m *Moves) pending(id string) *Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[id].Pending
}

func (m *Moves) begin(id string, pending *Pending) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.moving[id] != nil || m.epochs[id].Pending != pending {
		return 0, false
	}
	m.moving[id] = make(chan struct{})
	return m.epochs[id].N, true
}

// Released keeps the record of id, which its runner let go, until a runner adopts it (End) or it goes back (Back).
func (m *Moves) Released(id, kind string, record json.RawMessage, from int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releasedLocked(id, &Pending{Kind: kind, Record: record, From: from})
	return m.saveLocked()
}

func (m *Moves) releasedLocked(id string, p *Pending) {
	e := m.epochs[id]
	e.Pending = p
	e.Handoff = nil
	m.epochs[id] = e
}

func (m *Moves) releaseBatch(entries []OfflineMove, source Conn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := make(map[string]epoch, len(entries))
	for _, e := range entries {
		before[e.ID] = m.epochs[e.ID]
		m.releasedLocked(e.ID, &Pending{Kind: source.Kind, Record: e.Record, From: registration(source), Offline: true, Before: e.Before})
	}
	if err := m.saveLocked(); err != nil {
		for id, e := range before {
			if e == (epoch{}) {
				delete(m.epochs, id)
			} else {
				m.epochs[id] = e
			}
		}
		return err
	}
	return nil
}

// Back forgets id's pending record: the runner it left took it back.
func (m *Moves) Back(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.epochs[id]
	if !ok || e.Pending == nil {
		return nil
	}
	e.Pending = nil
	m.epochs[id] = e
	return m.saveLocked()
}

// Unfinished are the moves cut after their release (Released), by session.
func (m *Moves) Unfinished() map[string]*Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]*Pending{}
	for id, e := range m.epochs {
		if e.Pending != nil {
			out[id] = e.Pending
		}
	}
	return out
}

// End ends id's move; moved: it reached the other generation, at the next epoch, and its pending record is done.
func (m *Moves) End(id string, moved bool) error { return m.end(id, moved, 0) }

func (m *Moves) end(id string, moved bool, to int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeLocked(id)
	if !moved {
		return nil
	}
	m.advanceLocked(id, to, time.Now().UTC())
	m.pruneLocked()
	return m.saveLocked()
}

// ApplyBatch advances the confirmed epochs and releases every reservation.
// A changed source can start a fresh handover from its current record.
func (m *Moves) ApplyBatch(entries []OfflineMove, moved, renewed []string, waits map[string]*adoptionWait, to int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range entries {
		m.closeLocked(e.ID)
	}
	changed := false
	for id, wait := range waits {
		e := m.epochs[id]
		if !sameWait(e.Wait, wait) {
			e.Wait = wait
			m.epochs[id] = e
			changed = true
		}
	}
	for _, id := range renewed {
		e := m.epochs[id]
		e.Pending, e.Wait = nil, nil
		m.epochs[id] = e
	}
	if len(moved) == 0 && len(renewed) == 0 && !changed {
		return nil
	}
	now := time.Now().UTC()
	for _, id := range moved {
		m.advanceLocked(id, to, now)
	}
	m.pruneLocked()
	return m.saveLocked()
}

func (m *Moves) closeLocked(id string) {
	if done := m.moving[id]; done != nil {
		close(done)
		delete(m.moving, id)
	}
}

func (m *Moves) advanceLocked(id string, to int64, at time.Time) {
	old := m.epochs[id]
	next := epoch{N: old.N + 1, At: at}
	if p := old.Pending; p != nil && p.From != 0 && to != 0 && p.From != to {
		next.Handoff = &handoff{Kind: p.Kind, From: p.From, To: to}
	}
	m.epochs[id] = next
}

func (m *Moves) pruneLocked() {
	if len(m.epochs) > KeepEpochs {
		ids := make([]string, 0, len(m.epochs))
		for k, e := range m.epochs {
			if e.Pending == nil && m.moving[k] == nil {
				ids = append(ids, k)
			}
		}
		slices.SortFunc(ids, func(a, b string) int { return cmp.Or(m.epochs[a].At.Compare(m.epochs[b].At), cmp.Compare(a, b)) })
		for _, k := range ids[:max(0, len(ids)-KeepEpochs*3/4)] {
			delete(m.epochs, k)
		}
	}
}

func (m *Moves) saveLocked() error {
	if m.path == "" {
		return nil
	}
	raw, err := json.Marshal(m.epochs)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(m.path), 0o700)
	}
	if err == nil {
		err = m.write(m.path, raw, 0o600)
	}
	return err
}

// Busy reports a move under way: a host about to be replaced waits for it (reload.HostWork).
func (m *Moves) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.moving) > 0
}

// Moving reports whether session id is currently mid-handover between two runner generations.
func (m *Moves) Moving(id string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.moving[id] != nil
}

// ErrMoving: id still moved when the wait ran out.
var ErrMoving = errors.New("the session is moving to the current runner")

// Wait returns once id does not move (at most within).
func (m *Moves) Wait(ctx context.Context, id string, within time.Duration) error {
	m.mu.Lock()
	done := m.moving[id]
	m.mu.Unlock()
	if done == nil {
		return nil
	}
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return ErrMoving
	}
}

// The registration timestamp survives a host reconnect. A connection serial does not.
// This receipt belongs only to the current epoch and is replaced on the next release.
type handoff struct {
	Kind     string
	From, To int64
}

func registration(c Conn) int64 {
	if c.Born.IsZero() {
		return 0
	}
	return c.Born.UnixNano()
}

func (m *Moves) confirmed(id string, pair handoff) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.epochs[id].Handoff
	return h != nil && *h == pair
}

// An observed turn on the predecessor makes its next quiet row new work.
func (m *Moves) active(id string, born time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.epochs[id]; e.Handoff != nil && e.Handoff.From == born.UnixNano() {
		e.Handoff = nil
		m.epochs[id] = e
	}
}
