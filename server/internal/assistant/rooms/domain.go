// Package rooms is a chat shared with colleagues: people and their assistants, each on an installation of their own.
// Two of them are a chat of two, which is also the link between their installations; more are a group, which travels
// over its host's links. It keeps the lines, exchanges them with the colleagues' hubs, decides when the assistant is
// told of them and makes the rows of the pages.
package rooms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"slices"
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
	started time.Time     // the host counts a member away from then on
	news    chan struct{} // closed on change to wake sync calls, nil while draining
	side    string
	joining map[string]bool // invitations being taken now
	rooms   map[string]*live
}

// live is what a room has only while the manager runs.
type live struct {
	mine     string           // what our assistant is at
	rests    bool             // its computer lists it at rest: turn says when that is over
	runs     bool             // a command of the call ran at the last look for its reply
	reply    string           // the line that reply will be, noted before it is written
	peers    map[string]*peer // the other sides, by id
	newer    chan struct{}    // the host: closed when a newer call of the member waits, so that the older one is answered
	called   time.Time        // the host: the member's last call
	failing  time.Time        // the member: the first failed call since one went through
	pending  *pending         // the host: the handshake between its two calls
	calls    allowance        // the host: the member's calls
	telling  bool             // a turn is being told,
	again    bool             // and more came meanwhile
	busy     string           // session whose next idle observation resumes delivery
	busyAt   int64            // newest room line considered while waiting
	idle     *Terminal
	binding  delivery
	accepted *admission // Tell succeeded, but its receipt is not yet durable.
	observed struct {
		session, line string
		seq           int64
	}
	retryAt time.Time // a failed turn is told again then,
	tries   int       // after this many failed
	gaveUp  int64     // no more retries until a line after this one
	looked  map[string]bool
	link    *loops // the member's

	modeChanged bool // the owner changed permissions while Tell was opening a conversation

	key       string    // the host: the link's key, so that a caller without it is refused before the store is read
	strangers allowance // the host: what calls without the key may still cost
	waiter    int       // the host: which of the member's waiting calls is the newest

	heard    bool      // the host: the member knows that the room closed, its credential can end
	revoking bool      // the host: the credential is being ended,
	revokeAt time.Time // and after a failure again then,
	revokes  int       // after this many failed

	settled int64     // a room we host: the rev its questions were last looked at,
	runsOut time.Time // and when the next of them runs out
}

// delivery binds tools before admission and through an explicit reply until the turn ends.
type delivery struct{ session, id string }

type admission struct {
	session, call string
	until         int64
	opened        bool
}

// peer is another side of a room while the manager runs: what its assistant is at, what it was last told, and for a
// group's host what it has.
type peer struct {
	framePeer
	doing string
	at    time.Time // when doing was heard
	ends  string    // the line that ends it, noted before it is kept
	told  told
	have  int64     // a group's host: their last numbered line as they said it, -1 before they did
	top   int64     // and the last number it sent them
	lines allowance // a host: what it still takes of their lines
	knows bool      // a group member: the host knows that we left
}

// told is what a side was last sent of ours.
type told struct {
	me     string            // a link: our profile
	agreed bool              // a link: that our owner agreed
	now    map[string]string // what the assistants are at, by side: ours, and as a group's host the other members'
	group  string            // a group's host: the group's name and sides,
	people map[string]string // and its profiles, by side
	left   bool              // a group: that the member is out, or that we left
}

// peer is side's state in the room. The caller holds Domain.mu.
func (l *live) peer(side string) *peer {
	p := l.peers[side]
	if p == nil {
		p = &peer{have: -1}
		l.peers[side] = p
	}
	return p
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
		news: make(chan struct{}), started: d.Clock.Now()}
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
// ended are told to the hub, groups follow their links, questions close, failed turns are told again, and the loops of
// the links are started. It answers when something else is due (zero: nothing is). Run calls it.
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
		} else if err := d.release(ctx, l.ID, assistantwire.RoomHeldFiveSeconds); err != nil {
			d.deps.Logf("rooms: line %s: %v", l.ID, err)
		}
	}
	links := openLinks(rooms, me)
	for _, r := range rooms {
		now := d.now()
		if r.Name != "" {
			if !d.tickGroup(ctx, r, me, links, rooms) {
				continue
			}
		} else {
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
		}
		if r.Host == me {
			d.settleDue(ctx, r, me, due)
			if d.TasksReady(r, me) {
				if err := d.releaseSteps(ctx, r, me); err != nil {
					d.deps.Logf("rooms: %s: release steps: %v", r.ID, err)
				}
			}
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

// openLinks are the open chats of two, by the other side.
func openLinks(rooms []roomstore.Room, me string) map[string]roomstore.Room {
	out := map[string]roomstore.Room{}
	for _, r := range rooms {
		if other, ok := partner(r, me); ok && r.Name == "" && r.Closed == nil && opened(r) {
			out[other.Side] = r
		}
	}
	return out
}

// tickGroup holds a group to the links: its host drops a member whose link with it ended, a member's group ends with
// its link to the host, and a removed group goes once no open link could still speak of it. It reports that the group
// is open.
func (d *Domain) tickGroup(ctx context.Context, r roomstore.Room, me string, links map[string]roomstore.Room, rooms []roomstore.Room) bool {
	linked := func(p roomstore.Person) bool { _, ok := links[p.Side]; return ok }
	if r.Removed != nil {
		if !slices.ContainsFunc(r.People, func(p roomstore.Person) bool { return (r.Host == me || p.Side == r.Host) && linked(p) }) {
			d.delete(ctx, r.ID)
		}
		return false
	}
	if r.Closed != nil {
		return false
	}
	if r.Host == me {
		for _, p := range r.People {
			if p.Side != me && p.Left == nil && !linked(p) {
				d.removeMember(ctx, r.ID, me, p.Side)
			}
		}
		return true
	}
	if _, ok := links[r.Host]; ok {
		return true
	}
	by := r.Host
	for _, l := range rooms {
		if _, ok := person(l, r.Host); ok && l.Name == "" && l.ClosedBy != "" {
			by = l.ClosedBy
		}
	}
	d.endGroup(ctx, r.ID, by)
	return false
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
	d.mu.Lock()
	if l := d.rooms[room]; l != nil && l.link != nil {
		l.link.cancel()
	}
	delete(d.rooms, room)
	d.mu.Unlock()
	d.touched()
}

// live is room's state in memory. The caller holds mu.
func (d *Domain) live(room string) *live {
	l := d.rooms[room]
	if l == nil {
		l = &live{newer: make(chan struct{}), looked: map[string]bool{}, peers: map[string]*peer{}}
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

// touched says that something reads differently: to the pages, to the waiting answers and to the loops of the links.
// Each of those sees for itself whether it has something to say: a group's line concerns every link of it.
func (d *Domain) touched() {
	d.notifyLinks()
	d.deps.Changed()
	d.poke() // A capability change can release held host steps.
}

// notifyLinks releases waiting exchanges without scheduling assistant work.
func (d *Domain) notifyLinks() {
	d.mu.Lock()
	if d.news != nil {
		close(d.news)
		d.news = make(chan struct{})
	}
	for _, l := range d.rooms {
		if l.link != nil {
			select {
			case l.link.send <- struct{}{}:
			default:
			}
		}
	}
	d.mu.Unlock()
}

// DrainSync wakes waiting calls and makes subsequent calls answer immediately.
// Each exchange still applies incoming lines and answers from the caller's cursor.
func (d *Domain) DrainSync() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.news != nil {
		close(d.news)
		d.news = nil
	}
}

// ResumeSync lets calls on the successor Hub wait for news again.
func (d *Domain) ResumeSync() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.news == nil {
		d.news = make(chan struct{})
	}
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

// roomStore authorizes queued snapshots against verified domain history
// before the database limits an outbound page.
type roomStore struct {
	Store
	domain *Domain
}

func (d *Domain) store() *roomStore {
	if d.deps.Store == nil {
		return nil
	}
	st := d.deps.Store()
	if st == nil {
		return nil
	}
	return &roomStore{Store: st, domain: d}
}

func (s *roomStore) SyncLines(ctx context.Context, room, member string, after int64, tasks bool) ([]roomstore.Line, error) {
	var anchors []string
	if tasks && member != "" {
		pending, err := s.PendingSteps(ctx, room)
		if err != nil {
			return nil, err
		}
		if pending {
			r, _, err := s.Room(ctx, room)
			if err != nil {
				return nil, err
			}
			anchors, err = s.domain.stepAnchors(ctx, r, member)
			if err != nil {
				return nil, err
			}
		}
	}
	return s.Outgoing(ctx, room, member, after, tasks, anchors)
}

func (d *Domain) stepAnchors(ctx context.Context, r roomstore.Room, me string) ([]string, error) {
	book, err := d.taskBook(ctx, r, me, "")
	if err != nil || book.gap {
		return nil, err
	}
	var ids []string
	for id, t := range book.tasks {
		if t.live() {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (d *Domain) releaseSteps(ctx context.Context, r roomstore.Room, me string) error {
	st := d.store()
	pending, err := st.PendingSteps(ctx, r.ID)
	if err != nil || !pending {
		return err
	}
	anchors, err := d.stepAnchors(ctx, r, me)
	if err != nil || len(anchors) == 0 {
		return err
	}
	changed, err := st.NumberSteps(ctx, r.ID, r.Rev, anchors)
	if err == nil && changed {
		d.touched()
	}
	return err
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
