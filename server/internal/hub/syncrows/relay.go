package syncrows

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

// Stream numbers the hub's messages to the apps and sends them.
type Stream interface {
	// Publish gives the message the stream's next number, runs commit with it and sends the message, its event_seq
	// before rest, to every app that gets rows. All of it happens under the lock an app's hello is made under, so an app
	// has either the frame or a hello that counts it.
	Publish(frame proto.RowsFrame, rest []byte, commit func(seq int64))
	// SendSession sends the apps that get rows and follow session its complete row.
	SendSession(machine, session string, row json.RawMessage)
}

// Sessions reads the hub's index of session rows.
type Sessions interface {
	// Inventory is machine's rows, and whether the index has a list of machine's at all.
	Inventory(machine string) (items []sessionlist.Item, listed bool)
	// Followed are machine's sessions that an app getting rows follows.
	Followed(machine string) []string
}

// Clock is time as the relay reads it.
type Clock interface {
	Now() time.Time
	// AfterFunc runs f in its own goroutine after d.
	AfterFunc(d time.Duration, f func())
}

type wallClock struct{}

func (wallClock) Now() time.Time                      { return time.Now() }
func (wallClock) AfterFunc(d time.Duration, f func()) { time.AfterFunc(d, f) }

// Dependencies are what the hub gives the relay.
type Dependencies struct {
	Stream   Stream
	Sessions Sessions
	Clock    Clock  // nil: the wall clock
	Limits   Limits // zero: DefaultLimits
	// SessionRows is how many session rows of all computers together are pushed; over it the apps page through the
	// lists as before. Zero: DefaultSessionRows.
	SessionRows int
	Logf        func(format string, args ...any)
}

// DefaultSessionRows keeps a first read of every row under about a megabyte compressed.
const DefaultSessionRows = 5000

// Relay takes the owners' rows, keeps the newest of each and sends the apps what changed.
type Relay struct {
	deps  Dependencies
	table *Table
	// write is held from working a change out to its last frame: one writer, so each frame's base is the digest before it.
	write sync.Mutex

	// mu guards the rest. It is taken under the stream's lock (Publish's commit), so it is never held around Publish.
	mu      sync.Mutex
	parts   map[Key]*assembly
	refused map[Key]bool // sets over the limits
	older   []string     // connected managers that send no rows
	paged   bool         // more sessions than SessionRows
	legacy  []string     // the kinds last told
	feeds   map[string]*feed
}

// assembly is a whole set coming in parts.
type assembly struct {
	next  int
	bytes int
	rows  []proto.Row
}

// New makes a relay with an empty table.
func New(d Dependencies) *Relay {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Limits == (Limits{}) {
		d.Limits = DefaultLimits
	}
	if d.SessionRows == 0 {
		d.SessionRows = DefaultSessionRows
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	return &Relay{deps: d, table: newTable(d.Limits), parts: map[Key]*assembly{}, refused: map[Key]bool{}, feeds: map[string]*feed{}}
}

// ErrBadRows: a report that names no kind of a manager's, or a row without an id or an object.
var ErrBadRows = errors.New("syncrows: malformed rows")

const maxID = 512

func checkRows(p assistantwire.RowsPut) error {
	if !slices.Contains(assistantwire.RowsKinds, p.Kind) {
		return fmt.Errorf("%w: kind %.64q", ErrBadRows, p.Kind)
	}
	for _, r := range p.Rows {
		if r.ID == "" || len(r.ID) > maxID || len(r.Row) == 0 || r.Row[0] != '{' {
			return fmt.Errorf("%w: a row of %s", ErrBadRows, p.Kind)
		}
	}
	return nil
}

// Put takes a manager's report of one of its sets (assistantwire.MethodRowsPut).
func (r *Relay) Put(owner string, p assistantwire.RowsPut) (assistantwire.RowsPutResult, error) {
	var out assistantwire.RowsPutResult
	if err := checkRows(p); err != nil {
		return out, err
	}
	key := Key{p.Kind, owner}
	rows := p.Rows
	if p.Full {
		whole, state := r.assemble(key, p)
		switch state {
		case partMissing:
			out.NeedFull = true
			return out, nil
		case partTooLarge:
			return r.refuse(key), nil
		case partMore:
			return out, nil
		}
		rows = whole
	}
	r.write.Lock()
	defer r.write.Unlock()
	if !p.Full {
		if have, ok := r.table.digest(key); !ok || have != p.Base {
			out.NeedFull = true
			return out, nil
		}
	}
	steps, err := r.table.prepare(key, p.Full, rows, p.Gone)
	if err != nil {
		return r.refuseLocked(key), nil
	}
	r.accepted(key)
	r.send(steps)
	out.Digest, _ = r.table.digest(key)
	return out, nil
}

// accepted: the set is within the limits. The apps hear that its kind is pushed before they hear that the set is
// ready. write is held.
func (r *Relay) accepted(key Key) {
	r.mu.Lock()
	delete(r.refused, key)
	r.mu.Unlock()
	r.tellLegacy()
}

type partState int

const (
	partWhole partState = iota
	partMore
	partMissing
	partTooLarge
)

func (r *Relay) assemble(key Key, p assistantwire.RowsPut) ([]proto.Row, partState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.parts[key]
	if p.Part == 0 {
		a = &assembly{}
		r.parts[key] = a
	}
	if a == nil || a.next != p.Part {
		delete(r.parts, key)
		return nil, partMissing
	}
	a.next++
	a.rows = append(a.rows, p.Rows...)
	for _, row := range p.Rows {
		a.bytes += len(row.ID) + len(row.Row)
	}
	if len(a.rows) > r.deps.Limits.SetRows || a.bytes > r.deps.Limits.SetBytes {
		delete(r.parts, key)
		return nil, partTooLarge
	}
	if p.More {
		return nil, partMore
	}
	delete(r.parts, key)
	return a.rows, partWhole
}

func (r *Relay) refuse(key Key) assistantwire.RowsPutResult {
	r.write.Lock()
	defer r.write.Unlock()
	return r.refuseLocked(key)
}

// refuseLocked lets go of a set that is over the limits: the apps read its kind the old way.
func (r *Relay) refuseLocked(key Key) assistantwire.RowsPutResult {
	r.mu.Lock()
	said := r.refused[key]
	r.refused[key] = true
	r.mu.Unlock()
	if !said {
		r.deps.Logf("rows: %s/%s is more than is kept: the apps read it the old way", key.Kind, key.Scope)
	}
	r.tellLegacy()
	r.dropLocked(key)
	return assistantwire.RowsPutResult{Refused: true}
}

// Managers says which connected managers cannot send rows. Their kinds are read the old way, every manager's: a list
// merges them all.
func (r *Relay) Managers(older []string) {
	r.write.Lock()
	defer r.write.Unlock()
	r.mu.Lock()
	r.older = slices.Clone(older)
	r.mu.Unlock()
	r.tellLegacy()
	for _, id := range older {
		r.dropScopeLocked(id)
	}
}

// Forget drops what a manager had: it is no longer one of the hub's.
func (r *Relay) Forget(owner string) {
	r.write.Lock()
	defer r.write.Unlock()
	r.mu.Lock()
	r.older = slices.DeleteFunc(r.older, func(id string) bool { return id == owner })
	for key := range r.refused {
		if key.Scope == owner {
			delete(r.refused, key)
		}
	}
	for key := range r.parts {
		if key.Scope == owner {
			delete(r.parts, key)
		}
	}
	r.mu.Unlock()
	r.tellLegacy()
	r.dropScopeLocked(owner)
}

func (r *Relay) dropScopeLocked(owner string) {
	for _, kind := range assistantwire.RowsKinds {
		r.dropLocked(Key{kind, owner})
	}
}

func (r *Relay) dropLocked(key Key) {
	if _, ok := r.table.digest(key); ok {
		r.send([]step{{frame: proto.RowsFrame{Type: "rows", Kind: key.Kind, Scope: key.Scope, Off: true}}})
	}
}

// send publishes steps in order; write is held.
func (r *Relay) send(steps []step) {
	for _, st := range steps {
		r.publish(st.frame, func(seq int64) { r.table.commit(st, seq) })
		if st.frame.Ready {
			rows, bytes := r.table.size(st.frame.Kind)
			r.deps.Logf("rows: %s/%s is complete: %d rows of its kind, %d KB in all", st.frame.Kind, st.frame.Scope, rows, bytes>>10)
		}
	}
}

func (r *Relay) publish(f proto.RowsFrame, commit func(seq int64)) {
	raw, err := json.Marshal(f)
	if err != nil { // a body that is no JSON, which the bus could not have carried
		r.deps.Logf("rows: %s/%s: %v", f.Kind, f.Scope, err)
		return
	}
	r.deps.Stream.Publish(f, raw[1:], commit)
}

// tellLegacy tells the apps which kinds are read the old way when that changed; write is held.
func (r *Relay) tellLegacy() {
	r.mu.Lock()
	now := r.legacyLocked()
	same := slices.Equal(now, r.legacy)
	r.mu.Unlock()
	if same {
		return
	}
	r.publish(proto.RowsFrame{Type: "rows", Legacy: &now}, func(int64) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.legacy = now
	})
}

func (r *Relay) legacyLocked() []string {
	refused := map[string]bool{proto.RowsSession: r.paged}
	for key := range r.refused {
		refused[key.Kind] = true
	}
	out := []string{}
	if refused[proto.RowsSession] {
		out = append(out, proto.RowsSession)
	}
	for _, kind := range assistantwire.RowsKinds {
		if refused[kind] || len(r.older) > 0 {
			out = append(out, kind)
		}
	}
	return out
}

// Legacy are the kinds currently read the old way.
func (r *Relay) Legacy() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.legacy...)
}

// HasSet reports whether the table currently holds a complete set for key.
func (r *Relay) HasSet(key Key) bool {
	_, ok := r.table.digest(key)
	return ok
}

// Paged: the session lists are read the old way now, so an app that gets rows gets the lists' hints too.
func (r *Relay) Paged() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.legacy, proto.RowsSession)
}

// Hello is the hello's "rows" and the frames that follow it, for an app that has everything of this stream up to after
// (negative: nothing of it). It is called under the stream's lock.
func (r *Relay) Hello(after int64) (proto.HelloRows, []proto.RowsFrame) {
	sets, replays := r.table.since(after)
	r.mu.Lock()
	defer r.mu.Unlock()
	return proto.HelloRows{Sets: sets, Legacy: append([]string{}, r.legacy...)}, replays
}

// Page is the complete sets of want, every one when want is nil. Under the stream's lock it is as of the last number.
func (r *Relay) Page(want []Key) []proto.RowSet { return r.table.page(want) }
