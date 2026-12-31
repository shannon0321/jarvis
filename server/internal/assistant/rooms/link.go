package rooms

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// The member's side: taking an invitation and calling the host.

// callGap is the least time between two calls of one kind on a link, so that a busy host or assistant cannot make the
// member call faster than the host allows.
const callGap = time.Second

// loops are the two calls of a member's link: one that waits for the host's news, and one that brings ours.
type loops struct {
	send   chan struct{}
	cancel context.CancelFunc
}

// ends are the codes a host's refusal carries when the link is over.
var ends = []string{assistantwire.CodeRoomClosed, assistantwire.CodeRoomUnknown, assistantwire.CodeRoomKey}

// refuses are the codes of a handshake's refusal for good.
var refuses = append([]string{assistantwire.CodeRoomTaken, assistantwire.CodeRoomExpired, assistantwire.CodeRoomConnected,
	assistantwire.CodeRoomInvitation}, ends...)

// keep starts the loops of a member's link while Run runs, once.
func (d *Domain) keep(room string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.live(room)
	if d.run == nil || d.ending || l.link != nil {
		return
	}
	ctx, cancel := context.WithCancel(d.run)
	l.link = &loops{send: make(chan struct{}, 1), cancel: cancel}
	d.wg.Add(2)
	go d.listen(ctx, room, l.link)
	go d.speak(ctx, room, l.link)
}

// send asks the speaking loop to bring what we have.
func (d *Domain) send(room string) {
	d.with(room, func(l *live) {
		if l.link != nil {
			select {
			case l.link.send <- struct{}{}:
			default:
			}
		}
	})
}

// listen keeps one call waiting for the host's news; after a failure it tries again after 1, 2, 4 … 60 seconds.
func (d *Domain) listen(ctx context.Context, room string, ls *loops) {
	defer d.wg.Done()
	defer func() {
		ls.cancel()
		d.with(room, func(l *live) {
			if l.link == ls {
				l.link = nil
			}
		})
	}()
	backoff := time.Second
	for ctx.Err() == nil {
		began, wait := d.now(), assistantwire.RoomWaitMax
		d.with(room, func(l *live) {
			if !l.failing.IsZero() {
				wait = 0 // after a failure, a call that comes back at once says whether the host is there
			}
		})
		done, err := d.Exchange(ctx, room, wait)
		var pause time.Duration
		switch {
		case done:
			return
		case err != nil:
			pause, backoff = backoff, min(2*backoff, time.Minute)
			var f *Failure
			if errors.As(err, &f) {
				pause = max(pause, f.After)
			}
		default:
			backoff = time.Second
			d.send(room) // what waited goes now that the host answers
			if wait > 0 {
				pause = callGap - d.now().Sub(began)
			}
		}
		if !d.sleep(ctx, pause) {
			return
		}
	}
}

// sleep waits for pause; false when ctx ended.
func (d *Domain) sleep(ctx context.Context, pause time.Duration) bool {
	if pause <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-d.deps.Clock.After(pause):
		return true
	}
}

// speak brings what we have without waiting, when there is something to bring and the host answers.
func (d *Domain) speak(ctx context.Context, room string, ls *loops) {
	defer d.wg.Done()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ls.send:
		}
		if !d.unsaid(ctx, room) {
			continue
		}
		if !d.sleep(ctx, callGap-d.now().Sub(last)) {
			return
		}
		last = d.now()
		done, err := d.Exchange(ctx, room, 0)
		if done {
			ls.cancel()
			return
		}
		if err == nil {
			d.send(room) // what did not fit, and what the answer asked of us, follows
		}
	}
}

// unsaid reports that a link that goes through has something of ours the host was not sent.
func (d *Domain) unsaid(ctx context.Context, room string) bool {
	failing := false
	d.with(room, func(l *live) { failing = !l.failing.IsZero() })
	me, err := d.self(ctx)
	if failing || err != nil {
		return false
	}
	r, found, err := d.store().Room(ctx, room)
	if err != nil || !found {
		return false
	}
	if r.Closed != nil {
		return true
	}
	out, err := d.outgoing(ctx, r, me, nil)
	return err == nil && out.news
}

// Exchange makes one call on the link of a chat of two this side joined, which carries its groups too, and takes the
// host's answer; wait is how long the answer may wait for news. done: there is no link to keep. The link's loops call
// it.
func (d *Domain) Exchange(ctx context.Context, room string, wait int) (done bool, err error) {
	st := d.store()
	if st == nil {
		return false, errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return false, err
	}
	r, found, err := st.Room(ctx, room)
	if err != nil {
		return false, err
	}
	host, ok := partner(r, me)
	if !found || r.Name != "" || r.Host == me || !ok || host.Link == "" {
		return true, nil
	}
	link, err := d.openLink(host.Link)
	if err != nil {
		return false, err
	}
	if link.Unproven && r.Closed == nil {
		if err := d.prove(ctx, r, me, link); slices.Contains(refuses, CodeOf(err)) {
			d.ended(ctx, r, host.Side)
			return true, nil
		} else if err != nil {
			d.failed(room, host.Side, err)
			return false, err
		}
	}
	h := half{mine: me, closed: true} // the last word, told once
	closing := r.Closed != nil
	if closing && r.ClosedBy != me {
		d.unlink(ctx, room, host.Side)
		return true, nil
	}
	if !closing {
		ours, err := d.outgoing(ctx, r, me, nil)
		if err != nil {
			return false, err
		}
		h = ours.half
		h.wait = wait
	}
	h.key = link.Key
	sent, err := d.pack(ctx, h)
	if err != nil {
		return false, err
	}
	order := d.exchangeOrder(room, host.Side)
	out, err := d.call(ctx, link.to(room), sent)
	if err != nil {
		if slices.Contains(ends, CodeOf(err)) {
			d.ended(ctx, r, host.Side)
			return true, nil
		}
		if ctx.Err() == nil {
			if CodeOf(err) != assistantwire.CodeRoomBusy {
				d.observeFrame(r, host.Side, order, false, nil)
				d.forgetTaskGroups(room, host.Side, order)
			}
			d.failed(room, host.Side, err)
		}
		return false, err
	}
	d.reached(room, host.Side, h, sent)
	if closing {
		d.unlink(ctx, room, host.Side)
		d.poke() // a removed room goes now that the host was told
		return true, nil
	}
	if out.Closed {
		// The host learns that this side heard it, so the link's credential can end now.
		_, _ = d.call(ctx, link.to(room), compose(half{mine: me, key: link.Key, closed: true}, d.deps.Guard))
	}
	if err := d.apply(ctx, r, host.Side, out, true, order); err != nil {
		return false, err
	}
	return out.Closed, nil
}

// call is one call to the host, whose answer is of this version.
func (d *Domain) call(ctx context.Context, link Link, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	out, err := d.deps.Call(ctx, link, in)
	if err == nil && out.V != assistantwire.RoomVersion {
		err = Fail(assistantwire.CodeRoomUnreachable, errors.New("the answer is of another version"))
	}
	return out, err
}

// failed notes that the host could not be reached. A host that says it is called too often is there: the link waits,
// and it is not away.
func (d *Domain) failed(room, host string, err error) {
	if CodeOf(err) == assistantwire.CodeRoomBusy {
		return
	}
	first := false
	d.with(room, func(l *live) {
		if first = l.failing.IsZero(); first {
			l.failing = d.now()
		}
		l.peer(host).told.me = "" // sent again with the next call, which asks for theirs
	})
	if first {
		d.touched()
	}
}

// reached notes that a call of the link went through with h, which left as sent.
func (d *Domain) reached(room, host string, h half, sent assistantwire.RoomSync) {
	back := false
	d.with(room, func(l *live) {
		back = !l.failing.IsZero()
		l.failing = time.Time{}
	})
	d.delivered(room, host, h, sent)
	if back {
		d.touched()
	}
}

// prove is the handshake's second call: it shows our nonce, side and profile.
func (d *Domain) prove(ctx context.Context, r roomstore.Room, me string, link linkInfo) error {
	profile, err := d.deps.Me(ctx)
	if err != nil {
		return Fail(assistantwire.CodeRoomUnreachable, err)
	}
	hello := &assistantwire.RoomHello{Nonce: hex.EncodeToString(link.Caller), Side: me}
	if _, err := d.call(ctx, link.to(r.ID), compose(half{mine: me, hello: hello, me: &profile}, d.deps.Guard)); err != nil {
		return err
	}
	link.Unproven = false
	sealed, err := d.seal(link)
	if err != nil {
		return err
	}
	return d.store().SetLink(ctx, r.ID, r.Host, sealed)
}

// named is our profile as a colleague sees it, which must have both names to make or take an invitation.
func (d *Domain) named(ctx context.Context) (assistantwire.RoomProfile, error) {
	p, err := d.deps.Me(ctx)
	if err != nil {
		return p, Fail(assistantwire.CodeRoomUnreachable, err)
	}
	if p = theirProfile(p); p.Name == "" || p.Assistant == "" {
		return p, Fail(assistantwire.CodeRoomNames, errNameless)
	}
	return p, nil
}

// join takes a colleague's invitation: the two calls of the handshake, and the room.
func (d *Domain) join(ctx context.Context, invitation string) (string, error) {
	inv, err := readInvitation(invitation)
	if err != nil {
		return "", err
	}
	st := d.store()
	if st == nil {
		return "", errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return "", err
	}
	busy := false
	d.mu.Lock()
	busy, d.joining[inv.Room] = d.joining[inv.Room], true
	d.mu.Unlock()
	if busy {
		return "", Fail(assistantwire.CodeRoomUnreachable, errors.New("this invitation is being taken"))
	}
	defer func() {
		d.mu.Lock()
		delete(d.joining, inv.Room)
		d.mu.Unlock()
	}()
	if r, found, err := st.Room(ctx, inv.Room); err != nil {
		return "", err
	} else if found {
		switch {
		case r.Host == me:
			return "", Fail(assistantwire.CodeRoomInvitation, errors.New("our own invitation"))
		case r.Closed != nil:
			return "", Fail(assistantwire.CodeRoomTaken, errors.New("the invitation was used"))
		}
		return "", Fail(assistantwire.CodeRoomConnected, errors.New("in this chat already"))
	}
	profile, err := d.named(ctx)
	if err != nil {
		return "", err
	}
	nonce, err := d.random(nonceSize)
	if err != nil {
		return "", err
	}
	link := Link{Addresses: inv.Addresses, Pin: inv.Pin, Manager: inv.Manager, Room: inv.Room, Credential: inv.Credential}
	out, err := d.call(ctx, link, compose(half{mine: me, hello: &assistantwire.RoomHello{Commit: commitment(nonce)}}, d.deps.Guard))
	if err != nil {
		switch CodeOf(err) {
		case "":
			err = Fail(assistantwire.CodeRoomUnreachable, err)
		case assistantwire.CodeRoomClosed, assistantwire.CodeRoomUnknown, assistantwire.CodeRoomKey:
			// Before there is a link, "over" means the invitation: it was taken back, or its credential ended with it.
			err = Fail(assistantwire.CodeRoomExpired, err)
		}
		return "", err
	}
	var hostNonce []byte
	if out.Hello != nil {
		hostNonce, _ = hex.DecodeString(out.Hello.Nonce)
	}
	if len(hostNonce) != nonceSize || !validID(out.Hello.Side, sidePrefix) || out.Hello.Side == me {
		return "", Fail(assistantwire.CodeRoomInvitation, errors.New("the answer is no handshake"))
	}
	them := out.Hello.Side
	if connected, err := d.connectedWith(ctx, them, inv.Room); err != nil || connected {
		return "", cmpErr(err, Fail(assistantwire.CodeRoomConnected, errors.New("connected with this side already")))
	}
	key, words := secrets(hostNonce, nonce, inv.Room, them, me)
	info := linkInfo{Key: key, Words: words, Caller: nonce, Host: hostNonce, Addresses: inv.Addresses, Pin: inv.Pin, Manager: inv.Manager,
		Credential: inv.Credential, Unproven: true}
	sealed, err := d.seal(info)
	if err != nil {
		return "", err
	}
	var theirs assistantwire.RoomProfile
	if out.Me != nil {
		theirs = theirProfile(*out.Me)
	}
	created, err := st.Create(ctx, roomstore.Room{ID: inv.Room, Host: them, Created: d.now(), People: []roomstore.Person{
		{Side: me, Profile: profileJSON(profile)},
		{Side: them, Profile: profileJSON(theirs), Link: sealed, Groups: out.Groups},
	}})
	if err != nil || !created {
		return "", cmpErr(err, Fail(assistantwire.CodeRoomConnected, errors.New("in this chat already")))
	}
	r, _, err := st.Room(ctx, inv.Room)
	if err != nil {
		return "", err
	}
	// An answer that got lost leaves the second call to the link's loop; a refusal for good leaves nothing.
	if err := d.prove(ctx, r, me, info); slices.Contains(refuses, CodeOf(err)) {
		d.delete(ctx, inv.Room)
		return "", err
	}
	d.keep(inv.Room)
	d.touched()
	d.poke()
	return inv.Room, nil
}
