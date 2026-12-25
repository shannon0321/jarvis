// Package rowsync sends the hub the changed rows of the manager's lists (AGENTS/protocol/protocol.md "Changed rows").
// It renders a list once however many places say it changed and however many apps read it, compares the rows with what
// the hub was told last, and sends the difference.
package rowsync

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Source renders all rows of a kind as they are now. next is when they change by themselves (a snooze that ends, a
// request that expires); zero: never.
type Source func(ctx context.Context) (rows []proto.Row, next time.Time, err error)

// Clock is time as the package reads it.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Dependencies are what the manager gives the package.
type Dependencies struct {
	// Put is the hub's rows.put.
	Put   func(ctx context.Context, p assistantwire.RowsPut) (assistantwire.RowsPutResult, error)
	Clock Clock // nil: the wall clock
	Logf  func(format string, args ...any)
}

const (
	// retryFirst doubles to retryMost, at most retries times in a row; then the kind waits for its next change or the
	// next connection.
	retryFirst = time.Second
	retryMost  = time.Minute
	retries    = 8
	// putTimeout bounds one message.
	putTimeout = 30 * time.Second
)

// Domain keeps, for each kind, what the hub holds.
type Domain struct {
	deps  Dependencies
	wake  chan struct{}
	mu    sync.Mutex
	kinds map[string]*kind
	order []string
	conn  uint64 // counts the connections: an answer from before the last one says nothing
}

type kind struct {
	source Source
	due    time.Time // when it is rendered next; zero: not planned
	rest   time.Time // not rendered again before
	next   time.Time // when its rows change by themselves
	digest string    // what the hub holds; "": send the whole set
	sent   map[string][32]byte
	failed int
	// off: the hub of this connection takes no rows, or the set is over what it keeps while it has more than offAt bytes.
	off   bool
	offAt int
}

// New makes a Domain without kinds.
func New(d Dependencies) *Domain {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	return &Domain{deps: d, wake: make(chan struct{}, 1), kinds: map[string]*kind{}}
}

// Add registers a kind's source, before Run.
func (d *Domain) Add(name string, source Source) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kinds[name] = &kind{source: source}
	d.order = append(d.order, name)
}

// Changed says that rows of the kinds may read differently now, the rest of the write in: the caller waited for it. It
// never blocks. A kind whose last message failed keeps to its next try.
func (d *Domain) Changed(names ...string) {
	now := d.deps.Clock.Now()
	d.mu.Lock()
	for _, name := range names {
		k := d.kinds[name]
		switch {
		case k == nil:
		case k.failed == 0:
			k.plan(now)
		case k.due.IsZero(): // given up
			k.plan(now.Add(retryMost))
		}
	}
	d.mu.Unlock()
	d.poke()
}

func (k *kind) plan(at time.Time) {
	if at.Before(k.rest) {
		at = k.rest
	}
	if k.due.IsZero() || at.Before(k.due) {
		k.due = at
	}
}

// Connected: the connection to the hub is a new one, which holds nothing certain of ours: every set goes whole. The hub
// sends the apps only what differs.
func (d *Domain) Connected() {
	now := d.deps.Clock.Now()
	d.mu.Lock()
	d.conn++
	for _, k := range d.kinds {
		k.digest, k.sent, k.failed, k.off, k.offAt = "", nil, 0, false, 0
		k.plan(now)
	}
	d.mu.Unlock()
	d.poke()
}

func (d *Domain) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run sends until ctx ends. The kinds go one after another: their messages share the connection.
func (d *Domain) Run(ctx context.Context) {
	for {
		name, wait := d.ready()
		if name != "" {
			d.flush(ctx, name)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		var timer <-chan time.Time
		if wait > 0 {
			timer = d.deps.Clock.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-timer:
		}
	}
}

// ready is a kind that is due, or how long until one is (0: none is planned).
func (d *Domain) ready() (name string, wait time.Duration) {
	now := d.deps.Clock.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == 0 {
		return "", 0 // not connected yet
	}
	for _, name := range d.order {
		k := d.kinds[name]
		if !k.next.IsZero() && !now.Before(k.next) {
			k.next = time.Time{}
			k.plan(now)
		}
		for _, at := range []time.Time{k.due, k.next} {
			if at.IsZero() {
				continue
			}
			if !now.Before(at) {
				return name, 0
			}
			if in := at.Sub(now); wait == 0 || in < wait {
				wait = in
			}
		}
	}
	return "", wait
}

func (d *Domain) flush(ctx context.Context, name string) {
	d.mu.Lock()
	k := d.kinds[name]
	k.due = time.Time{}
	conn, digest, sent, off, offAt := d.conn, k.digest, k.sent, k.off, k.offAt
	d.mu.Unlock()
	if off && offAt == 0 {
		return // this hub takes no rows
	}
	began := d.deps.Clock.Now()
	rows, next, err := k.source(ctx)
	took := d.deps.Clock.Now().Sub(began)
	if err != nil {
		d.failed(name, conn, err)
		return
	}
	size := 0
	sums := make(map[string][32]byte, len(rows))
	for _, r := range rows {
		size += len(r.ID) + len(r.Row)
		sums[r.ID] = sha256.Sum256(r.Row)
	}
	if off && size >= offAt {
		d.settled(name, conn, took, next, func(*kind) {})
		return
	}
	var gone []string
	if digest != "" {
		changed := rows[:0:0]
		for _, r := range rows {
			if was, had := sent[r.ID]; !had || was != sums[r.ID] {
				changed = append(changed, r)
			}
		}
		for id := range sent {
			if _, kept := sums[id]; !kept {
				gone = append(gone, id)
			}
		}
		rows = changed
	}
	if digest != "" && len(rows) == 0 && len(gone) == 0 {
		d.settled(name, conn, took, next, func(*kind) {})
		return
	}
	res, err := d.put(ctx, name, digest, rows, gone)
	switch {
	case unknownMethod(err):
		d.settled(name, conn, took, next, func(k *kind) { k.off, k.offAt = true, 0 })
	case err != nil:
		d.failed(name, conn, err)
	case res.Refused:
		d.settled(name, conn, took, next, func(k *kind) { k.digest, k.sent, k.off, k.offAt = "", nil, true, max(size, 1) })
	case res.NeedFull && digest != "":
		d.settled(name, conn, took, next, func(k *kind) {
			k.digest, k.sent = "", nil
			k.plan(d.deps.Clock.Now())
		})
	case res.NeedFull || res.Digest == "":
		d.failed(name, conn, errors.New("the hub took no whole set"))
	default:
		d.settled(name, conn, took, next, func(k *kind) { k.digest, k.sent, k.off, k.offAt = res.Digest, sums, false, 0 })
	}
}

func unknownMethod(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Code == bus.CodeUnknownMethod
}

// settled keeps what a flush came to, unless a new connection made it moot. The next render waits at least as long as
// this one took, so a long list that never rests costs at most half a core.
func (d *Domain) settled(name string, conn uint64, took time.Duration, next time.Time, keep func(*kind)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := d.kinds[name]
	k.next = next
	if conn != d.conn {
		return
	}
	k.failed = 0
	keep(k)
	k.rest = d.deps.Clock.Now().Add(took)
	if !k.due.IsZero() && k.due.Before(k.rest) {
		k.due = k.rest
	}
}

func (d *Domain) failed(name string, conn uint64, err error) {
	d.mu.Lock()
	k := d.kinds[name]
	if conn != d.conn {
		d.mu.Unlock()
		return
	}
	k.digest, k.sent = "", nil // the message may have arrived all the same
	k.failed++
	n := k.failed
	if n <= retries {
		k.plan(d.deps.Clock.Now().Add(min(retryFirst<<(n-1), retryMost)))
	}
	d.mu.Unlock()
	switch {
	case n == 1:
		d.deps.Logf("assistant: rows: %s: %v (sent again whole)", name, err)
	case n == retries+1:
		d.deps.Logf("assistant: rows: %s: %v (gave up after %d tries, until it changes or the hub is back)", name, err, n)
	}
}

// put sends the whole set, or a change on digest, in messages of about RowsPartBytes.
func (d *Domain) put(ctx context.Context, name, digest string, rows []proto.Row, gone []string) (res assistantwire.RowsPutResult, err error) {
	full := digest == ""
	for part := 0; ; part++ {
		n, size := 0, 0
		for n < len(rows) && (n == 0 || size+len(rows[n].Row) <= assistantwire.RowsPartBytes) {
			size += len(rows[n].Row)
			n++
		}
		p := assistantwire.RowsPut{Kind: name, Full: full, Base: digest, Rows: rows[:n]}
		rows = rows[n:]
		if full {
			p.Part, p.More = part, len(rows) > 0
		} else if len(rows) == 0 {
			p.Gone = gone
		}
		one, cancel := context.WithTimeout(ctx, putTimeout)
		res, err = d.deps.Put(one, p)
		cancel()
		if err != nil || res.NeedFull || res.Refused || len(rows) == 0 {
			return res, err
		}
		digest = res.Digest
		if full {
			digest = ""
		}
	}
}
