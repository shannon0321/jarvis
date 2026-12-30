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

// nextTurn reads the first unhandled request. It leaves later calls on the
// numbered log, including ones arriving while another turn is busy.
func nextTurn(t []roomstore.Line, qs []*question, r roomstore.Room, me string) (Turn, int64) {
	c := classify(t)
	var legacyStop string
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
		if l.Seq <= r.Heard {
			// Older managers could admit a completion past a queued peer call.
			// Within that gap only the call's own receipt proves admission.
			switch {
			case l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomStopped:
				legacyStop = l.ID
			case personsLine(l):
				legacyStop = ""
			case l.Kind == assistantwire.RoomKindContinue:
				var action assistantwire.RoomContinue
				if json.Unmarshal(l.Body, &action) == nil && action.Pause == legacyStop {
					legacyStop = ""
				}
			}
			if legacyStop == "" || l.Seq == r.Heard || l.Collected || l.Side == me || len(calls) == 0 {
				continue
			}
			if slices.ContainsFunc(c.answers[l.ID], func(reply roomstore.Line) bool { return reply.Side == me }) {
				continue
			}
		}
		if l.Call != "" && l.Side == me {
			return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Result: l.Todo, Answers: l.Call}, l.Seq
		}
		if l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomAskClosed {
			if q := find(qs, eventBody(l).Ask); q != nil && q.line.Side == me && q.closed != nil && q.closed.ID == l.ID {
				return Turn{Call: linesOf([]roomstore.Line{q.line}, r, me)[0], Questions: []Question{q.view(me, peopleOf(r))}}, l.Seq
			}
		}
		if !slices.ContainsFunc(calls, func(m Mention) bool { return m.Side == me }) {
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
