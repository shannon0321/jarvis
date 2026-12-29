package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// What this side writes into a room: the owner's lines with their five seconds, the assistant's lines and task cards.

var errText = errors.New("the text must have 1 to 8,000 characters")

// find is a room that must be here, with our side.
func (d *Domain) find(ctx context.Context, room string) (roomstore.Room, string, error) {
	st := d.store()
	if st == nil {
		return roomstore.Room{}, "", errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return roomstore.Room{}, "", err
	}
	r, found, err := st.Room(ctx, room)
	if err == nil && (!found || r.Removed != nil) {
		err = Fail(assistantwire.CodeRoomUnknown, errors.New("no such chat"))
	}
	return r, me, err
}

// openRoom is a room lines can be written into.
func (d *Domain) openRoom(ctx context.Context, room string) (roomstore.Room, string, error) {
	r, me, err := d.find(ctx, room)
	if err == nil && state(r) != assistantwire.RoomStateOpen {
		err = Fail(assistantwire.CodeRoomClosed, errors.New("the chat is not open"))
	}
	return r, me, err
}

func words(text string) (string, error) {
	if text = cleanText(text); text == "" || utf8.RuneCountInString(text) > assistantwire.RoomTextMax {
		return "", errText
	}
	return text, nil
}

func saidLine(id, room, side, text string, decided bool) roomstore.Line {
	body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: text, Decided: decided})
	return roomstore.Line{ID: id, Room: room, Kind: assistantwire.RoomKindSaid, Side: side, Body: body}
}

// say is the owner's own line to everybody: shown at once, it leaves after five seconds unless the owner takes it
// back, the look keeps it, or it holds a secret.
func (d *Domain) say(ctx context.Context, room string, in assistantwire.RoomSay) (roomstore.Line, error) {
	r, me, err := d.openRoom(ctx, room)
	if err != nil {
		return roomstore.Line{}, err
	}
	text, err := words(in.Text)
	if err == nil && !validID(in.ID, linePrefix) {
		err = errors.New("the id must be line_ and 24 hex digits")
	}
	if err != nil {
		return roomstore.Line{}, badRequest(err)
	}
	st := d.store()
	line := saidLine(in.ID, r.ID, me, text, false)
	line.At, line.Held = d.now(), assistantwire.RoomHeldFiveSeconds
	if d.deps.Guard(text) != "" {
		line.Held = assistantwire.RoomHeldSecret
	}
	kept, added, err := st.Write(ctx, line, false)
	if err != nil {
		return kept, err
	}
	if !added {
		if kept.Room != r.ID || kept.Side != me {
			return roomstore.Line{}, badRequest(errors.New("the id is taken"))
		}
		return kept, nil // the same line again
	}
	d.touched()
	if kept.Held == assistantwire.RoomHeldFiveSeconds {
		d.look(kept)
		d.poke()
	}
	return kept, nil
}

// look lets Judge read a line in its five seconds, once.
func (d *Domain) look(l roomstore.Line) {
	if strings.IndexFunc(saidBody(l).Text, callMark) >= 0 {
		return
	}
	seen := false
	d.with(l.Room, func(s *live) { seen, s.looked[l.ID] = s.looked[l.ID], true })
	if seen {
		return
	}
	d.spawn(func() {
		left := l.At.Add(fiveSeconds).Sub(d.now())
		if left <= 0 {
			return
		}
		ctx, cancel := context.WithTimeout(d.background(), left)
		defer cancel()
		draft, err := d.draft(ctx, l)
		if err != nil {
			d.deps.Logf("rooms: look at %s: %v", l.ID, err)
			return
		}
		slip := d.deps.Judge(ctx, draft)
		if slip != ForAssistant && slip != Private {
			return
		}
		held, err := d.store().Hold(d.background(), l.ID, string(slip))
		if err != nil {
			d.deps.Logf("rooms: hold %s: %v", l.ID, err)
		} else if held {
			d.looked(l.Room, l.ID)
			d.touched()
		}
	})
}

// looked forgets that a line was looked at, once it left or is held.
func (d *Domain) looked(room, line string) {
	d.with(room, func(l *live) { delete(l.looked, line) })
}

// draft is what the look reads: the line and the lines before it.
func (d *Domain) draft(ctx context.Context, l roomstore.Line) (Draft, error) {
	r, me, err := d.find(ctx, l.Room)
	if err != nil {
		return Draft{}, err
	}
	room, err := d.view(ctx, r, me)
	if err != nil {
		return Draft{}, err
	}
	dialogue, err := d.store().Talk(ctx, l.Room, judgeLines+1)
	if err != nil {
		return Draft{}, err
	}
	// Words only, said or asked: an event would read as somebody who said nothing.
	talk := slices.DeleteFunc(dialogue, func(t roomstore.Line) bool {
		return t.ID == l.ID || t.Kind != assistantwire.RoomKindSaid && t.Kind != assistantwire.RoomKindAsk
	})
	talk = talk[max(0, len(talk)-judgeLines):]
	return Draft{Room: room, Text: saidBody(l).Text, Before: linesOf(talk, r, me)}, nil
}

// release lets a line held for one of from go: the host numbers it, decided marks it released by the owner.
func (d *Domain) release(ctx context.Context, id string, decided bool, from ...string) error {
	st := d.store()
	l, found, err := st.Line(ctx, id)
	if err != nil || !found {
		return err
	}
	r, me, err := d.find(ctx, l.Room)
	if err != nil || state(r) != assistantwire.RoomStateOpen {
		return err // nothing leaves a room that is not open
	}
	if l.Kind == assistantwire.RoomKindSaid && d.deps.Guard(saidBody(l).Text) != "" {
		return Fail(assistantwire.CodeRoomLineSecret, errors.New("private content cannot leave the room"))
	}
	kept, released, err := st.Release(ctx, id, r.Host == me, decided, from...)
	if err == nil && released {
		d.looked(r.ID, id)
		d.left(ctx, r, me, kept)
	}
	return err
}

// left is what follows a line of ours that is let go: the host has numbered it, a member's loops bring it.
func (d *Domain) left(ctx context.Context, r roomstore.Room, me string, l roomstore.Line) {
	d.touched()
	if r.Host != me {
		return
	}
	if assistantsLine(l) || l.Kind == assistantwire.RoomKindContinue {
		d.stopped(ctx, r, me, me)
	}
	if l.Kind == assistantwire.RoomKindAsk || l.Kind == assistantwire.RoomKindAnswer {
		d.settle(ctx, r, me)
		d.poke() // the loop plans when the next question runs out
	}
	d.tell(r.ID)
}

// lineDo authenticates the room and applies one owner's action.
func (d *Domain) lineDo(ctx context.Context, room, id, do string) error {
	switch do {
	case assistantwire.RoomYes, assistantwire.RoomNo:
		_, err := d.Answer(ctx, Answering{Room: room, Ask: id, Person: true, Yes: do == assistantwire.RoomYes})
		return err
	case assistantwire.RoomProceed:
		r, me, err := d.openRoom(ctx, room)
		if err != nil {
			return err
		}
		talk, err := d.store().Talk(ctx, room, talkLines)
		if err != nil {
			return err
		}
		if id == "" || id != classify(talk).pause {
			return Fail(assistantwire.CodeRoomUnknown, errors.New("the pause is over"))
		}
		body, _ := json.Marshal(assistantwire.RoomContinue{Pause: id})
		l, added, err := d.store().Write(ctx, roomstore.Line{ID: eventID(room, "continue:"+me+":"+id), Room: room, Side: me, Kind: assistantwire.RoomKindContinue, Body: body, At: d.now()}, r.Host == me)
		if err == nil && added {
			d.left(ctx, r, me, l)
		}
		return err
	}

	r, me, err := d.find(ctx, room)
	if err != nil {
		return err
	}
	st := d.store()
	l, found, err := st.Line(ctx, id)
	if err != nil {
		return err
	}
	said := l.Kind == assistantwire.RoomKindSaid || l.Kind == assistantwire.RoomKindAsk
	if !found || l.Room != room || l.Side != me || !said || l.Held == roomstore.HeldTaken {
		return Fail(assistantwire.CodeRoomUnknown, errors.New("no such line of ours"))
	}
	sentAlready := Fail(assistantwire.CodeRoomLineSent, errors.New("it has left"))
	switch do {
	case assistantwire.RoomTakeBack:
		taken, err := st.TakeBack(ctx, id, r.Host != me)
		if err != nil || !taken {
			return cmpErr(err, sentAlready)
		}
		d.looked(room, id)
		d.touched()
		return nil
	case assistantwire.RoomSendNow:
		switch {
		case l.Held == assistantwire.RoomHeldSecret:
			return Fail(assistantwire.CodeRoomLineSecret, errors.New("it holds a password, a key or a private path"))
		case l.Held == "":
			return nil // it left or is leaving
		case state(r) != assistantwire.RoomStateOpen:
			return Fail(assistantwire.CodeRoomClosed, errors.New("the chat is not open"))
		}
		return d.release(ctx, id, l.Held == assistantwire.RoomHeldOwner, assistantwire.RoomHeldFiveSeconds,
			assistantwire.RoomHeldForAssistant, assistantwire.RoomHeldPrivate, assistantwire.RoomHeldOwner)
	}
	return badRequest(errors.New("do must be take_back or send"))
}

// Send is the assistant's line to everybody, or, with ShowFirst, to the owner's card first.
func (d *Domain) Send(ctx context.Context, in Say) (Said, error) {
	r, me, err := d.openRoom(ctx, in.Room)
	if err != nil {
		return Said{}, err
	}
	text, err := words(in.Text)
	if err != nil {
		return Said{}, err
	}
	if rule := d.deps.Guard(text); rule != "" && !(in.ShowFirst && in.OnceID != "") {
		return Said{}, Fail(assistantwire.CodeRoomLineSecret, fmt.Errorf("%s: a password, a key or a private path never leaves", rule))
	}
	id := eventID(r.ID, me+":"+in.OnceID)
	if in.OnceID == "" {
		id, err = d.newID(linePrefix)
		if err != nil {
			return Said{}, err
		}
	}
	body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: text, Decided: in.Decided, Answers: in.Answers})
	line := roomstore.Line{ID: id, Room: r.ID, Kind: assistantwire.RoomKindSaid, Side: me, Body: body}
	line.At, line.Assistant = d.now(), true
	return d.utter(ctx, r, me, line, in.ShowFirst)
}

// utter writes a line of our assistant, or keeps it for the owner's card with showFirst, and says what came of it.
func (d *Domain) utter(ctx context.Context, r roomstore.Room, me string, line roomstore.Line, showFirst bool) (Said, error) {
	if showFirst {
		line.Held = assistantwire.RoomHeldOwner
	}
	kept, _, err := d.store().Write(ctx, line, r.Host == me)
	if err != nil {
		return Said{}, err
	}
	out := Said{Line: kept.ID, Seq: kept.Seq, Held: kept.Held}
	if r.Name != "" {
		if out.Wakes, out.Stopped, err = d.reach(ctx, r, me, kept); err != nil {
			return Said{}, err
		}
	}
	if showFirst {
		d.touched()
	} else {
		d.left(ctx, r, me, kept)
	}
	rooms, err := d.store().Rooms(ctx)
	if err != nil {
		return Said{}, err
	}
	out.Away = d.away(r, me, openLinks(rooms, me)) != nil
	return out, nil
}

// reach is whom a group's line of ours wakes by naming them, or that the assistants have stopped: it wakes nobody. An
// answer wakes nobody by itself.
func (d *Domain) reach(ctx context.Context, r roomstore.Room, me string, l roomstore.Line) ([]Mention, bool, error) {
	if !assistantsLine(l) {
		return nil, false, nil
	}
	talk, err := d.store().Talk(ctx, r.ID, talkLines)
	if err != nil {
		return nil, false, err
	}
	if !slices.ContainsFunc(talk, func(t roomstore.Line) bool { return t.ID == l.ID }) {
		talk = append(talk, l)
	}
	c := classify(talk)
	if c.blocked[l.ID] {
		return nil, true, nil
	}
	return c.calls[l.ID], false, nil
}

// Release sends the words the owner released, marked as decided. Releasing a line again does nothing.
func (d *Domain) Release(ctx context.Context, line string) error {
	st := d.store()
	if st == nil {
		return errNoStore
	}
	l, found, err := st.Line(ctx, line)
	switch {
	case err != nil:
		return err
	case !found:
		return Fail(assistantwire.CodeRoomUnknown, errors.New("the words are gone"))
	case l.Held == "":
		return nil
	case l.Held != assistantwire.RoomHeldOwner:
		return Fail(assistantwire.CodeRoomUnknown, errors.New("not waiting for the owner"))
	}
	if _, _, err := d.openRoom(ctx, l.Room); err != nil {
		return err
	}
	return d.release(ctx, line, true, assistantwire.RoomHeldOwner)
}

// Drop removes words the owner did not release.
func (d *Domain) Drop(ctx context.Context, line string) error {
	st := d.store()
	if st == nil {
		return errNoStore
	}
	l, found, err := st.Line(ctx, line)
	if err != nil || !found {
		return err
	}
	if l.Held != assistantwire.RoomHeldOwner {
		return Fail(assistantwire.CodeRoomLineSent, errors.New("the words are not waiting for the owner"))
	}
	if _, err := st.TakeBack(ctx, line, false); err != nil {
		return err
	}
	d.touched()
	return nil
}

var cardStates = []string{assistantwire.RoomCardWorking, assistantwire.RoomCardWaiting, assistantwire.RoomCardDone,
	assistantwire.RoomCardBlocked, assistantwire.RoomCardGone}

// Task writes the card of a to-do of a room that began or changed; a card that reads as before writes nothing, and a
// room that is not open gets none.
func (d *Domain) Task(ctx context.Context, c Card) error {
	r, me, err := d.find(ctx, c.Room)
	if err != nil {
		return err
	}
	title := clean(c.Title, assistantwire.RoomTitleMax)
	switch {
	case c.Todo == "" || !slices.Contains(cardStates, c.State) || title == "" && c.State != assistantwire.RoomCardGone:
		return errors.New("a card has a to-do, a title and a known state")
	case state(r) != assistantwire.RoomStateOpen:
		return nil
	case d.deps.Guard(title) != "":
		return Fail(assistantwire.CodeRoomLineSecret, errors.New("the card's title holds a password, a key or a private path"))
	}
	id, err := d.newID(linePrefix)
	if err != nil {
		return err
	}
	card, err := d.newID(cardPrefix)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(assistantwire.RoomTaskBody{Card: card, Title: title, State: c.State})
	kept, written, err := d.store().WriteCard(ctx, roomstore.Line{ID: id, Room: r.ID, Kind: assistantwire.RoomKindTask,
		Side: me, Assistant: true, Body: body, Todo: c.Todo, Call: c.Call, At: d.now()}, r.Host == me)
	if err == nil && written {
		d.left(ctx, r, me, kept)
	}
	return err
}

// agree is the owner saying that the words are the same.
func (d *Domain) agree(ctx context.Context, room string) error {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return err
	}
	if s := state(r); s != assistantwire.RoomStateComparing && s != assistantwire.RoomStateOpen {
		return Fail(assistantwire.CodeRoomClosed, errors.New("there is nothing to agree to"))
	}
	if expired(r, d.now()) {
		return Fail(assistantwire.CodeRoomExpired, errors.New("the chat did not open in time"))
	}
	changed, err := d.store().Agree(ctx, room, me, d.now())
	if err != nil || !changed {
		return err
	}
	if r, me, err = d.find(ctx, room); err != nil {
		return err
	}
	if r.Host == me && opened(r) {
		d.connected(ctx, r, me)
	}
	d.touched()
	d.tell(room)
	return nil
}

// leave ends our side of a room: the words differ, an invitation is taken back, a link is cut, a group is left (and
// ended for everybody by its host), or a closed chat is removed. A room that never opened goes; an open one stays
// readable until it is left again.
func (d *Domain) leave(ctx context.Context, room string) error {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return err
	}
	st := d.store()
	if r.Closed == nil {
		if _, err := st.Close(ctx, room, me, d.now()); err != nil {
			return err
		}
	}
	if r.Closed != nil || !opened(r) {
		if err := st.Remove(ctx, room, d.now()); err != nil {
			return err
		}
	}
	d.touched() // a waiting answer says closed, a member tells the host
	d.poke()    // Tick ends the link and its groups' part, and deletes what goes
	return nil
}
