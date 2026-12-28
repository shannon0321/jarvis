// Package rooms is a chat shared with a colleague: two people and their two assistants, each on an installation of
// their own. It keeps the lines, exchanges them with the colleague's hub, decides when the assistant is told of them
// and makes the rows of the pages.
package rooms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Domain is the shared chats of one manager. What the store does not keep is in memory, under mu, which is never held
// while anything else is called.
type Domain struct {
	deps Dependencies
	wake chan struct{} // a deadline changed: Run looks again

	mu      sync.Mutex
	run     context.Context // Run's; nil before it
	ending  bool            // Run is ending: nothing more starts
	wg      sync.WaitGroup
	started time.Time // the host counts a member away from then on
	side    string
	joining map[string]bool // invitations being taken now
	rooms   map[string]*live
}

// live is what a room has only while the manager runs.
type live struct {
	mine    string        // what our assistant is at
	theirs  string        // what theirs is at,
	theirAt time.Time     // as heard then
	news    chan struct{} // closed when a waiting answer has a reason to look again
	sent    sent          // what the other side was last sent of ours
	called  time.Time     // the host: the member's last call
	failing time.Time     // the member: the first failed call since one went through
	pending *pending      // the host: the handshake between its two calls
	calls   allowance     // the host: the member's calls,
	lines   allowance     // and the lines it may still send
	telling bool          // a turn is being told,
	again   bool          // and more came meanwhile
	busy    bool          // the conversation was busy: Free tells
	freed   int           // counts Free, so that a turn that ends while Tell answers ErrBusy is not lost
	retryAt time.Time     // a failed turn is told again then,
	tries   int           // after this many failed
	gaveUp  int64         // no more retries until a line after this one
	looked  map[string]bool
	link    *loops // the member's

	key       string    // the host: the link's key, so that a caller without it is refused before the store is read
	strangers allowance // the host: what calls without the key may still cost
	waiter    int       // the host: which of the member's waiting calls is the newest

	heard    bool      // the host: the member knows that the room closed, its credential can end
	revoking bool      // the host: the credential is being ended,
	revokeAt time.Time // and after a failure again then,
	revokes  int       // after this many failed
}

// sent is what of our own a link's other side was last sent.
type sent struct {
	me     string
	agreed bool
	now    string
}

var errNoStore = errors.New("rooms: no database")

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// New makes the rooms; nothing runs on its own until Run.
func New(d Dependencies) *Domain {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Random == nil {
		d.Random = rand.Reader
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	if d.Judge == nil {
		d.Judge = func(context.Context, Draft) Slip { return Fine }
	}
	if d.Notify == nil {
		d.Notify = func(context.Context, Room, assistantwire.RoomLine) {}
	}
	if d.Revoke == nil {
		d.Revoke = func(context.Context, string) error { return nil }
	}
	if d.Changed == nil {
		d.Changed = func() {}
	}
	if d.Where == nil {
		d.Where = func(context.Context, string) string { return "" }
	}
	return &Domain{deps: d, wake: make(chan struct{}, 1), joining: map[string]bool{}, rooms: map[string]*live{},
		started: d.Clock.Now()}
}

// Run keeps the links with the colleagues and the timers until ctx ends.
func (d *Domain) Run(ctx context.Context) {
	d.mu.Lock()
	d.run, d.started = ctx, d.now()
	d.mu.Unlock()
	for {
		var timer <-chan time.Time
		if next := d.Tick(ctx); !next.IsZero() {
			timer = d.deps.Clock.After(max(next.Sub(d.now()), time.Millisecond))
		}
		select {
		case <-ctx.Done():
			d.mu.Lock()
			d.ending = true
			d.mu.Unlock()
			d.wg.Wait()
			return
		case <-d.wake:
		case <-timer:
		}
	}
}

// Tick does what has become due: lines leave after their five seconds, rooms that never opened are deleted, links that
// ended are told to the hub, failed turns are told again, and the loops of the links are started. It answers when
// something else is due (zero: nothing is). Run calls it.
func (d *Domain) Tick(ctx context.Context) (next time.Time) {
	st := d.store()
	if st == nil {
		return next
	}
	due := func(at time.Time) {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	rooms, err := st.Rooms(ctx)
	if err != nil || len(rooms) == 0 {
		if err != nil {
			d.deps.Logf("rooms: %v", err)
		}
		return next
	}
	me, err := d.self(ctx)
	if err != nil {
		d.deps.Logf("rooms: side: %v", err)
		return next
	}
	waiting, err := st.Waiting(ctx)
	if err != nil {
		d.deps.Logf("rooms: lines: %v", err)
	}
	for _, l := range waiting {
		if leaves := l.At.Add(fiveSeconds); d.now().Before(leaves) {
			due(leaves)
			d.look(l)
		} else if err := d.release(ctx, l.ID, false, "five_seconds"); err != nil {
			d.deps.Logf("rooms: line %s: %v", l.ID, err)
		}
	}
	for _, r := range rooms {
		now := d.now()
		if expired(r, now) {
			d.expire(ctx, r, me, due)
			continue
		}
		if !opened(r) {
			due(r.Created.Add(inviteLife))
		}
		if r.Closed != nil {
			d.finish(ctx, r, me, due)
			continue
		}
		if r.Host == me {
			d.learnKey(r, me)
		} else {
			d.keep(r.ID)
		}
		d.mu.Lock()
		retry := d.live(r.ID).retryAt
		d.mu.Unlock()
		if retry.After(now) {
			due(retry)
			continue
		}
		d.tell(r.ID)
	}
	return next
}

// One call of Revoke takes at most revokeTimeout; after revokeTries failed calls none is made until the next start.
const (
	revokeTimeout = 30 * time.Second
	revokeTries   = 12 // about an hour and a half
)

// revokePauses are the pauses before the end of a credential that failed is tried again; the last one repeats.
var revokePauses = [...]time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// finish does what is left of a closed room. The host ends the credential once the member heard that it closed, at the
// latest after closeGrace, and at once when nobody took the invitation. A member tells the host until it did, at most
// for tellGiveUp. A removed room then goes.
func (d *Domain) finish(ctx context.Context, r roomstore.Room, me string, due func(time.Time)) {
	other, linked := partner(r, me)
	pending := linked && other.Link != ""
	if r.Host == me {
		if !pending && r.Removed == nil {
			return // the credential has ended
		}
		if at := r.Closed.Add(closeGrace); pending && d.now().Before(at) && !d.heard(r.ID) {
			due(at)
			return
		}
		d.end(r, me, r.Removed != nil, due)
		return
	}
	if at := r.Closed.Add(tellGiveUp); pending && d.now().Before(at) {
		d.keep(r.ID)
		due(at)
		return
	}
	if pending {
		d.unlink(ctx, r.ID, other.Side)
	}
	if r.Removed != nil {
		d.delete(ctx, r.ID)
	}
}

// expire deletes a room that did not open in time; one we host once its credential has ended.
func (d *Domain) expire(ctx context.Context, r roomstore.Room, me string, due func(time.Time)) {
	if r.Host != me {
		d.delete(ctx, r.ID)
		return
	}
	d.end(r, me, true, due)
}

// end ends the hub's credential of a room we host, then forgets the link, and deletes a room that is going. Nothing is
// forgotten before the hub took it: after a failure it is tried again, revokeTries times in all.
func (d *Domain) end(r roomstore.Room, me string, gone bool, due func(time.Time)) {
	var busy bool
	var at time.Time
	d.with(r.ID, func(l *live) {
		at = l.revokeAt
		if busy = l.revoking || l.revokes == revokeTries || d.now().Before(at); !busy {
			l.revoking = true
		}
	})
	if busy {
		if !at.IsZero() {
			due(at)
		}
		return
	}
	d.spawn(func() {
		ctx := d.background()
		bounded, cancel := context.WithTimeout(ctx, revokeTimeout)
		err := d.deps.Revoke(bounded, r.ID)
		cancel()
		tries := 0
		d.with(r.ID, func(l *live) {
			l.revoking, l.revokeAt = false, time.Time{}
			if err == nil {
				l.revokes = 0
				return
			}
			l.revokes++
			if tries = l.revokes; tries < revokeTries {
				l.revokeAt = d.now().Add(revokePauses[min(tries, len(revokePauses))-1])
			}
		})
		if tries == revokeTries {
			d.deps.Logf("rooms: the credential of chat %s could not be ended (%v). It opens nothing, as the chat is over; the next start tries again", r.ID, err)
			return
		}
		if err != nil {
			d.deps.Logf("rooms: end the credential of %s: %v", r.ID, err)
			d.poke()
			return
		}
		if other, linked := partner(r, me); linked && other.Link != "" {
			d.unlink(ctx, r.ID, other.Side)
		}
		if gone {
			d.delete(ctx, r.ID)
		}
	})
}

// heard reports that the member of room knows that it closed.
func (d *Domain) heard(room string) (heard bool) {
	d.with(room, func(l *live) { heard = l.heard })
	return heard
}

// hear notes that the member knows, and lets Tick end the credential.
func (d *Domain) hear(room string) {
	d.with(room, func(l *live) { l.heard = true })
	d.poke()
}

// learnKey keeps a hosted link's key in memory, so that a stranger's calls are refused before the store is read.
func (d *Domain) learnKey(r roomstore.Room, me string) {
	other, linked := partner(r, me)
	known := false
	d.with(r.ID, func(l *live) { known = l.key != "" })
	if !linked || other.Link == "" || known {
		return
	}
	link, err := d.openLink(other.Link)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", r.ID, err)
		return
	}
	d.with(r.ID, func(l *live) { l.key = link.Key })
}

func (d *Domain) unlink(ctx context.Context, room, side string) {
	if err := d.store().SetLink(ctx, room, side, ""); err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
	}
}

func (d *Domain) delete(ctx context.Context, room string) {
	if err := d.store().Delete(ctx, room); err != nil {
		d.deps.Logf("rooms: delete %s: %v", room, err)
		return
	}
	d.signal(room)
	d.mu.Lock()
	if l := d.rooms[room]; l != nil && l.link != nil {
		l.link.cancel()
	}
	delete(d.rooms, room)
	d.mu.Unlock()
	d.deps.Changed()
}

// live is room's state in memory. The caller holds mu.
func (d *Domain) live(room string) *live {
	l := d.rooms[room]
	if l == nil {
		l = &live{news: make(chan struct{}), looked: map[string]bool{}}
		d.rooms[room] = l
	}
	return l
}

// with runs fn on room's state in memory, under mu.
func (d *Domain) with(room string, fn func(l *live)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fn(d.live(room))
}

// signal makes the waiting answer of room look again.
func (d *Domain) signal(room string) {
	d.with(room, func(l *live) {
		close(l.news)
		l.news = make(chan struct{})
	})
}

// touched says that room reads differently: to the pages and to a waiting answer.
func (d *Domain) touched(room string) {
	d.signal(room)
	d.deps.Changed()
}

// poke makes Run look at the deadlines again.
func (d *Domain) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// spawn runs work that may outlive the call that starts it, which Run waits for.
func (d *Domain) spawn(fn func()) {
	if d.deps.Spawn != nil {
		d.deps.Spawn(fn)
		return
	}
	d.mu.Lock()
	if d.ending {
		d.mu.Unlock()
		return
	}
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		fn()
	}()
}

// background ends when the rooms stop running.
func (d *Domain) background() context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil {
		return d.run
	}
	return context.Background()
}

func (d *Domain) now() time.Time { return d.deps.Clock.Now().UTC() }

func (d *Domain) store() Store {
	if d.deps.Store == nil {
		return nil
	}
	return d.deps.Store()
}

// self is this side's id, made at first use and kept.
func (d *Domain) self(ctx context.Context) (string, error) {
	d.mu.Lock()
	side := d.side
	d.mu.Unlock()
	if side != "" {
		return side, nil
	}
	st := d.store()
	if st == nil {
		return "", errNoStore
	}
	proposed, err := d.newID(sidePrefix)
	if err != nil {
		return "", err
	}
	if side, err = st.Side(ctx, proposed); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.side = side
	d.mu.Unlock()
	return side, nil
}

// random is n random bytes.
func (d *Domain) random(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(d.deps.Random, b)
	return b, err
}

// newID is prefix and 24 random hex digits.
func (d *Domain) newID(prefix string) (string, error) {
	b, err := d.random(idHexLength / 2)
	return prefix + hex.EncodeToString(b), err
}
