package rooms

import (
	"encoding/json"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// The questions of a room, read from its lines: what was asked, who answered and whether it is over. Only the host's
// closed event ends one; until then each side's newest answer counts.

// question is a question as a room's lines have it.
type question struct {
	line    roomstore.Line
	body    assistantwire.RoomAskBody
	asked   []string                  // the sides asked: who left before it closed is asked no more
	answers map[string]roomstore.Line // the newest answer of each of them before it closed
	closed  *roomstore.Line           // the host's event
}

// questions are the questions among lines, in the order they were asked. lines are a room's ask and answer lines and its
// closed and left events in the store's order: the numbered ones first, then ours without a number. So an answer of ours
// that waits for its number counts while the question is open, and not after. people are the room's sides.
func questions(lines []roomstore.Line, people []roomstore.Person) []*question {
	known, gone := map[string]bool{}, map[string]bool{}
	for _, p := range people {
		known[p.Side] = true
	}
	var out []*question
	byLine := map[string]*question{}
	for _, l := range lines {
		switch l.Kind {
		case assistantwire.RoomKindAsk:
			q := &question{line: l, body: askBody(l), answers: map[string]roomstore.Line{}}
			for _, side := range q.body.People {
				if known[side] && !gone[side] && side != l.Side && !slices.Contains(q.asked, side) {
					q.asked = append(q.asked, side)
				}
			}
			out, byLine[l.ID] = append(out, q), q
		case assistantwire.RoomKindAnswer:
			if q := byLine[answerBody(l).Ask]; q != nil && q.closed == nil && slices.Contains(q.asked, l.Side) {
				q.answers[l.Side] = l
			}
		case assistantwire.RoomKindEvent:
			switch b := eventBody(l); b.What {
			case assistantwire.RoomAskClosed:
				if q := byLine[b.Ask]; q != nil && q.closed == nil {
					q.closed = &l
				}
			case assistantwire.RoomLeft:
				gone[b.Side] = true
				for _, q := range out {
					if q.closed == nil {
						q.asked = slices.DeleteFunc(q.asked, func(side string) bool { return side == b.Side })
						delete(q.answers, b.Side)
					}
				}
			}
		}
	}
	return out
}

// find is the question of the ask line id, nil for none.
func find(qs []*question, id string) *question {
	if i := slices.IndexFunc(qs, func(q *question) bool { return q.line.ID == id }); i >= 0 {
		return qs[i]
	}
	return nil
}

// missing are the sides asked that have not answered.
func (q *question) missing() []string {
	out := []string{}
	for _, side := range q.asked {
		if _, ok := q.answers[side]; !ok {
			out = append(out, side)
		}
	}
	return out
}

// waits reports that the question asks side, which has not answered, and is open.
func (q *question) waits(side string) bool {
	_, answered := q.answers[side]
	return q.closed == nil && !answered && slices.Contains(q.asked, side)
}

// agreed reports that the question is over with something that holds if yes, and that everybody asked said yes, of whom
// there is at least one.
func (q *question) agreed() bool {
	if q.closed == nil || q.body.IfYes == "" || len(q.answers) == 0 || len(q.missing()) > 0 {
		return false
	}
	for _, l := range q.answers {
		if !answerBody(l).Yes {
			return false
		}
	}
	return true
}

// state is the question as the owner's page reads it.
func (q *question) state() *assistantwire.RoomAskState {
	out := &assistantwire.RoomAskState{Answers: []assistantwire.RoomAskAnswer{}, Missing: q.missing(), Over: q.closed != nil,
		Agreed: q.agreed()}
	for _, side := range q.asked {
		if l, ok := q.answers[side]; ok {
			b := answerBody(l)
			out.Answers = append(out.Answers, assistantwire.RoomAskAnswer{Side: side, Yes: b.Yes, Note: b.Note, Person: b.Person,
				At: l.At})
		}
	}
	return out
}

// view is the question as the assistant reads it; people are the room's sides as a page shows them.
func (q *question) view(me string, people map[string]assistantwire.RoomPerson) Question {
	out := Question{Line: q.line.ID, By: people[q.line.Side], Mine: q.line.Side == me, Text: q.body.Question, IfYes: q.body.IfYes,
		At: q.line.At, Until: q.body.Until, Waits: q.waits(me), Over: q.closed != nil, Agreed: q.agreed()}
	for _, side := range q.asked {
		l, ok := q.answers[side]
		if !ok {
			out.Missing = append(out.Missing, people[side])
			continue
		}
		b := answerBody(l)
		out.Answers = append(out.Answers, Reply{By: people[side], Yes: b.Yes, Note: b.Note, Person: b.Person, At: l.At})
	}
	return out
}

func askBody(l roomstore.Line) (b assistantwire.RoomAskBody) {
	_ = json.Unmarshal(l.Body, &b)
	return b
}

func answerBody(l roomstore.Line) (b assistantwire.RoomAnswerBody) {
	_ = json.Unmarshal(l.Body, &b)
	return b
}
