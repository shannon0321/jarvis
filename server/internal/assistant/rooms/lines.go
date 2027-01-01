package rooms

import (
	"cmp"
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
	if mine, ok := person(r, me); err == nil && (!ok || mine.Left != nil || state(r) != assistantwire.RoomStateOpen) {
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

func saidLine(id, room, side string, said assistantwire.RoomSaidBody) roomstore.Line {
	body, _ := json.Marshal(said)
	return roomstore.Line{ID: id, Room: room, Kind: assistantwire.RoomKindSaid, Side: side, Body: body}
}

// say is the owner's own line to everybody: shown at once, it leaves after five seconds unless the owner takes it
// back, the look keeps it, or it holds a secret.
func (d *Domain) say(ctx context.Context, room string, in assistantwire.RoomSay) (roomstore.Line, error) {
	r, me, err := d.openRoom(ctx, room)
	if err != nil {
		return roomstore.Line{}, err
	}
	if !validID(in.ID, linePrefix) {
		return roomstore.Line{}, badRequest(errors.New("the id must be line_ and 24 hex digits"))
	}
	text, ok := bounded(in.Text, assistantwire.RoomTextMax)
	if !ok || text == "" && len(in.Attachments) == 0 {
		return roomstore.Line{}, errText
	}
	files, err := describe(in.Attachments)
	if err != nil {
		return roomstore.Line{}, err
	}
	st := d.store()
	if in.RoomTaskID != "" {
		if err := d.checkContext(ctx, r, me, in.RoomTaskID); err != nil {
			return roomstore.Line{}, err
		}
	}
	line := saidLine(in.ID, r.ID, me, assistantwire.RoomSaidBody{Text: text, Attachments: files, RoomTaskID: in.RoomTaskID})
	line.ReplyTo, line.Files = in.ReplyTo, in.Attachments
	line.At, line.Held = d.now(), assistantwire.RoomHeldFiveSeconds
	if d.deps.Guard(text) != "" || slices.ContainsFunc(in.Attachments, func(f assistantwire.RoomFile) bool {
		return d.deps.Guard(f.Name) != "" || d.deps.Guard(string(f.Data)) != ""
	}) {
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
	if text := saidBody(l).Text; text == "" || strings.IndexFunc(text, callMark) >= 0 {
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
		r, me, err := d.find(ctx, l.Room)
		if err != nil {
			d.deps.Logf("rooms: look at %s: %v", l.ID, err)
			return
		}
		// A reply can address an assistant outside the draft's recent history.
		if l.ReplyTo != "" {
			target, found, err := d.store().Line(ctx, l.ReplyTo)
			if err == nil && found && assistantQuote(r, target) {
				return
			}
		}
		draft, err := d.draft(ctx, r, me, l)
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

// Only a public message by a current participant's assistant can address a reply.
func assistantQuote(r roomstore.Room, target roomstore.Line) bool {
	if target.Room != r.ID || !target.Assistant || target.Seq <= 0 || target.Held != "" ||
		target.Kind != assistantwire.RoomKindSaid && target.Kind != assistantwire.RoomKindAsk {
		return false
	}
	author, ok := person(r, target.Side)
	return ok && author.Left == nil
}

// draft is what the look reads: the line and the lines before it.
func (d *Domain) draft(ctx context.Context, r roomstore.Room, me string, l roomstore.Line) (Draft, error) {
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

// release lets a line held for one of from go: the host numbers it.
func (d *Domain) release(ctx context.Context, id string, from ...string) error {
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
	kept, released, err := st.Release(ctx, id, r.Host == me, from...)
	if err == nil && released {
		d.looked(r.ID, id)
		d.left(ctx, r, me, kept)
	}
	return err
}

// left is what follows a line of ours that is let go: the host has numbered it, a member's loops bring it.
func (d *Domain) left(ctx context.Context, r roomstore.Room, me string, l roomstore.Line) {
	d.with(r.ID, func(s *live) {
		if l.ID == s.reply {
			s.mine, s.rests = "", false // one change: nobody reads the reply beside an assistant still at work on it
		}
	})
	d.touched()
	if r.Host != me {
		return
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
	case assistantwire.RoomStopExchange, assistantwire.RoomResumeExchange:
		return d.stopExchange(ctx, room, id, do == assistantwire.RoomStopExchange)
	case assistantwire.RoomProceed:
		// A page opened before an upgrade can still offer Continue.
		_, _, err := d.openRoom(ctx, room)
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
		return d.release(ctx, id, assistantwire.RoomHeldFiveSeconds,
			assistantwire.RoomHeldForAssistant, assistantwire.RoomHeldPrivate)
	}
	return badRequest(errors.New("do must be take_back or send"))
}

// Send is the assistant's line to everybody.
func (d *Domain) Send(ctx context.Context, in Say) (Said, error) {
	// Only an unbound send inherits the reserved delivery. A plan join
	// already owns its identity and must leave the final reply available.
	if in.OnceID == "" && in.Session != "" {
		d.mu.Lock()
		if l := d.rooms[in.Room]; l != nil {
			if b := l.binding; b.session == in.Session && b.id != "" {
				in.OnceID, in.Answers = b.id, AnsweredLine(b.id)
			}
		}
		d.mu.Unlock()
	}
	r, me, err := d.openRoom(ctx, in.Room)
	if err != nil {
		return Said{}, err
	}
	text, err := words(in.Text)
	if err != nil {
		return Said{}, err
	}
	if rule := d.deps.Guard(text); rule != "" {
		return Said{}, Fail(assistantwire.CodeRoomLineSecret, fmt.Errorf("%s: a password, a key or a private path never leaves", rule))
	}
	// The persisted call also covers a tool arriving before a restarted manager saw the turn.
	if in.OnceID == "" && in.Session != "" && in.Session == r.Session && r.Pending != "" {
		call, _, err := d.store().Line(ctx, r.Pending)
		if err != nil {
			return Said{}, err
		}
		in.Answers = cmp.Or(call.Call, r.Pending)
		in.OnceID = DeliveryID(r.ID, r.Pending, in.Answers)
	}
	if in.Invocation != "" {
		in.OnceID = cmp.Or(in.OnceID, in.Session) + ":tool:" + in.Invocation
	}
	id := eventID(r.ID, me+":"+in.OnceID)
	if in.OnceID == "" {
		id, err = d.newID(linePrefix)
		if err != nil {
			return Said{}, err
		}
	} else {
		old, found, err := d.store().Line(ctx, id)
		if err != nil {
			return Said{}, err
		}
		if found {
			if old.Side != me || old.Room != r.ID {
				return Said{}, Fail(assistantwire.CodeRoomTaken, nil)
			}
			out := Said{Line: id, Seq: old.Seq}
			if old.Kind == assistantwire.RoomKindRoomTask {
				out, err = d.TaskVerdict(ctx, r.ID, id)
			}
			out.Repeated = true
			return out, err
		}
	}
	var root string
	if in.Answers != "" {
		var stopped bool
		root, stopped, err = d.exchangeRoot(ctx, r, me, in.Answers)
		if err != nil {
			return Said{}, err
		}
		if stopped {
			return Said{}, Fail(assistantwire.CodeRoomTaskConflict, roomstore.ErrExchangeStopped)
		}
	}
	if in.Task != nil || in.RoomTaskID != "" || in.Outcome != "" {
		if err := d.checkContext(ctx, r, me, in.RoomTaskID); err != nil {
			return Said{}, err
		}
	}
	if in.Task != nil {
		if in.RoomTaskID != "" || in.Outcome != "" || in.Track != "" {
			return Said{}, badRequest(errors.New("conflicting publication fields"))
		}
		line := roomstore.Line{ID: id, Room: r.ID, Side: me, Assistant: true, At: d.now(), ReplyTo: in.ReplyTo, Chain: root}
		if me != r.Host {
			line.Origin = in.Session
		}
		return d.taskMove(ctx, r, me, line, text, in.Answers, *in.Task)
	}
	switch in.Outcome {
	case "", assistantwire.RoomOutcomeMessage:
	case assistantwire.RoomOutcomeConclusion:
		if len(roomAddresses(r, me, text).calls) > 0 {
			return Said{}, badRequest(errors.New("a conclusion cannot call an assistant"))
		}
	default:
		return Said{}, badRequest(errors.New("unknown message outcome"))
	}
	line := saidLine(id, r.ID, me, assistantwire.RoomSaidBody{Text: text, Decided: in.Decided, Answers: in.Answers, Outcome: in.Outcome, RoomTaskID: in.RoomTaskID})
	line.ReplyTo, line.Todo, line.Chain = in.ReplyTo, in.Track, root
	line.At, line.Assistant = d.now(), true
	// Main can handle a queued peer mention while the room is busy. Keep
	// the receipt local so the quote cannot change either exchange's answers.
	if in.ReplyTo != "" && d.deps.IsMain != nil && d.deps.IsMain(ctx, in.Session) {
		target, _, err := d.store().Line(ctx, in.ReplyTo)
		if err != nil {
			return Said{}, err
		}
		line.CollectReplyTo = target.Room == r.ID && target.Side != me && target.Kind == assistantwire.RoomKindSaid && localCall(target, me)
	}
	return d.utter(ctx, r, me, line)
}

// utter publishes one line and reports its delivery.
func (d *Domain) utter(ctx context.Context, r roomstore.Room, me string, line roomstore.Line) (Said, error) {
	var cursor int64
	if r.Host != me {
		var err error
		cursor, err = d.store().Last(ctx, r.ID)
		if err != nil {
			return Said{}, err
		}
	}
	kept, added, err := d.store().Write(ctx, line, r.Host == me)
	if errors.Is(err, roomstore.ErrExchangeStopped) {
		return Said{}, Fail(assistantwire.CodeRoomTaskConflict, err)
	}
	if errors.Is(err, roomstore.ErrRoomClosed) {
		return Said{}, Fail(assistantwire.CodeRoomClosed, err)
	}
	if err != nil {
		return Said{}, err
	}
	out := Said{Line: kept.ID, Seq: kept.Seq, Cursor: max(cursor, kept.Seq), Repeated: !added}
	if kept.Kind == assistantwire.RoomKindSaid {
		out.Wakes, _, _, _ = callOf(kept)
	}
	if added {
		d.left(ctx, r, me, kept)
	}
	rooms, err := d.store().Rooms(ctx)
	if err != nil {
		return Said{}, err
	}
	out.Away = d.away(r, me, openLinks(rooms, me)) != nil
	return out, nil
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
	check := func(a assistantwire.RoomTaskAction, history []roomstore.Line) error {
		if !ValidRoomTaskAction(a, d.deps.Guard) {
			return Fail(assistantwire.CodeRoomLineSecret, nil)
		}
		var pending roomstore.Line
		for _, l := range history {
			if l.ID == a.RoomTaskID {
				pending = l
				break
			}
		}
		_, err := planTask(foldTasks(r, history), me, a.RoomTaskID, pending)
		return err
	}
	kept, written, err := d.store().WriteCard(ctx, roomstore.Line{ID: id, Room: r.ID, Kind: assistantwire.RoomKindTask,
		Side: me, Assistant: true, Body: body, Todo: c.Todo, Call: c.Call, At: d.now()}, r.Host == me, d.TasksReady(r, me), check)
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
		d.deps.ReactionsChanged()
	}
	d.touched() // a waiting answer says closed, a member tells the host
	d.poke()    // Tick ends the link and its groups' part, and deletes what goes
	return nil
}
