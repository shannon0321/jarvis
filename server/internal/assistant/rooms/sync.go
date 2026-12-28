package rooms

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// The host's side of an exchange, and what both sides do with a half they hear.

// The budgets of the calls on a room: a burst, then this many per second.
const (
	callBurst, callsPerSecond         = 100, 10 // the member's: clear room above its two a second (callGap)
	strangerBurst, strangersPerSecond = 10, 1   // calls without the link's key: the handshake's, or somebody else's
	lineBurst, linesPerSecond         = 600, 2
	nonceSize                         = 32
)

// pending is a handshake between its two calls on the host.
type pending struct {
	commit string
	nonce  []byte
}

// linkInfo is what a side keeps, sealed, about its link to the other: the proof and the words, and for the caller the
// way there.
type linkInfo struct {
	Key        string   `json:"key"`
	Words      []string `json:"words"`
	Caller     []byte   `json:"caller"` // the caller's nonce
	Host       []byte   `json:"host"`   // the host's nonce
	Addresses  []string `json:"addresses,omitempty"`
	Pin        string   `json:"pin,omitempty"`
	Manager    string   `json:"manager,omitempty"`
	Credential string   `json:"credential,omitempty"`
	Unproven   bool     `json:"unproven,omitempty"` // the handshake's second call did not go through yet
}

func (l linkInfo) to(room string) Link {
	return Link{Addresses: l.Addresses, Pin: l.Pin, Manager: l.Manager, Room: room, Credential: l.Credential}
}

func (d *Domain) seal(l linkInfo) (string, error) {
	raw, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	return d.deps.Sealer.Seal(string(raw))
}

func (d *Domain) openLink(sealed string) (linkInfo, error) {
	var l linkInfo
	plain, err := d.deps.Sealer.Open(sealed)
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal([]byte(plain), &l)
}

// Sync answers the colleague's call on room, after the hub let its credential through.
func (d *Domain) Sync(ctx context.Context, room string, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	var out assistantwire.RoomSync
	if in.V != assistantwire.RoomVersion {
		return out, Fail(assistantwire.CodeRoomInvitation, errors.New("another version of the exchange"))
	}
	if !validID(room, roomPrefix) {
		return out, Fail(assistantwire.CodeRoomUnknown, errors.New("not a room"))
	}
	// A call without the link's key has a small budget of its own, taken before anything is read: whoever has the
	// invitation's credential costs nobody but themselves.
	var key string
	d.with(room, func(l *live) { key = l.key })
	proven := in.Hello == nil && key != "" && subtle.ConstantTimeCompare([]byte(in.Key), []byte(key)) == 1
	if !proven {
		if err := d.afford(room, func(l *live) *allowance { return &l.strangers }, strangerBurst, strangersPerSecond); err != nil {
			return out, err
		}
		if in.Hello == nil && key != "" {
			return out, Fail(assistantwire.CodeRoomKey, errors.New("the key does not match"))
		}
	}
	st := d.store()
	if st == nil {
		return out, errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return out, err
	}
	r, found, err := st.Room(ctx, room)
	if err != nil {
		return out, err
	}
	if in.Hello != nil {
		return d.greet(ctx, r, found && r.Host == me, me, in)
	}
	if !found || r.Host != me {
		return out, Fail(assistantwire.CodeRoomUnknown, errors.New("no such chat here"))
	}
	other, ok := partner(r, me)
	if !ok {
		return out, Fail(assistantwire.CodeRoomKey, errors.New("no handshake came before"))
	}
	if other.Link == "" {
		return out, Fail(assistantwire.CodeRoomClosed, errors.New("the link has ended"))
	}
	link, err := d.openLink(other.Link)
	if err != nil {
		return out, err
	}
	if subtle.ConstantTimeCompare([]byte(in.Key), []byte(link.Key)) != 1 {
		return out, Fail(assistantwire.CodeRoomKey, errors.New("the key does not match"))
	}
	if err := d.afford(room, func(l *live) *allowance { return &l.calls }, callBurst, callsPerSecond); err != nil {
		return out, err
	}
	d.with(room, func(l *live) {
		l.key, l.called = link.Key, d.now()
		if in.Me != nil {
			l.sent.me = "" // a side that sends its profile is sent ours: an answer of ours may have been lost
		}
	})
	if r.Closed == nil && !expired(r, d.now()) {
		if err := d.apply(ctx, r, other.Side, in, false); err != nil {
			return out, err
		}
		if r, found, err = st.Room(ctx, room); err != nil {
			return out, err
		}
	}
	if !found || r.Closed != nil || expired(r, d.now()) {
		d.hear(room) // the other side hears it now
		return compose(half{mine: me, closed: true}, d.deps.Guard), nil
	}
	have := int64(0)
	if f := frameOf(in, room); f != nil {
		have = f.Have
	}
	return d.answer(ctx, room, me, have, in.Wait)
}

// afford takes one call of a budget of room.
func (d *Domain) afford(room string, budget func(*live) *allowance, burst, perSecond float64) error {
	got := 0
	d.with(room, func(l *live) { got = budget(l).take(d.now(), 1, burst, perSecond) })
	if got == 0 {
		return Fail(assistantwire.CodeRoomBusy, errors.New("too many calls"))
	}
	return nil
}

// greet answers one of the two calls of the handshake. ours: the room is here and we host it.
func (d *Domain) greet(ctx context.Context, r roomstore.Room, ours bool, me string, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	var out assistantwire.RoomSync
	if !ours {
		return out, Fail(assistantwire.CodeRoomExpired, errors.New("no such invitation any more"))
	}
	if r.Closed != nil {
		return out, Fail(assistantwire.CodeRoomClosed, errors.New("the invitation was taken back"))
	}
	if expired(r, d.now()) {
		d.poke() // Tick ends its credential and deletes it
		return out, Fail(assistantwire.CodeRoomExpired, errors.New("the invitation is older than a day"))
	}
	other, taken := partner(r, me)
	var link linkInfo
	if taken {
		if other.Link == "" {
			return out, Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used"))
		}
		var err error
		if link, err = d.openLink(other.Link); err != nil {
			return out, err
		}
	}
	h := in.Hello
	if h.Nonce == "" {
		return d.commit(ctx, r, me, h.Commit, taken, link)
	}
	nonce, err := hex.DecodeString(h.Nonce)
	if err != nil || len(nonce) != nonceSize || !validID(h.Side, sidePrefix) || h.Side == me {
		return out, Fail(assistantwire.CodeRoomInvitation, errors.New("a malformed handshake"))
	}
	mine, _ := person(r, me)
	if taken {
		if !bytes.Equal(link.Caller, nonce) || other.Side != h.Side {
			return out, Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used"))
		}
		return compose(half{mine: me, agreed: mine.Agreed != nil}, d.deps.Guard), nil // its answer was lost
	}
	var p *pending
	d.with(r.ID, func(l *live) { p = l.pending })
	if p == nil || p.commit != commitment(nonce) {
		return out, Fail(assistantwire.CodeRoomKey, errors.New("the nonce does not fit the commitment"))
	}
	if connected, err := d.connectedWith(ctx, h.Side, r.ID); err != nil || connected {
		return out, cmpErr(err, Fail(assistantwire.CodeRoomConnected, errors.New("connected with this side already")))
	}
	key, words := secrets(p.nonce, nonce, r.ID, me, h.Side)
	sealed, err := d.seal(linkInfo{Key: key, Words: words, Caller: nonce, Host: p.nonce})
	if err != nil {
		return out, err
	}
	var profile assistantwire.RoomProfile
	if in.Me != nil {
		profile = theirProfile(*in.Me)
	}
	joined, err := d.store().Join(ctx, r.ID, roomstore.Person{Side: h.Side, Profile: profileJSON(profile), Link: sealed})
	if err != nil || !joined {
		return out, cmpErr(err, Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used")))
	}
	d.with(r.ID, func(l *live) { l.pending, l.key = nil, key })
	d.touched(r.ID)
	return compose(half{mine: me}, d.deps.Guard), nil
}

// commit answers the handshake's first call with our nonce, side and profile. A caller that lost the answer to its
// second call may start over with the same nonce.
func (d *Domain) commit(ctx context.Context, r roomstore.Room, me, commit string, taken bool, link linkInfo) (assistantwire.RoomSync, error) {
	var out assistantwire.RoomSync
	if len(commit) != 64 || !isHex(commit) {
		return out, Fail(assistantwire.CodeRoomInvitation, errors.New("a malformed handshake"))
	}
	profile, err := d.deps.Me(ctx)
	if err != nil {
		return out, Fail(assistantwire.CodeRoomUnreachable, err)
	}
	var nonce []byte
	if taken {
		if link.Caller == nil || commitment(link.Caller) != commit {
			return out, Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used"))
		}
		nonce = link.Host
	} else {
		if nonce, err = d.random(nonceSize); err != nil {
			return out, err
		}
		d.with(r.ID, func(l *live) { l.pending = &pending{commit: commit, nonce: nonce} })
	}
	return compose(half{mine: me, hello: &assistantwire.RoomHello{Nonce: hex.EncodeToString(nonce), Side: me}, me: &profile}, d.deps.Guard), nil
}

// connectedWith reports that a room with side, other than except, is not closed: one link to a side at a time.
func (d *Domain) connectedWith(ctx context.Context, side, except string) (bool, error) {
	rooms, err := d.store().Rooms(ctx)
	return slices.ContainsFunc(rooms, func(r roomstore.Room) bool {
		_, has := person(r, side)
		return has && r.ID != except && r.Closed == nil
	}), err
}

// cmpErr is err when there is one, else fallback.
func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// answer is the host's half for a member that has the lines up to have. With wait it comes when there is news, and
// within busyAnswer while somebody is at work, so that what they are at stays fresh. Only the newest call of a room
// waits: an older one is answered at once.
func (d *Domain) answer(ctx context.Context, room, me string, have int64, wait int) (assistantwire.RoomSync, error) {
	wait = min(max(wait, 0), assistantwire.RoomWaitMax)
	began := d.now()
	stopping := d.background().Done()
	turn := 0
	if wait > 0 {
		d.with(room, func(l *live) {
			l.waiter++
			turn = l.waiter
		})
		d.signal(room) // an older waiting call looks again, and answers
	}
	for {
		var news chan struct{}
		newer := false
		d.with(room, func(l *live) { news, newer = l.news, turn != l.waiter })
		h, fresh, err := d.hostHalf(ctx, room, me, have)
		if err != nil {
			return assistantwire.RoomSync{}, err
		}
		until := began.Add(time.Duration(wait) * time.Second)
		if busy := began.Add(busyAnswer); d.atWork(room) && busy.Before(until) {
			until = busy
		}
		now := d.now()
		if !fresh && !newer && now.Before(until) {
			select {
			case <-ctx.Done():
				return assistantwire.RoomSync{}, ctx.Err()
			case <-news:
				continue
			case <-d.deps.Clock.After(until.Sub(now)):
				continue
			case <-stopping: // the manager restarts: answer what there is
			}
		}
		d.delivered(room, h)
		return compose(h, d.deps.Guard), nil
	}
}

// hostHalf is what the host would answer now, and whether that is news to the member.
func (d *Domain) hostHalf(ctx context.Context, room, me string, have int64) (half, bool, error) {
	r, found, err := d.store().Room(ctx, room)
	if err != nil {
		return half{}, false, err
	}
	if !found || r.Closed != nil {
		return half{mine: me, closed: true}, true, nil
	}
	var told sent
	d.with(room, func(l *live) { told = l.sent })
	h, err := d.outgoing(ctx, r, me, have)
	return h, len(h.lines) > 0 || h.me != nil || h.agreed != told.agreed || h.now != told.now, err
}

// outgoing is our half about an open or comparing room, the one the other side lacks: the host's numbered lines after
// have, or a member's own that have no number yet, and what of ours it was not sent.
func (d *Domain) outgoing(ctx context.Context, r roomstore.Room, me string, have int64) (half, error) {
	st := d.store()
	mine, _ := person(r, me)
	h := half{mine: me, agreed: mine.Agreed != nil, room: r.ID}
	var err error
	if h.have, err = st.Last(ctx, r.ID); err != nil {
		return h, err
	}
	switch {
	case !opened(r): // lines cross only once both owners agreed
	case r.Host == me:
		h.lines, err = st.After(ctx, r.ID, max(have, 0), assistantwire.RoomCallLines)
	default:
		h.lines, err = st.Unsent(ctx, r.ID, me, assistantwire.RoomCallLines)
	}
	d.with(r.ID, func(l *live) { h.now = l.mine })
	h.me = d.profileNews(ctx, r, me)
	return h, err
}

// profileNews is our profile when the other side was not sent it as it is now; it is kept on our row too.
func (d *Domain) profileNews(ctx context.Context, r roomstore.Room, me string) *assistantwire.RoomProfile {
	p, err := d.deps.Me(ctx)
	if err != nil {
		return nil // what was sent holds
	}
	p = theirProfile(p)
	raw := profileJSON(p)
	var last string
	d.with(r.ID, func(l *live) { last = l.sent.me })
	if string(raw) == last {
		return nil
	}
	if mine, ok := person(r, me); ok && !bytes.Equal(mine.Profile, raw) {
		changed, err := d.store().SetProfile(ctx, r.ID, me, raw)
		if err != nil {
			d.deps.Logf("rooms: %s: %v", r.ID, err)
		} else if changed {
			d.deps.Changed()
		}
	}
	return &p
}

func profileJSON(p assistantwire.RoomProfile) json.RawMessage {
	raw, _ := json.Marshal(p)
	return raw
}

// delivered notes what of ours the other side was just sent.
func (d *Domain) delivered(room string, h half) {
	d.with(room, func(l *live) {
		l.sent.agreed, l.sent.now = h.agreed, h.now
		if h.me != nil {
			l.sent.me = string(profileJSON(*h.me))
		}
	})
}

// atWork reports that somebody's assistant is at work in room.
func (d *Domain) atWork(room string) bool {
	working := false
	d.with(room, func(l *live) { working = l.mine != "" || l.theirs != "" && d.now().Sub(l.theirAt) < nowLife })
	return working
}

// apply keeps what a colleague's half says about room r, bounded. fromHost: the host's, whose lines have numbers.
func (d *Domain) apply(ctx context.Context, r roomstore.Room, them string, in assistantwire.RoomSync, fromHost bool) error {
	room, rev := r.ID, r.Rev
	st := d.store()
	me, err := d.self(ctx)
	if err != nil {
		return err
	}
	if in.Me != nil {
		if _, err := st.SetProfile(ctx, room, them, profileJSON(theirProfile(*in.Me))); err != nil {
			return err
		}
	}
	if in.Agreed {
		if _, err := st.Agree(ctx, room, them, d.now()); err != nil {
			return err
		}
	}
	r, found, err := st.Room(ctx, room)
	if err != nil || !found {
		return err
	}
	frame := frameOf(in, room)
	changed := false // what a page shows without a new rev
	if frame != nil {
		now := theirNow(frame.Now)
		d.with(room, func(l *live) {
			changed = l.theirs != now
			l.theirs, l.theirAt = now, d.now()
		})
	}
	if opened(r) && r.Closed == nil {
		if r.Host == me {
			d.connected(ctx, r, me)
		}
		if frame != nil {
			if err := d.take(ctx, r, me, them, frame.Lines, fromHost); err != nil {
				return err
			}
		}
	}
	if in.Closed {
		d.ended(ctx, r, them)
		return nil
	}
	after, found, err := st.Room(ctx, room)
	if err != nil || !found {
		return err
	}
	if changed || after.Rev != rev {
		d.touched(room)
	}
	d.tell(room)
	return nil
}

// take keeps the lines of a half: from a member, its own, which the host numbers; from the host, the numbered ones. A
// line a person of theirs wrote tells the owner.
func (d *Domain) take(ctx context.Context, r roomstore.Room, me, them string, lines []assistantwire.RoomLine, fromHost bool) error {
	if len(lines) > assistantwire.RoomCallLines {
		lines = lines[:assistantwire.RoomCallLines]
	}
	if !fromHost {
		n := 0
		d.with(r.ID, func(l *live) { n = l.lines.take(d.now(), len(lines), lineBurst, linesPerSecond) })
		lines = lines[:n]
	}
	var kept []roomstore.Line
	now := d.now()
	for _, in := range lines {
		if fromHost && in.Side == me {
			if validID(in.ID, linePrefix) && in.Seq > 0 { // of a line of ours only the number counts
				kept = append(kept, roomstore.Line{ID: in.ID, Seq: in.Seq, Side: me})
			}
			continue
		}
		l, ok := theirLine(in, now)
		if !ok {
			continue
		}
		if fromHost {
			if _, known := person(r, in.Side); !known || l.Seq == 0 {
				continue
			}
			l.Side = in.Side
		} else {
			if l.Kind == assistantwire.RoomKindEvent {
				continue // events are the host's
			}
			l.Side, l.Seq = them, 0
		}
		kept = append(kept, l)
	}
	if len(kept) == 0 {
		return nil
	}
	var added []roomstore.Line
	var err error
	if fromHost {
		added, err = d.store().Follow(ctx, r.ID, me, kept)
	} else {
		added, err = d.store().Receive(ctx, r.ID, kept)
	}
	if err != nil {
		return err
	}
	for _, l := range added {
		switch {
		case l.Kind != assistantwire.RoomKindSaid:
		case !l.Assistant:
			d.notify(ctx, r, l)
		case !fromHost:
			d.stopped(ctx, r, me, l.Side)
		}
	}
	return nil
}

// notify tells the owner of a line a colleague wrote themselves, unless the room is muted.
func (d *Domain) notify(ctx context.Context, r roomstore.Room, l roomstore.Line) {
	if r.Muted {
		return
	}
	me, err := d.self(ctx)
	if err != nil {
		return
	}
	room, err := d.view(ctx, r, me)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", r.ID, err)
		return
	}
	line, ok := publicLine(l, false, d.deps.Guard)
	if ok {
		d.spawn(func() { d.deps.Notify(d.background(), room, line) })
	}
}

// connected writes the host's line that both owners agreed, once.
func (d *Domain) connected(ctx context.Context, r roomstore.Room, me string) {
	d.event(ctx, r.ID, me, assistantwire.RoomConnected, eventID(r.ID, assistantwire.RoomConnected))
}

// stopped writes the host's line that the assistants stopped answering each other, after an assistant's line of side by,
// once until a person writes.
func (d *Domain) stopped(ctx context.Context, r roomstore.Room, me, by string) {
	receiver := me
	if by == me {
		other, ok := partner(r, me)
		if !ok {
			return
		}
		receiver = other.Side
	}
	talk, err := d.store().Talk(ctx, r.ID, talkLines)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", r.ID, err)
		return
	}
	if stops(talk, receiver) {
		d.event(ctx, r.ID, me, assistantwire.RoomStopped, eventID(r.ID, assistantwire.RoomStopped+":"+lastPersonLine(talk)))
	}
}

func (d *Domain) event(ctx context.Context, room, me, what, id string) {
	body, _ := json.Marshal(assistantwire.RoomEventBody{What: what})
	_, added, err := d.store().Write(ctx, roomstore.Line{ID: id, Room: room, Kind: assistantwire.RoomKindEvent, Side: me,
		Body: body, At: d.now()}, true)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
	} else if added {
		d.touched(room)
	}
}

// ended is a link's end from the other side: the room is closed in their name, and our half of the link goes.
func (d *Domain) ended(ctx context.Context, r roomstore.Room, them string) {
	st := d.store()
	if _, err := st.Close(ctx, r.ID, them, d.now()); err != nil {
		d.deps.Logf("rooms: %s: %v", r.ID, err)
		return
	}
	me, err := d.self(ctx)
	if err != nil {
		return
	}
	if r.Host == me {
		d.hear(r.ID) // the member said so
	} else {
		d.unlink(ctx, r.ID, them)
	}
	d.touched(r.ID)
}
