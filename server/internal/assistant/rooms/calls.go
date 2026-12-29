package rooms

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

const (
	stopAfter      = 3
	groupStopAfter = stopAfter
	answerWindow   = 2 * time.Minute
)

// A call consumes one place regardless of the number of recipients. An
// answer has its own identity and never needs to address its caller.
type conversation struct {
	calls   map[string][]Mention
	paused  bool
	pause   string
	blocked map[string]bool
	resumed map[string]time.Time
}

func classify(t []roomstore.Line) conversation {
	c := conversation{calls: map[string][]Mention{}, blocked: map[string]bool{}, resumed: map[string]time.Time{}}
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
				c.resumed[id] = l.At
			}
			pending = pending[count:]
		case assistantwire.RoomKindSaid:
			if !l.Assistant {
				count, pause, pending = 0, "", nil
			}
			var names []assistantwire.RoomPerson
			if len(l.Names) == 0 || json.Unmarshal(l.Names, &names) != nil {
				continue
			}
			recipients := Calls(saidBody(l).Text, l.Side, l.Assistant, names)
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
func nextTurn(t []roomstore.Line, qs []*question, r roomstore.Room, me string, now time.Time) (Turn, int64, time.Time) {
	c := classify(t)
	var due time.Time
	for i, l := range t {
		if l.Seq == 0 || c.blocked[l.ID] {
			continue
		}
		calls := c.calls[l.ID]
		if l.Assistant && l.Side == me && len(calls) > 0 && !l.Collected {
			start := l.At
			if at, ok := c.resumed[l.ID]; ok {
				start = at
			}
			deadline := start.Add(answerWindow)
			answers, missing := answersFor(l, calls, t[i+1:], deadline, !now.Before(deadline))
			if len(missing) == 0 || !now.Before(deadline) {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Returned: true, Lines: linesOf(answers, r, me), Missing: missing}, r.Heard, due
			}
			if due.IsZero() || deadline.Before(due) {
				due = deadline
			}
		}
		_, resumed := c.resumed[l.ID]
		if l.Seq <= r.Heard && (!resumed || l.Collected) {
			continue
		}
		if l.Call != "" && l.Side == me {
			return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Result: l.Todo, Answers: l.Call}, l.Seq, due
		}
		if l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomAskClosed {
			if q := find(qs, eventBody(l).Ask); q != nil && q.line.Side == me && q.closed != nil && q.closed.ID == l.ID {
				return Turn{Call: linesOf([]roomstore.Line{q.line}, r, me)[0], Questions: []Question{q.view(me, peopleOf(r))}}, l.Seq, due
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
		return turn, l.Seq, due
	}
	return Turn{}, r.Heard, due
}

func answersFor(call roomstore.Line, recipients []Mention, later []roomstore.Line, deadline time.Time, expired bool) ([]roomstore.Line, []string) {
	var answers []roomstore.Line
	var missing []string
	for _, m := range recipients {
		var answer roomstore.Line
		for _, l := range later {
			if l.At.After(deadline) || l.Side != m.Side || !l.Assistant || l.Kind != assistantwire.RoomKindSaid || l.Seq == 0 {
				continue
			}
			id := saidBody(l).Answers
			if id == call.ID {
				answer = l
				break
			}
			if expired && m.Legacy && id == "" && answer.ID == "" {
				answer = l
			}
		}
		if answer.ID == "" {
			missing = append(missing, m.Name)
		} else {
			answers = append(answers, answer)
		}
	}
	return answers, missing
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
