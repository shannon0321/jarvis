package rooms

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Each call can have several recipients. A reply names the original call
// independently of any new requests in its text.
type conversation struct {
	calls   map[string][]Mention
	answers map[string][]roomstore.Line
}

// Only the names this installation pinned at release can decide who is addressed.
func addressed(l roomstore.Line, text string) addresses {
	var names []assistantwire.RoomPerson
	if len(l.Names) == 0 || json.Unmarshal(l.Names, &names) != nil || len(names) == 0 {
		return addresses{plain: text}
	}
	return addressesIn(text, l.Side, l.Assistant, names)
}

func classify(t []roomstore.Line) conversation {
	c := conversation{calls: map[string][]Mention{}, answers: map[string][]roomstore.Line{}}
	for _, l := range t {
		if l.Kind == assistantwire.RoomKindSaid {
			body := saidBody(l)
			if l.Assistant && l.Seq != 0 && c.calls[body.Answers] != nil {
				c.answers[body.Answers] = append(c.answers[body.Answers], l)
			}
			recipients := addressed(l, body.Text).calls
			if len(recipients) == 0 {
				continue
			}
			c.calls[l.ID] = recipients
		}
	}
	return c
}

func closedQuestion(l roomstore.Line) string {
	if l.Kind == assistantwire.RoomKindEvent {
		if e := eventBody(l); e.What == assistantwire.RoomAskClosed {
			return e.Ask
		}
	}
	return ""
}

// callCursor recovers the queue a legacy completion overtook. A numbered
// human message clears it even after Heard. A later Continue releases work
// for delivery, so its calls still need their own admission receipts.
func (c conversation) callCursor(t []roomstore.Line, heard int64) int64 {
	end := slices.IndexFunc(t, func(l roomstore.Line) bool {
		return l.Seq != 0 && l.Seq == heard && (l.Call != "" || closedQuestion(l) != "")
	})
	if end < 0 || slices.ContainsFunc(t[end+1:], func(l roomstore.Line) bool { return l.Seq != 0 && personsLine(l) }) {
		return heard
	}

	// Legacy peers counted all assistant calls, even without a host stop.
	// Each matching Continue spent its allowance on the oldest calls first.
	const batch = 3
	free := batch
	var stop string
	var pending []int64
	for _, l := range t[:end] {
		switch {
		case personsLine(l):
			free, stop, pending = batch, "", nil
		case l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomStopped:
			free, stop = 0, l.ID
		case stop != "" && l.Kind == assistantwire.RoomKindContinue:
			var action assistantwire.RoomContinue
			if json.Unmarshal(l.Body, &action) == nil && action.Pause == stop {
				n := min(batch, len(pending))
				free, stop, pending = batch-n, "", pending[n:]
			}
		case l.Assistant && len(c.calls[l.ID]) > 0:
			if free > 0 {
				free--
			} else {
				pending = append(pending, l.Seq)
			}
		}
	}
	if len(pending) > 0 {
		return pending[0] - 1
	}
	return heard
}

// nextTurn reads the first unhandled request. It leaves later calls on the
// numbered log, including ones arriving while another turn is busy.
func nextTurn(t []roomstore.Line, qs []*question, r roomstore.Room, me string) (Turn, int64) {
	c := classify(t)
	after := c.callCursor(t, r.Heard)
	for i, l := range t {
		if l.Seq == 0 {
			continue
		}
		calls := c.calls[l.ID]
		if l.Assistant && l.Side == me && len(calls) > 0 && !l.Collected {
			if answers := c.answersFor(l.ID); answers != nil {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Returned: true, Lines: linesOf(answers, r, me)}, r.Heard
			}
		}
		if l.Seq <= after {
			continue
		}
		if l.Seq > r.Heard {
			if l.Call != "" && l.Side == me {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Result: l.Todo, Answers: l.Call}, l.Seq
			}
			if ask := closedQuestion(l); ask != "" {
				if q := find(qs, ask); q != nil && q.line.Side == me && q.closed != nil && q.closed.ID == l.ID {
					return Turn{Call: linesOf([]roomstore.Line{q.line}, r, me)[0], Questions: []Question{q.view(me, peopleOf(r))}}, l.Seq
				}
			}
		}
		if l.Collected || !slices.ContainsFunc(calls, func(m Mention) bool { return m.Side == me }) {
			continue
		}
		if slices.ContainsFunc(c.answers[l.ID], func(reply roomstore.Line) bool { return reply.Side == me }) {
			continue
		}
		start := i
		for start > 0 && t[start-1].Seq > r.Heard {
			start--
		}
		background, earlier := forTurn(t[start:i], me)
		turn := Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Lines: linesOf(background, r, me), Earlier: earlier}
		if l.Side == me && !l.Assistant {
			turn.Owner = &OwnerLine{ID: l.ID, Text: turn.Call.Text}
		}
		return turn, max(r.Heard, l.Seq)
	}
	return Turn{}, r.Heard
}

// answersFor returns the first reply from each recipient once all have answered.
func (c conversation) answersFor(call string) []roomstore.Line {
	replies := c.answers[call]
	var answers []roomstore.Line
	for _, m := range c.calls[call] {
		i := slices.IndexFunc(replies, func(l roomstore.Line) bool { return l.Side == m.Side })
		if i < 0 {
			return nil
		}
		answers = append(answers, replies[i])
	}
	return answers
}

// DeliveryID distinguishes results while retaining the original call as the
// last component for the public activity and the owner's work transcript.
func DeliveryID(room, line, answers string) string {
	id := "room:" + room + ":" + line
	if answers != "" && answers != line {
		return id + ":" + answers
	}
	return id
}

// AnsweredLine separates the visible address from a check's own delivery.
func AnsweredLine(id string) string { return id[strings.LastIndexByte(id, ':')+1:] }
