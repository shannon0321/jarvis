package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// Moves holds each session's epoch, the number of times it moved between generations, and the moves under way. The
// host is the one writer of the epochs (path): a runner gives back the epoch a release or adoption was asked with,
// and an answer for another epoch is not applied. A call about a session waits while it moves (Wait), so its next
// message reaches the generation it moved to.
type Moves struct {
	path    string
	invalid bool // a damaged journal cannot establish ownership
	write   func(string, []byte, os.FileMode) error
	journal sync.Mutex // serializes disk snapshots, independent of admission
	mu      sync.Mutex
	epochs  map[string]epoch
	roles   bool // drain changes exclude move admission
	moving  map[string]chan struct{}
}

type epoch struct {
	Live bool      `json:"live,omitempty"`
	N    int64     `json:"n"`
	At   time.Time `json:"at"`
	// Pending survives a lost reply or a host exit at any phase.
	Pending *Pending      `json:"transfer,omitempty"`
	Legacy  *Pending      `json:"pending,omitempty"`
	Handoff *handoff      `json:"handoff,omitempty"`
	Wait    *adoptionWait `json:"adoption_wait,omitempty"`
}

// Pending keeps the source record until the handover is confirmed.
type Pending struct {
	// Epoch pins a live transfer to To. Zero is an offline or legacy record.
	SourceEpoch int64           `json:"source_epoch,omitempty"`
	Epoch       int64           `json:"epoch,omitempty"`
	To          int64           `json:"to,omitempty"`
	From        int64           `json:"from,omitempty"`
	Kind        string          `json:"kind"`
	Record      json.RawMessage `json:"record"`
	Offline     bool            `json:"offline,omitempty"`
	Before      *string         `json:"before,omitempty"`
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
	return m.update(func(rows map[string]epoch) bool {
		e := rows[id]
		if e.Wait != expected || sameWait(expected, next) {
			return false
		}
		e.Wait = next
		rows[id] = e
		return true
	})
}

func sameWait(a, b *adoptionWait) bool { return a == b || a != nil && b != nil && *a == *b }

// OpenRegistry imports the legacy file on first use. Pre-transaction
// hosts rewrite their entire file, so they must never open the new journal.
func OpenRegistry(dir string) *Moves {
	path := filepath.Join(dir, "session-ownership.json")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		m := Open(filepath.Join(dir, "session-epochs.json"))
		m.path = path
		return m
	}
	return Open(path)
}

// Open is the moves kept at path ("": not kept).
func Open(path string) *Moves {
	m := &Moves{path: path, write: managerconf.WriteFileAtomic, epochs: map[string]epoch{}, moving: map[string]chan struct{}{}}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &m.epochs); err != nil || m.epochs == nil {
			m.invalid = true
		}
		for id, e := range m.epochs {
			if e.Legacy != nil {
				e.Pending, e.Legacy = e.Legacy, nil
				m.epochs[id] = e
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		m.invalid = true
	}
	return m
}

// Epoch is session id's epoch now.
func (m *Moves) Epoch(id string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[id].N
}

// changeRoles reserves the role transition without holding a lock across
// runner calls. A pass that overlaps explicit input leaves the roles alone.
func (m *Moves) changeRoles(apply func()) bool {
	m.mu.Lock()
	if m.roles || len(m.moving) != 0 {
		m.mu.Unlock()
		return false
	}
	m.roles = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.roles = false; m.mu.Unlock() }()
	apply()
	return true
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
	if m.invalid || m.roles || m.moving[id] != nil || m.epochs[id].Pending != pending {
		return 0, false
	}
	m.moving[id] = make(chan struct{})
	return m.epochs[id].N, true
}

func (m *Moves) releaseBatch(entries []OfflineMove, source Conn, to int64) error {
	return m.update(func(rows map[string]epoch) bool {
		for _, e := range entries {
			next := rows[e.ID]
			next.Pending = &Pending{Kind: source.Kind, From: registration(source), To: to, Record: e.Record, Offline: true, Before: e.Before}
			rows[e.ID] = next
		}
		return true
	})
}

// storeLive persists each transition before it becomes observable. A
// failed write leaves the preceding phase authoritative on disk and in memory.
func (m *Moves) storeLive(id string, pending *Pending, commit bool) error {
	return m.persist(id, func(next *epoch) {
		next.Pending = pending
		if commit {
			next.assign(pending.Epoch, handoff{Kind: pending.Kind, From: pending.From, To: pending.To})
		}
	})
}

func (e *epoch) assign(n int64, pair handoff) {
	e.N, e.Live, e.At, e.Handoff, e.Wait = n, true, time.Now().UTC(), &pair, nil
}

func (m *Moves) persist(id string, change func(*epoch)) error {
	return m.update(func(rows map[string]epoch) bool {
		next := rows[id]
		change(&next)
		rows[id] = next
		return true
	})
}

// update serializes journal writers without holding the admission mutex
// during disk I/O. Only a successful atomic write publishes the next view.
func (m *Moves) update(change func(map[string]epoch) bool) error {
	m.journal.Lock()
	defer m.journal.Unlock()
	m.mu.Lock()
	snapshot := maps.Clone(m.epochs)
	m.mu.Unlock()
	if !change(snapshot) {
		return nil
	}
	if err := m.save(snapshot); err != nil {
		return err
	}
	m.mu.Lock()
	m.epochs = snapshot
	m.mu.Unlock()
	return nil
}

// reserve includes the durable owner check in the admission decision. A
// different inventory cannot substitute for an absent generation.
func (c *Coordinator) reserve(id string, source, target Conn) (int64, bool) {
	epoch, ok := c.Moves.Begin(id)
	if !ok {
		return 0, false
	}
	owner := c.Moves.Owner(id)
	if owner != 0 && owner != registration(source) && owner != registration(target) && (c.SourceGone == nil || !c.SourceGone(source.Kind, owner)) {
		c.Moves.End(id, false)
		return 0, false
	}
	return epoch, true
}

// Unfinished returns the durable transfer records to reconcile.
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
	defer func() { m.mu.Lock(); m.closeLocked(id); m.mu.Unlock() }()
	if !moved {
		return nil
	}
	return m.update(func(rows map[string]epoch) bool { advance(rows, id, to); return true })
}

// ApplyBatch advances confirmed epochs before releasing reservations.
// Changing records must start again at the source's current snapshot.
func (m *Moves) ApplyBatch(entries []OfflineMove, moved, renewed []string, waits map[string]*adoptionWait, to int64) error {
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, e := range entries {
			m.closeLocked(e.ID)
		}
	}()
	return m.update(func(rows map[string]epoch) bool {
		changed := false
		for id, wait := range waits {
			e := rows[id]
			if !sameWait(e.Wait, wait) {
				e.Wait = wait
				rows[id] = e
				changed = true
			}
		}
		for _, id := range renewed {
			e := rows[id]
			e.Pending, e.Wait = nil, nil
			rows[id] = e
		}
		for _, id := range moved {
			advance(rows, id, to)
		}
		return changed || len(renewed)+len(moved) > 0
	})
}

func (m *Moves) closeLocked(id string) {
	if done := m.moving[id]; done != nil {
		close(done)
		delete(m.moving, id)
	}
}

func advance(rows map[string]epoch, id string, to int64) {
	old := rows[id]
	next := epoch{N: old.N + 1, At: time.Now().UTC()}
	if p := old.Pending; p != nil && to != 0 {
		next.assign(next.N, handoff{Kind: p.Kind, From: p.From, To: to})
	}
	rows[id] = next
}

func (m *Moves) save(snapshot map[string]epoch) error {
	if m.path == "" {
		return nil
	}
	raw, err := json.Marshal(snapshot)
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
	return m.moving[id] != nil || m.epochs[id].Pending != nil
}

// Parked means no pass owns the unfinished transfer.
func (m *Moves) Parked(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.moving[id] == nil && m.epochs[id].Pending != nil
}

// ErrMoving: id still moved when the wait ran out.
var ErrMoving = errors.New("the session is moving to the current runner")

// Wait returns once id does not move (at most within).
func (m *Moves) Wait(ctx context.Context, id string, within time.Duration) error {
	m.mu.Lock()
	done := m.moving[id]
	m.mu.Unlock()
	if done == nil {
		if m.invalid || m.pending(id) != nil {
			return ErrMoving
		}
		return nil
	}
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-done:
		if m.Moving(id) {
			return ErrMoving
		}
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
	m.journal.Lock()
	defer m.journal.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.epochs[id]; !e.Live && e.Handoff != nil && e.Handoff.From == born.UnixNano() {
		e.Handoff = nil
		m.epochs[id] = e
	}
}

// Owner is the registration with the committed receipt, independent of
// connection order and inventory refreshes.
func (m *Moves) Owner(id string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.epochs[id]; e.Live {
		return e.Handoff.To
	}
	return 0
}

// Writer checks the durable receipt at dispatch, including for callers that
// captured a connection before the move started.
func (c *Coordinator) Writer(ctx context.Context, id string, r Runner) (int64, error) {
	conn := r.Conn()
	m := c.Moves
	m.mu.Lock()
	e := m.epochs[id]
	moving := m.invalid || m.moving[id] != nil || e.Pending != nil
	m.mu.Unlock()
	if moving {
		return 0, ErrMoving
	}
	if c.ListedOwner != nil {
		if owner := c.ListedOwner(id); owner != 0 && owner != registration(conn) {
			return 0, ErrMoving
		}
	}
	if h := e.Handoff; e.Live && h.To != registration(conn) {
		return c.restore(ctx, r, id, e)
	}
	return e.N, nil
}
