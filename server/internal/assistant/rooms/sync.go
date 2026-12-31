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
		return d.greet(ctx, r, found && r.Host == me && r.Name == "", me, in)
	}
	if !found || r.Host != me || r.Name != "" {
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
	d.with(room, func(l *live) { l.key, l.called = link.Key, d.now() })
	if in.Me != nil {
		d.forget(other.Side) // a side that sends its profile is sent ours and its groups again: an answer may be lost
	}
	if r.Closed == nil && !expired(r, d.now()) {
		if err := d.apply(ctx, r, other.Side, in, false, d.exchangeOrder(room, other.Side)); err != nil {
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
	return d.answer(ctx, room, me, &in)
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
	joined, err := d.store().Join(ctx, r.ID, roomstore.Person{Side: h.Side, Profile: profileJSON(profile), Link: sealed,
		Groups: in.Groups})
	if err != nil || !joined {
		return out, cmpErr(err, Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used")))
	}
	d.with(r.ID, func(l *live) { l.pending, l.key = nil, key })
	d.touched()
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

// connectedWith reports that a chat of two with side, other than except, is not closed: one link to a side at a time.
func (d *Domain) connectedWith(ctx context.Context, side, except string) (bool, error) {
	rooms, err := d.store().Rooms(ctx)
	return slices.ContainsFunc(rooms, func(r roomstore.Room) bool {
		_, has := person(r, side)
		return has && r.Name == "" && r.ID != except && r.Closed == nil
	}), err
}

// cmpErr is err when there is one, else fallback.
func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// answer is the host's half of the link room for a member that spoke of the rooms asked. With wait it comes when there
// is news in any of them, and within busyAnswer while somebody is at work, so that what they are at stays fresh. Only
// the newest call of a link waits: an older one is answered at once.
func (d *Domain) answer(ctx context.Context, room, me string, request *assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	var none assistantwire.RoomSync
	wait := min(max(request.Wait, 0), assistantwire.RoomWaitMax)
	began := d.now()
	stopping := d.background().Done()
	turn := 0
	if wait > 0 {
		d.with(room, func(l *live) {
			l.waiter++
			turn = l.waiter
			close(l.newer) // an older waiting call looks again, and answers
			l.newer = make(chan struct{})
		})
	}
	for {
		var changes, newer <-chan struct{}
		var superseded bool
		d.with(room, func(l *live) {
			changes, newer, superseded = d.news, l.newer, turn != l.waiter
		})
		r, found, err := d.store().Room(ctx, room)
		if err != nil {
			return none, err
		}
		if !found || r.Closed != nil {
			return compose(half{mine: me, closed: true}, d.deps.Guard), nil
		}
		out, err := d.outgoing(ctx, r, me, request)
		if err != nil {
			return none, err
		}
		until := began.Add(time.Duration(wait) * time.Second)
		if busy := began.Add(busyAnswer); out.busy && busy.Before(until) {
			until = busy
		}
		now := d.now()
		if changes != nil && !out.news && !superseded && now.Before(until) {
			select {
			case <-ctx.Done():
				return none, ctx.Err()
			case <-changes:
				continue
			case <-newer:
				continue
			case <-d.deps.Clock.After(until.Sub(now)):
				continue
			case <-stopping: // the manager restarts: answer what there is
			}
		}
		reply, err := d.pack(ctx, out.half)
		if err != nil {
			return none, err
		}
		other, _ := partner(r, me)
		d.delivered(room, other.Side, out.half, reply)
		return reply, nil
	}
}

// profileNews is our profile when them was not sent it as it is now; our own rows keep it too, in the link and in the
// groups we are in. It says when it changed, so that an older one that is read late never replaces it.
func (d *Domain) profileNews(ctx context.Context, link roomstore.Room, me, them string) *assistantwire.RoomProfile {
	p, err := d.deps.Me(ctx)
	if err != nil {
		return nil // what was sent holds
	}
	p = theirProfile(p)
	mine, ok := person(link, me)
	var kept assistantwire.RoomProfile
	_ = json.Unmarshal(mine.Profile, &kept)
	if p.At = kept.At; p != kept {
		p.At = max(d.now().UnixMilli(), kept.At+1)
	}
	raw := profileJSON(p)
	var last string
	d.with(link.ID, func(l *live) { last = l.peer(them).told.me })
	if string(raw) == last {
		return nil
	}
	if ok && !bytes.Equal(mine.Profile, raw) {
		d.keepOwnProfile(ctx, me, raw)
	}
	return &p
}

// keepOwnProfile puts our profile on our own row of every room.
func (d *Domain) keepOwnProfile(ctx context.Context, me string, raw json.RawMessage) {
	rooms, err := d.store().Rooms(ctx)
	if err != nil {
		d.deps.Logf("rooms: %v", err)
		return
	}
	changed := false
	for _, r := range rooms {
		if mine, ok := person(r, me); ok && !bytes.Equal(mine.Profile, raw) {
			did, err := d.store().SetProfile(ctx, r.ID, me, raw)
			if err != nil {
				d.deps.Logf("rooms: %s: %v", r.ID, err)
			}
			changed = changed || did
		}
	}
	if changed {
		d.touched()
	}
}

func profileJSON(p assistantwire.RoomProfile) json.RawMessage {
	raw, _ := json.Marshal(p)
	return raw
}

// apply keeps what a colleague's half says over the link room r, bounded: of the link itself and of the groups it
// carries. fromHost: the link host's, whose lines of that room have numbers.
func (d *Domain) apply(ctx context.Context, r roomstore.Room, them string, in assistantwire.RoomSync, fromHost bool, order uint64) error {
	// Budget the whole half before applying any of its frames. Each line's
	// decoded bytes and file count are checked by describe on receipt.
	attached := false
	count, size, reactions := 0, 0, 0
	for _, frame := range in.Rooms {
		reactions += len(frame.Reactions)
		if reactions > assistantwire.RoomCallLines {
			return badRequest(errors.New("room reaction budget exceeded"))
		}
		for _, line := range frame.Lines {
			count++
			size += len(line.Body)
			if count > assistantwire.RoomCallLines || size > assistantwire.RoomCallBytes {
				return badRequest(errors.New("room line budget exceeded"))
			}
			if len(line.Attachments) == 0 {
				continue
			}
			if attached {
				return errFilesTooLarge
			}
			attached = true
		}
	}
	room, rev := r.ID, r.Rev
	st := d.store()
	me, err := d.self(ctx)
	if err != nil {
		return err
	}
	if in.Me != nil {
		if err := d.keepTheirProfile(ctx, room, me, them, profileJSON(theirProfile(*in.Me))); err != nil {
			return err
		}
	}
	if in.Agreed {
		if _, err := st.Agree(ctx, room, them, d.now()); err != nil {
			return err
		}
	}
	if p, ok := person(r, them); ok && p.Groups != in.Groups {
		if _, err := st.SetGroups(ctx, room, them, in.Groups); err != nil {
			return err
		}
	}
	r, found, err := st.Room(ctx, room)
	if err != nil || !found {
		return err
	}
	frame := frameOf(in, room)
	d.observeFrame(r, them, order, in.RoomTasksV1, frame)
	if !in.Groups || !in.RoomTasksV1 {
		d.forgetTaskGroups(room, them, order)
	}
	if opened(r) && r.Closed == nil {
		if r.Host == me {
			d.connected(ctx, r, me)
		}
		if frame != nil {
			if err := d.takeFrame(ctx, r, me, them, *frame, fromHost, in.RoomTasksV1); err != nil {
				return err
			}
		}
		if in.Groups && !in.Closed {
			for _, f := range in.Rooms[:min(len(in.Rooms), framesMax)] {
				if f.ID != room {
					if err := d.applyGroup(ctx, r, me, them, f, order, in.RoomTasksV1); err != nil {
						return err
					}
				}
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
	if after.Rev != rev {
		d.touched()
		d.tell(room)
	}
	return nil
}

// keepTheirProfile puts them's profile on their row of the link room and of every group we host with them; a group of
// theirs brings its own.
func (d *Domain) keepTheirProfile(ctx context.Context, link, me, them string, raw json.RawMessage) error {
	st := d.store()
	if _, err := st.SetProfile(ctx, link, them, raw); err != nil {
		return err
	}
	rooms, err := st.Rooms(ctx)
	if err != nil {
		return err
	}
	for _, g := range rooms {
		if p, ok := person(g, them); ok && g.Name != "" && g.Host == me && !bytes.Equal(p.Profile, raw) {
			changed, err := st.SetProfile(ctx, g.ID, them, raw)
			if err != nil {
				return err
			}
			if changed {
				d.touched()
			}
		}
	}
	return nil
}

// takeFrame keeps the lines of a frame, then what the assistants are at: one at rest has its reply here by then. A host
// speaks of everybody, a member of its own.
func (d *Domain) takeFrame(ctx context.Context, r roomstore.Room, me, them string, frame assistantwire.RoomFrame, fromHost, capable bool) error {
	doings := map[string]string{them: theirNow(frame.Now)}
	d.with(r.ID, func(l *live) {
		// Noted before the lines are kept: a frame for another member can read them from then on (fill).
		if p := l.peer(them); doings[them] != "" {
			p.ends = ""
		} else if n := len(frame.Lines); n > 0 {
			p.ends = frame.Lines[n-1].ID
		}
	})
	added, err := d.take(ctx, r, me, them, frame.Lines, fromHost, capable)
	if err != nil {
		return err
	}
	if fromHost {
		for _, o := range frame.Others {
			if o.Side != them {
				doings[o.Side] = theirNow(o.Doing)
			}
		}
	}
	changed := false // what a page shows without a new rev
	d.with(r.ID, func(l *live) {
		for _, p := range r.People {
			if p.Side == them || fromHost && p.Side != me {
				peer := l.peer(p.Side)
				changed = changed || peer.doing != doings[p.Side]
				peer.doing, peer.at = doings[p.Side], d.now()
			}
		}
	})
	if changed {
		d.touched()
	}
	if err := d.arrived(ctx, r, me, added, fromHost); err != nil {
		return err
	}
	return d.takeReactions(ctx, r, me, them, frame)
}

// take keeps the lines of a frame of r: from a member them, its own, which the host numbers; from the host, the numbered
// ones. It answers those that are new here.
func (d *Domain) take(ctx context.Context, r roomstore.Room, me, them string, lines []assistantwire.RoomLine, fromHost, capable bool) ([]roomstore.Line, error) {
	if !fromHost {
		n := 0
		d.with(r.ID, func(l *live) { n = l.peer(them).lines.take(d.now(), len(lines), lineBurst, linesPerSecond) })
		lines = lines[:n]
	}
	var kept []roomstore.Line
	ready := capable && (fromHost || d.TasksReady(r, me))
	now := d.now()
	for _, in := range lines {
		// A downgraded host can replay committed history. Validate those
		// moves as usual without enabling proposals or advancing over gaps.
		history := fromHost && in.Seq > 0 && in.Kind == assistantwire.RoomKindRoomTask
		if !history && (!ready || !fromHost && in.Side != them) && needsTasks(in.Kind, in.Body) {
			continue
		}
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
			// In a group the host says who wrote what; a side we know nothing more of may have left before we joined.
			_, known := person(r, in.Side)
			if l.Seq == 0 || !known && (r.Name == "" || !validID(in.Side, sidePrefix)) {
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
	switch {
	case len(kept) == 0:
		return nil, nil
	case fromHost:
		return d.store().Follow(ctx, r.ID, me, kept)
	}
	return d.store().Receive(ctx, r.ID, kept)
}

// arrived is what follows lines that are new here: one a person of theirs wrote tells the owner, and a host looks at how
// its questions stand.
func (d *Domain) arrived(ctx context.Context, r roomstore.Room, me string, added []roomstore.Line, fromHost bool) error {
	questions := false
	for _, l := range added {
		if personsLine(l) {
			d.notify(ctx, r, l)
		}
		questions = questions || l.Kind == assistantwire.RoomKindAsk || l.Kind == assistantwire.RoomKindAnswer
	}
	if !fromHost && questions {
		if fresh, found, err := d.store().Room(ctx, r.ID); err != nil || !found {
			return err
		} else {
			d.settle(ctx, fresh, me)
			d.poke() // the loop plans when the next question runs out
		}
	}
	return nil
}

// notify tells the owner of a line a colleague wrote themselves, unless the room is muted; in a group only when it names
// our owner.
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
	if room.Group() {
		to := addressed(l, lineText(l))
		if !slices.Contains(to.humans, me) && !namedBy(fold(to.plain), room.Me.Name) {
			return
		}
	}
	line, ok := publicLine(l, false, false, d.deps.Guard)
	if ok {
		d.spawn(func() { d.deps.Notify(d.background(), room, line) })
	}
}

// connected writes the host's line that both owners agreed, once.
func (d *Domain) connected(ctx context.Context, r roomstore.Room, me string) {
	d.event(ctx, r.ID, me, assistantwire.RoomEventBody{What: assistantwire.RoomConnected},
		eventID(r.ID, assistantwire.RoomConnected))
}

// event writes the host's line of what happened, once by its id.
func (d *Domain) event(ctx context.Context, room, me string, body assistantwire.RoomEventBody, id string) {
	raw, _ := json.Marshal(body)
	_, added, err := d.store().Write(ctx, roomstore.Line{ID: id, Room: room, Kind: assistantwire.RoomKindEvent, Side: me,
		Body: raw, At: d.now()}, true)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
	} else if added {
		d.touched()
	}
}

// ended is a link's end from the other side: the room is closed in their name, our half of the link goes, and the
// groups follow (Tick).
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
	d.touched()
	d.poke()
}
