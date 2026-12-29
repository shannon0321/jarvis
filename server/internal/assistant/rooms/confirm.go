package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Questions: our assistant asks and answers, and the host closes a question once everybody asked has answered or its
// time has run out.

// Ask posts one question for the people named on the line.
func (d *Domain) Ask(ctx context.Context, in Asking) (Confirm, error) {
	r, me, err := d.openRoom(ctx, in.Room)
	if err != nil {
		return Confirm{}, err
	}
	question, ok := bounded(in.Question, assistantwire.RoomQuestionMax)
	if !ok || question == "" {
		return Confirm{}, badRequest(errors.New("a question has 1 to 280 characters"))
	}
	ifYes, ok := bounded(in.IfYes, assistantwire.RoomIfYesMax)
	if !ok {
		return Confirm{}, badRequest(errors.New("if_yes has at most 160 characters"))
	}
	hours := in.Hours
	if hours == 0 {
		hours = AskHours
	}
	if hours < 1 || hours > AskHoursMax {
		return Confirm{}, badRequest(errors.New("hours is 1 to 168"))
	}
	var here []string
	for _, p := range r.People {
		if p.Left == nil {
			here = append(here, p.Side)
		}
	}
	asked := in.People
	if len(asked) == 0 {
		for _, side := range here {
			if side != me {
				asked = append(asked, side)
			}
		}
	}
	var people []string
	for _, side := range asked {
		if !slices.Contains(here, side) {
			return Confirm{}, badRequest(errors.New("only people in the room can be asked"))
		}
		if !slices.Contains(people, side) {
			people = append(people, side)
		}
	}
	if len(people) == 0 {
		return Confirm{}, badRequest(errors.New("there is nobody to ask"))
	}
	if rule := d.deps.Guard(question + "\n" + ifYes); rule != "" {
		return Confirm{}, Fail(assistantwire.CodeRoomLineSecret, errors.New(rule+": a password, a key or a private path never leaves"))
	}
	body, _ := json.Marshal(assistantwire.RoomAskBody{Question: question, IfYes: ifYes, People: people,
		Until: d.now().Add(time.Duration(hours) * time.Hour)})
	return d.confirm(ctx, r, me, roomstore.Line{Room: r.ID, Kind: assistantwire.RoomKindAsk, Side: me, Body: body}, "", in.ShowFirst)
}

// Answer is our side's answer to a question that asks us. A question that is over takes none.
func (d *Domain) Answer(ctx context.Context, in Answering) (Confirm, error) {
	r, me, err := d.openRoom(ctx, in.Room)
	if err != nil {
		return Confirm{}, err
	}
	note, ok := bounded(in.Note, assistantwire.RoomNoteMax)
	if !ok {
		return Confirm{}, badRequest(errors.New("a note has at most 200 characters"))
	}
	if rule := d.deps.Guard(note); rule != "" {
		return Confirm{}, Fail(assistantwire.CodeRoomLineSecret, errors.New(rule+": a password, a key or a private path never leaves"))
	}
	lines, err := d.store().Questions(ctx, r.ID)
	if err != nil {
		return Confirm{}, err
	}
	q := find(questions(lines, r.People), in.Ask)
	switch {
	case q == nil:
		return Confirm{}, Fail(assistantwire.CodeRoomUnknown, errors.New("no such question in this chat"))
	case q.closed != nil || q.answers[me].ID != "" && answerBody(q.answers[me]).Person:
		return Confirm{Question: q.view(me, peopleOf(r))}, nil
	case !slices.Contains(q.asked, me):
		return Confirm{}, badRequest(errors.New("the question does not ask us"))
	}
	body, _ := json.Marshal(assistantwire.RoomAnswerBody{Ask: in.Ask, Yes: in.Yes, Note: note, Person: in.Person})
	return d.confirm(ctx, r, me, roomstore.Line{Room: r.ID, Kind: assistantwire.RoomKindAnswer, Side: me, Body: body}, in.Ask,
		in.ShowFirst)
}

// confirm writes a question or an answer of our assistant and says what holds now of the question ask, "" for the line
// itself.
func (d *Domain) confirm(ctx context.Context, r roomstore.Room, me string, line roomstore.Line, ask string, showFirst bool) (Confirm, error) {
	id, err := d.newID(linePrefix)
	if err != nil {
		return Confirm{}, err
	}
	if line.Kind == assistantwire.RoomKindAnswer && answerBody(line).Person {
		id = eventID(r.ID, "answer:"+me+":"+ask)
	}
	line.ID, line.At, line.Assistant = id, d.now(), true
	said, err := d.utter(ctx, r, me, line, showFirst)
	if err != nil {
		return Confirm{}, err
	}
	lines, err := d.store().Questions(ctx, r.ID)
	if err != nil {
		return Confirm{}, err
	}
	if ask == "" {
		ask = id
		if showFirst {
			lines = append(lines, line) // the owner holds it back
		}
	}
	out := Confirm{Said: said}
	if q := find(questions(lines, r.People), ask); q != nil {
		out.Question = q.view(me, peopleOf(r))
	}
	return out, nil
}

// settle closes each question of a room we host that everybody asked has answered, or whose time has run out, and
// answers when the next one runs out. After a start the members have a minute to bring what they answered in time,
// before a question closes by its time.
func (d *Domain) settle(ctx context.Context, r roomstore.Room, me string) (next time.Time) {
	if r.Host != me || state(r) != assistantwire.RoomStateOpen {
		return next
	}
	lines, err := d.store().Questions(ctx, r.ID)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", r.ID, err)
		return next
	}
	d.mu.Lock()
	earliest := d.started.Add(awayAfter)
	d.mu.Unlock()
	now, closed := d.now(), false
	for _, q := range questions(lines, r.People) {
		if q.closed != nil {
			continue
		}
		until := q.body.Until
		if until.Before(earliest) {
			until = earliest
		}
		if len(q.missing()) > 0 && now.Before(until) {
			if next.IsZero() || until.Before(next) {
				next = until
			}
			continue
		}
		d.event(ctx, r.ID, me, assistantwire.RoomEventBody{What: assistantwire.RoomAskClosed, Ask: q.line.ID},
			eventID(r.ID, assistantwire.RoomAskClosed+":"+q.line.ID))
		closed = true
	}
	if closed {
		d.tell(r.ID)
	}
	return next
}

// settleDue settles a room we host when a line came since it was last done, or a question's time has run out.
func (d *Domain) settleDue(ctx context.Context, r roomstore.Room, me string, due func(time.Time)) {
	now, stale := d.now(), false
	var runsOut time.Time
	d.with(r.ID, func(l *live) {
		runsOut = l.runsOut
		stale = l.settled != r.Rev || !runsOut.IsZero() && !now.Before(runsOut)
	})
	if stale {
		runsOut = d.settle(ctx, r, me)
		d.with(r.ID, func(l *live) { l.settled, l.runsOut = r.Rev, runsOut })
	}
	if !runsOut.IsZero() {
		due(runsOut)
	}
}
