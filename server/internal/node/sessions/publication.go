package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// sentList is what the manager holds of this node's session list, as far as the node can tell: the params of the
// last sessions.changed it wrote. A list with exactly those bytes is not written again (#2439): a Codex app-server
// that keeps failing made notifySessions send the same 67 KB list every 5 s, which the manager decoded and dropped.
//
// Whatever may leave the manager holding something else makes it forget: a sessions.revs (it moves revs in its
// copy), a sessions.list answer (most callers take it as the list, the hub's relay does not: unknown either way),
// an engine switch (its list is pushed once, as before), another connection (another peer) and a failed write. The
// next list after any of them goes out as it always did.
type sentList struct {
	mu   sync.Mutex // held while encoding and writing: the wire has the lists in the order last was set
	peer *rpc.Peer  // the connection last went to
	last []byte     // nil: not known
	at   uint64     // epoch when last was written
	// scratch is where the next list is encoded to be compared with last; a list that goes swaps the two, so a list
	// the manager holds already is encoded and dropped without allocating (#2826).
	scratch []byte

	// epoch moves after anything written outside mu that the manager applies to its list (an answer, a switch);
	// pending counts the sessions.list answers being built or not yet written: no list is taken as held meanwhile.
	epoch   atomic.Uint64
	pending atomic.Int32
}

// SendList writes sessions.changed unless the manager already holds these bytes.
func (d *Domain) SendList(peer *rpc.Peer, list []proto.Session) {
	s := &d.sent
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := appendSessionsParams(s.scratch[:0], list)
	if err != nil { // nothing goes, as from Notify
		s.last = nil
		return
	}
	s.scratch = b // kept for the next list, unless this one goes and becomes last
	// pending before epoch, never the other way round: the skip is decided as of the pending read. An answer that
	// starts after it lists the sessions later than list was built, so the manager may well take it. One that ends
	// between the two reads has moved the epoch read below. Read epoch first and an answer could start and end in
	// between unseen, with list skipped behind it on the wire.
	idle := d.PendingListAnswers() == 0
	epoch := s.epoch.Load()
	if s.last != nil && s.peer == peer && s.at == epoch && idle && bytes.Equal(s.last, b) {
		return
	}
	if err := peer.Notify("sessions.changed", rpc.Marshaled(b)); err != nil { // json.Marshal's bytes (appendSessionsParams)
		s.last = nil
		return
	}
	// Kept as of epoch: an answer still pending blocks the skip above until it ends, and then the epoch has moved, as
	// it has for an answer or a switch that went while this was written (it may be after it on the wire). Notify has
	// copied b onto the wire by now, so it is ours to keep; the old last becomes the next list's scratch.
	s.peer, s.at = peer, epoch
	s.last, s.scratch = b, s.last[:0]
	if cap(s.scratch) > 1<<20 { // a rare huge list's buffer is not kept twice
		s.scratch = nil
	}
}

// appendSessionsParams appends to b what json.Marshal gives for {"sessions": list}: each session written by
// proto.AppendSession, a nil list as null. A session AppendSession leaves to encoding/json has the whole list encoded
// by json.Marshal, its bytes and its error both.
func appendSessionsParams(b []byte, list []proto.Session) ([]byte, error) {
	if list == nil {
		return append(b, `{"sessions":null}`...), nil
	}
	b = append(b, `{"sessions":[`...)
	for i := range list {
		if i > 0 {
			b = append(b, ',')
		}
		var ok bool
		if b, ok = proto.AppendSession(b, &list[i]); !ok {
			return json.Marshal(map[string]any{"sessions": list})
		}
	}
	return append(b, "]}"...), nil
}

// SendRevisions writes revs as sessions.revs; the manager's list is not the last one written any more.
func (d *Domain) SendRevisions(peer *rpc.Peer, revs map[string]int64) {
	s := &d.sent
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = nil
	_ = peer.Notify("sessions.revs", map[string]any{"revs": revs})
}

// AnsweringList marks a sessions.list answer of the request ctx until it is written: rpc ends a request's ctx after its
// answer is on the wire (Peer.handle), or when the request or the connection is cancelled, when the manager takes no
// answer. A ctx that never ends (tests calling handle directly) keeps every later list going out, as before.
func (d *Domain) AnsweringList(ctx context.Context) {
	s := &d.sent
	s.pending.Add(1)
	context.AfterFunc(ctx, func() {
		s.epoch.Add(1) // before the count drops: a list compared after it sees the new epoch
		s.pending.Add(-1)
	})
}

func (d *Domain) PendingListAnswers() int32 { return d.sent.pending.Load() }

type inventoryTracker struct {
	mu   *sync.Mutex
	key  func([]proto.Session, int) string
	last string
	revs map[string]int64
}

// TrackInventory compares a rebuilt list with the previous publication. A forced list
// also becomes the baseline for the next paced publication.
func (d *Domain) TrackInventory(list []proto.Session, forced bool) (bool, map[string]int64) {
	t := &d.inventory
	t.mu.Lock()
	if forced {
		t.last = t.key(list, 0)
		revs := t.updateRevisions(list)
		t.mu.Unlock()
		return true, revs
	}
	size := len(t.last)
	t.mu.Unlock()
	key := t.key(list, size)
	t.mu.Lock()
	defer t.mu.Unlock()
	changed := key != t.last
	t.last = key
	return changed, t.updateRevisions(list)
}

// updateRevisions compares revisions under the inventory lock.
func (t *inventoryTracker) updateRevisions(list []proto.Session) map[string]int64 {
	var out map[string]int64
	if t.revs == nil {
		t.revs = make(map[string]int64, len(list))
	}
	for _, s := range list {
		if rev, ok := t.revs[s.SessionID]; ok && rev == s.Rev {
			continue
		}
		t.revs[s.SessionID] = s.Rev
		if s.Rev != 0 {
			if out == nil {
				out = map[string]int64{}
			}
			out[s.SessionID] = s.Rev
		}
	}
	// A disappearing row or same-size replacement invalidates membership.
	if len(t.revs) != len(list) {
		clear(t.revs)
		for _, s := range list {
			t.revs[s.SessionID] = s.Rev
		}
	}
	return out
}
