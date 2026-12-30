package rooms

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

const (
	stopAfter      = 3
	groupStopAfter = stopAfter
)

// A call consumes one place regardless of the number of recipients. An
// answer has its own identity and never needs to address its caller.
type conversation struct {
	calls   map[string][]Mention
	answers map[string][]roomstore.Line
	paused  bool
	pause   string
	blocked map[string]bool
	resumed map[string]bool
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
	c := conversation{
		calls: map[string][]Mention{}, answers: map[string][]roomstore.Line{},
		blocked: map[string]bool{}, resumed: map[string]bool{},
	}
	count := 0
	var pause string
	var pending []string
	for _, l := range t {
		switch l.Kind {
		case assistantwire.RoomKindEvent:
			if eventBody(l).What == assistantwire.RoomStopped {
				pause = l.ID
			}
		case assistantwire.RoomKindContinue:
			if pause == "" || pause != continued(l) {
				continue
			}
			pause = ""
			count = min(stopAfter, len(pending))
			for _, id := range pending[:count] {
				delete(c.blocked, id)
				c.resumed[id] = true
			}
			pending = pending[count:]
		case assistantwire.RoomKindSaid:
			body := saidBody(l)
			if !l.Assistant {
				count, pause, pending = 0, "", nil
			} else if l.Seq != 0 && c.calls[body.Answers] != nil {
				c.answers[body.Answers] = append(c.answers[body.Answers], l)
			}
			recipients := addressed(l, body.Text).calls
			if len(recipients) == 0 {
				continue
			}
			c.calls[l.ID] = recipients
			if l.Assistant {
				if count == stopAfter {
					c.blocked[l.ID] = true
					pending = append(pending, l.ID)
				} else {
					count++
				}
			}
		}
	}
	c.pause = pause
	c.paused = count == stopAfter && pause == ""
	return c
}

func stops(t []roomstore.Line, _ string, _ int) bool { return classify(t).paused }

func lastPersonLine(t []roomstore.Line) string {
	for _, l := range slices.Backward(t) {
		if personsLine(l) || l.Kind == assistantwire.RoomKindContinue {
			return l.ID
		}
	}
	return ""
}

func continued(l roomstore.Line) string {
	var body assistantwire.RoomContinue
	_ = json.Unmarshal(l.Body, &body)
	return body.Pause
}

// nextTurn reads the first unhandled request. It leaves later calls on the
// numbered log, including ones arriving while another turn is busy.
func nextTurn(t []roomstore.Line, qs []*question, r roomstore.Room, me string) (Turn, int64) {
	c := classify(t)
	for i, l := range t {
		if l.Seq == 0 || c.blocked[l.ID] {
			continue
		}
		calls := c.calls[l.ID]
		if l.Assistant && l.Side == me && len(calls) > 0 && !l.Collected {
			if answers := c.answersFor(l.ID); answers != nil {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Returned: true, Lines: linesOf(answers, r, me)}, r.Heard
			}
		}
		resumed := c.resumed[l.ID]
		if l.Seq <= r.Heard && (!resumed || l.Collected) {
			continue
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
		turn := Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Lines: linesOf(background, r, me), Earlier: earlier, Resumed: resumed}
		if l.Side == me && !l.Assistant {
			turn.Owner = &OwnerLine{ID: l.ID, Text: turn.Call.Text}
		}
		return turn, l.Seq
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
