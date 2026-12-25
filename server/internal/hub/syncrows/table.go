// Package syncrows is the hub's relay of changed rows: the newest version of every row its owners report, in memory
// only, so an app is sent the rows that changed instead of a hint to read a whole list again
// (AGENTS/protocol/protocol.md "Changed rows"). Row bodies are opaque to it.
package syncrows

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Limits bound what the table keeps and what one message carries.
type Limits struct {
	SetRows, SetBytes int // of one set
	TableBytes        int // of all of them
	Gone              int // removed ids a set remembers, for an app that reconnects
	FrameBytes        int // rows of one frame, and of one replay
	PushBytes         int // a larger change is announced (Ready) and read over HTTP, compressed
}

// DefaultLimits hold some thousands of to-dos or sessions, far more than one owner has.
var DefaultLimits = Limits{SetRows: 20_000, SetBytes: 32 << 20, TableBytes: 96 << 20, Gone: 2048, FrameBytes: 256 << 10, PushBytes: 1 << 20}

// ErrTooLarge: the set, or the table with it, is over its limits. Nothing changed.
var ErrTooLarge = errors.New("syncrows: too many rows to keep")

// Key names a set: every row of Kind that Scope has.
type Key struct{ Kind, Scope string }

// sum identifies content. A set's is the XOR of its rows', so a change updates it without reading the other rows.
type sum [16]byte

func (s sum) String() string { return hex.EncodeToString(s[:]) }

func (s *sum) mix(o sum) {
	for i := range s {
		s[i] ^= o[i]
	}
}

func rowSum(id string, body []byte) (out sum) {
	h := sha256.New()
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write(body)
	copy(out[:], h.Sum(nil))
	return out
}

type row struct {
	seq  int64 // the number of the frame that brought this version
	sum  sum
	body json.RawMessage
}

type set struct {
	rows  map[string]row
	gone  map[string]int64 // removed ids, by the number of the frame that removed them
	floor int64            // what changed up to here is no longer told apart: no replay from before it
	sum   sum
	bytes int
}

// Table holds the sets. One writer at a time calls Prepare and then commits (Relay.write); readers are free.
type Table struct {
	limits Limits
	mu     sync.RWMutex
	sets   map[Key]*set
	bytes  int
}

func newTable(l Limits) *Table { return &Table{limits: l, sets: map[Key]*set{}} }

type changedRow struct {
	id   string
	sum  sum
	body json.RawMessage // nil: gone
}

// step is one frame to send and what it does to the table once it has its number.
type step struct {
	frame   proto.RowsFrame
	changes []changedRow
	install *set // the whole set, for a Ready frame
}

// prepare works out the frames that take key's set to its next content, without changing the table: with full, rows
// are the whole set; else rows are put and gone removed. None when nothing changes.
func (t *Table) prepare(key Key, full bool, rows []proto.Row, gone []string) ([]step, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	have := t.sets[key]
	next := make(map[string]json.RawMessage, len(rows))
	for _, r := range rows {
		next[r.ID] = r.Row // a repeated id: the last one
	}
	if have == nil {
		fresh := &set{rows: make(map[string]row, len(next)), gone: map[string]int64{}}
		for id, body := range next {
			s := rowSum(id, body)
			fresh.rows[id] = row{sum: s, body: body}
			fresh.sum.mix(s)
			fresh.bytes += len(id) + len(body)
		}
		if err := t.fitsLocked(len(fresh.rows), fresh.bytes, 0); err != nil {
			return nil, err
		}
		return []step{ready(key, fresh)}, nil
	}

	var changes []changedRow
	count, bytes, pushed := len(have.rows), have.bytes, 0
	for id, body := range next {
		s := rowSum(id, body)
		old, had := have.rows[id]
		if had && old.sum == s {
			continue
		}
		if had {
			bytes -= len(id) + len(old.body)
		} else {
			count++
		}
		bytes += len(id) + len(body)
		pushed += len(id) + len(body)
		changes = append(changes, changedRow{id: id, sum: s, body: body})
	}
	drop := func(id string) {
		if old, had := have.rows[id]; had {
			count--
			bytes -= len(id) + len(old.body)
			changes = append(changes, changedRow{id: id})
		}
	}
	if full {
		for id := range have.rows {
			if _, kept := next[id]; !kept {
				drop(id)
			}
		}
	} else {
		slices.Sort(gone)
		for _, id := range slices.Compact(gone) {
			if _, put := next[id]; !put {
				drop(id)
			}
		}
	}
	if len(changes) == 0 {
		return nil, nil
	}
	if err := t.fitsLocked(count, bytes, have.bytes); err != nil {
		return nil, err
	}
	slices.SortFunc(changes, func(a, b changedRow) int { return strings.Compare(a.id, b.id) })
	if pushed > t.limits.PushBytes {
		return []step{ready(key, have.with(changes))}, nil
	}
	return t.frames(key, have, changes), nil
}

func ready(key Key, whole *set) step {
	return step{install: whole, frame: proto.RowsFrame{Type: "rows", Kind: key.Kind, Scope: key.Scope, Ready: true, Digest: whole.sum.String()}}
}

func (t *Table) fitsLocked(rows, bytes, before int) error {
	if rows > t.limits.SetRows || bytes > t.limits.SetBytes || t.bytes-before+bytes > t.limits.TableBytes {
		return ErrTooLarge
	}
	return nil
}

// with is a copy of s after changes, its history forgotten.
func (s *set) with(changes []changedRow) *set {
	out := &set{rows: make(map[string]row, len(s.rows)), gone: map[string]int64{}, sum: s.sum, bytes: s.bytes}
	for id, r := range s.rows {
		out.rows[id] = r
	}
	for _, c := range changes {
		out.apply(c, 0)
	}
	return out
}

func (s *set) apply(c changedRow, seq int64) {
	if old, had := s.rows[c.id]; had {
		s.sum.mix(old.sum)
		s.bytes -= len(c.id) + len(old.body)
	}
	if c.body == nil {
		delete(s.rows, c.id)
		s.gone[c.id] = seq
		return
	}
	s.sum.mix(c.sum)
	s.bytes += len(c.id) + len(c.body)
	s.rows[c.id] = row{seq: seq, sum: c.sum, body: c.body}
	delete(s.gone, c.id)
}

// frames splits changes into frames of about FrameBytes, each taking the set from the last one's digest to its own.
func (t *Table) frames(key Key, have *set, changes []changedRow) []step {
	var out []step
	at := have.sum
	for len(changes) > 0 {
		n, size := 0, 0
		f := proto.RowsFrame{Type: "rows", Kind: key.Kind, Scope: key.Scope, Base: at.String()}
		for n < len(changes) && (n == 0 || size+len(changes[n].id)+len(changes[n].body) <= t.limits.FrameBytes) {
			c := changes[n]
			if old, had := have.rows[c.id]; had {
				at.mix(old.sum)
			}
			if c.body == nil {
				f.Gone = append(f.Gone, c.id)
			} else {
				at.mix(c.sum)
				f.Rows = append(f.Rows, proto.Row{ID: c.id, Row: c.body})
			}
			size += len(c.id) + len(c.body)
			n++
		}
		f.Digest = at.String()
		out = append(out, step{frame: f, changes: changes[:n]})
		changes = changes[n:]
	}
	return out
}

// commit applies st, whose frame got number seq.
func (t *Table) commit(st step, seq int64) {
	key := Key{st.frame.Kind, st.frame.Scope}
	t.mu.Lock()
	defer t.mu.Unlock()
	have := t.sets[key]
	if have != nil {
		t.bytes -= have.bytes
	}
	if st.frame.Off {
		delete(t.sets, key)
		return
	}
	if st.install != nil {
		have = st.install
		for id, r := range have.rows {
			r.seq = seq
			have.rows[id] = r
		}
		have.floor = seq
		t.sets[key] = have
	} else {
		for _, c := range st.changes {
			have.apply(c, seq)
		}
		have.forget(t.limits.Gone)
	}
	t.bytes += have.bytes
}

// forget keeps at most limit removed ids, the newest: an app from before those forgotten reads the set again.
func (s *set) forget(limit int) {
	if len(s.gone) <= limit {
		return
	}
	seqs := make([]int64, 0, len(s.gone))
	for _, seq := range s.gone {
		seqs = append(seqs, seq)
	}
	slices.Sort(seqs)
	s.floor = max(s.floor, seqs[len(seqs)-1-limit/2])
	for id, seq := range s.gone {
		if seq <= s.floor {
			delete(s.gone, id)
		}
	}
}

// digest is key's set's, false when it is not complete.
func (t *Table) digest(key Key) (string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if s := t.sets[key]; s != nil {
		return s.sum.String(), true
	}
	return "", false
}

// keys are the complete sets of kind ("" for every one), sorted.
func (t *Table) keys(kind string) []Key {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.keysLocked(kind)
}

func (t *Table) keysLocked(kind string) []Key {
	out := make([]Key, 0, len(t.sets))
	for k := range t.sets {
		if kind == "" || k.Kind == kind {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(a, b Key) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.Scope, b.Scope)
	})
	return out
}

// since names every set, and gives the frames an app that has everything up to after missed. A set it cannot replay
// (the change is older than what is remembered, or larger than a frame) is only named: the app compares digests.
// after is negative for an app that has nothing of this stream.
func (t *Table) since(after int64) (sets []proto.RowSet, replays []proto.RowsFrame) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	sets = make([]proto.RowSet, 0, len(t.sets))
	for _, key := range t.keysLocked("") {
		s := t.sets[key]
		named := proto.RowSet{Kind: key.Kind, Scope: key.Scope, Digest: s.sum.String()}
		if f, ok := s.replay(after, t.limits.FrameBytes); ok {
			f.Type, f.Kind, f.Scope, f.Replay, f.Digest = "rows", key.Kind, key.Scope, true, named.Digest
			replays = append(replays, f)
			named.Replay = true
		}
		sets = append(sets, named)
	}
	return sets, replays
}

func (s *set) replay(after int64, limit int) (f proto.RowsFrame, ok bool) {
	if after < s.floor {
		return f, false
	}
	size := 0
	for id, r := range s.rows {
		if r.seq > after {
			if size += len(id) + len(r.body); size > limit {
				return f, false
			}
			f.Rows = append(f.Rows, proto.Row{ID: id, Row: r.body})
		}
	}
	for id, seq := range s.gone {
		if seq > after {
			f.Gone = append(f.Gone, id)
		}
	}
	slices.SortFunc(f.Rows, func(a, b proto.Row) int { return strings.Compare(a.ID, b.ID) })
	slices.Sort(f.Gone)
	return f, len(f.Rows)+len(f.Gone) > 0
}

// page is the complete sets of want with their rows by id, every one when want is nil.
func (t *Table) page(want []Key) []proto.RowSet {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if want == nil {
		want = t.keysLocked("")
	}
	out := make([]proto.RowSet, 0, len(want))
	for _, key := range want {
		s := t.sets[key]
		if s == nil {
			continue
		}
		one := proto.RowSet{Kind: key.Kind, Scope: key.Scope, Digest: s.sum.String(), Rows: make([]proto.Row, 0, len(s.rows))}
		for id, r := range s.rows {
			one.Rows = append(one.Rows, proto.Row{ID: id, Row: r.body})
		}
		out = append(out, one)
	}
	return out
}

// size is how many rows kind has and the bytes of the whole table, for the log.
func (t *Table) size(kind string) (rows, bytes int) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for key, s := range t.sets {
		if key.Kind == kind {
			rows += len(s.rows)
		}
	}
	return rows, t.bytes
}
