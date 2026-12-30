package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Groups: a room with a name and more than two people, whose host is the side that started it. It has no link of its
// own; what everybody in it says travels over the links the host has with each member (frames.go).

// agreedFor is how long what was agreed stays on a group's page once none of its cards is open.
const agreedFor = 24 * time.Hour

// group starts a group of this side, which hosts it, with the sides of in: each one of an open chat of two whose version
// knows groups. The same id again is the same group.
func (d *Domain) group(ctx context.Context, in assistantwire.RoomGroupCreate) (string, error) {
	if !validID(in.ID, roomPrefix) {
		return "", badRequest(errors.New("the id must be room_ and 24 hex digits"))
	}
	name := clean(in.Name, math.MaxInt)
	if name == "" || utf8.RuneCountInString(name) > assistantwire.RoomNameMax {
		return "", Fail(assistantwire.CodeRoomName, errors.New("a group's name has 1 to 80 characters"))
	}
	if d.deps.Guard(name) != "" {
		return "", Fail(assistantwire.CodeRoomLineSecret, errors.New("the name holds a password, a key or a private path"))
	}
	st := d.store()
	if st == nil {
		return "", errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return "", err
	}
	if r, found, err := st.Room(ctx, in.ID); err != nil {
		return "", err
	} else if found {
		if r.Host == me && r.Name != "" {
			return in.ID, nil
		}
		return "", Fail(assistantwire.CodeRoomTaken, errors.New("the id is taken"))
	}
	refused := Fail(assistantwire.CodeRoomPeople, errors.New("a group has 2 to 19 others, each connected and with groups"))
	var people []string
	for _, side := range in.People {
		if side == me {
			return "", refused
		}
		if !slices.Contains(people, side) {
			people = append(people, side)
		}
	}
	if len(people) < assistantwire.RoomGroupMin-1 || len(people) > assistantwire.RoomGroupMax-1 {
		return "", refused
	}
	rooms, err := st.Rooms(ctx)
	if err != nil {
		return "", err
	}
	profile, err := d.named(ctx)
	if err != nil {
		return "", err
	}
	now := d.now()
	r := roomstore.Room{ID: in.ID, Name: name, Host: me, Created: now,
		People: []roomstore.Person{{Side: me, Profile: profileJSON(profile), Agreed: &now}}}
	links := openLinks(rooms, me)
	for _, side := range people {
		link, ok := links[side]
		member, _ := person(link, side)
		if !ok || !member.Groups || groupsWith(rooms, me, side) >= assistantwire.RoomGroupsMax {
			return "", refused
		}
		r.People = append(r.People, roomstore.Person{Side: side, Profile: member.Profile, Agreed: &now})
	}
	if created, err := st.Create(ctx, r); err != nil || !created {
		return "", cmpErr(err, Fail(assistantwire.CodeRoomTaken, errors.New("the id is taken")))
	}
	d.event(ctx, in.ID, me, assistantwire.RoomEventBody{What: assistantwire.RoomStarted},
		eventID(in.ID, assistantwire.RoomStarted))
	d.touched()
	d.poke()
	return in.ID, nil
}

func (d *Domain) groupRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomGroupCreate
	if !d.read(w, r, smallBody, &in) {
		return
	}
	id, err := d.group(r.Context(), in)
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, assistantwire.RoomJoined{ID: id})
}

// removeMember takes side out of a group we host: the group reads that they left, and they are asked no more.
func (d *Domain) removeMember(ctx context.Context, room, me, side string) {
	raw, _ := json.Marshal(assistantwire.RoomEventBody{What: assistantwire.RoomLeft, Side: side})
	changed, err := d.store().Depart(ctx, side, roomstore.Line{
		ID: eventID(room, assistantwire.RoomLeft+":"+side), Room: room, Side: me, Kind: assistantwire.RoomKindEvent, Body: raw, At: d.now(),
	})
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
		return
	}
	if !changed {
		return
	}

	if r, found, err := d.store().Room(ctx, room); err == nil && found {
		d.settle(ctx, r, me)
	}
	d.touched()
}

// endGroup ends our part in a group of theirs, by the side that did.
func (d *Domain) endGroup(ctx context.Context, room, by string) {
	changed, err := d.store().Close(ctx, room, by, d.now())
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
	} else if changed {
		d.touched()
	}
}

// top is what was agreed last among qs, with the cards that came of it: those begun after the question, or still open.
// It is there while one of them is open, or it was agreed within agreedFor. tasks are the room's task lines in order.
func top(qs []*question, tasks []roomstore.Line, now time.Time) *assistantwire.RoomTop {
	var last *question
	for _, q := range qs {
		if q.agreed() && (last == nil || q.closed.Seq > last.closed.Seq) {
			last = q
		}
	}
	if last == nil {
		return nil
	}
	type card struct {
		began int64 // the number of its first line, 0 for one without
		line  roomstore.Line
	}
	var order []string
	cards := map[string]*card{}
	for _, l := range tasks {
		key := l.Side + " " + taskBody(l).Card
		c := cards[key]
		if c == nil {
			c = &card{began: l.Seq}
			cards[key], order = c, append(order, key)
		}
		c.line = l
	}
	out := &assistantwire.RoomTop{Ask: last.line.ID, Text: last.body.IfYes, At: last.closed.At,
		Cards: []assistantwire.RoomTopCard{}}
	for _, key := range order {
		c := cards[key]
		b := taskBody(c.line)
		open := b.State != assistantwire.RoomCardDone && b.State != assistantwire.RoomCardGone
		if b.State == assistantwire.RoomCardGone || !open && c.began != 0 && c.began < last.line.Seq {
			continue
		}
		out.All++
		if open {
			out.Cards = append(out.Cards, assistantwire.RoomTopCard{Card: b.Card, Title: b.Title, State: b.State, Side: c.line.Side})
		} else {
			out.Done++
		}
	}
	if len(out.Cards) == 0 && now.Sub(out.At) >= agreedFor {
		return nil
	}
	return out
}
