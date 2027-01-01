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
	lines   []roomstore.Line
	calls   map[string][]Mention
	answers map[string][]roomstore.Line
	typed   map[string]bool
	stopped map[string]bool
}

// Only this installation's snapshot can address a turn. An explicit
// address wins over a human reply. An assistant's quote is context only.
func addressed(l roomstore.Line, text string) addresses {
	var names addressBook
	if len(l.Names) == 0 || json.Unmarshal(l.Names, &names) != nil || len(names) == 0 {
		return addresses{plain: text}
	}
	return names.resolve(text, l.Side, l.Assistant)
}

// FinalOutcome keeps a plain final message terminal unless it explicitly
// addresses another assistant. Older peers receive the original untyped text.
func (r Room) FinalOutcome(text string) string {
	if !r.TasksReady {
		return ""
	}
	if len(addressesIn(taskURLs.ReplaceAllString(text, " "), r.Me.Side, true, append([]assistantwire.RoomPerson{r.Me}, r.Others...)).calls) > 0 {
		return assistantwire.RoomOutcomeMessage
	}
	return assistantwire.RoomOutcomeConclusion
}

func classify(t []roomstore.Line) conversation {
	c := conversation{lines: t, calls: map[string][]Mention{}, answers: map[string][]roomstore.Line{}, typed: map[string]bool{}, stopped: map[string]bool{}}
	for _, l := range t {
		recipients, answer, _, typed := callOf(l)
		c.typed[l.ID] = typed
		if l.Stopped {
			c.stopped[l.ID] = true
		}
		if l.Assistant && len(c.calls[answer]) > 0 {
			c.answers[answer] = append(c.answers[answer], l)
		}
		if len(recipients) > 0 {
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

	q := c.legacyQueue(t[:end])
	// A host pause can also be evidence of a missed incoming call when
	// the two sides did not recognize the same names.
	if q.stop != nil {
		heard = q.stop.Seq
	}
	if len(q.pending) > 0 {
		heard = min(heard, q.pending[0].Seq-1)
	}
	return heard
}

type legacyQueue struct {
	stop    *roomstore.Line
	pending []*roomstore.Line
	blocked map[string]bool
}

// legacyQueue reconstructs the limited caller's queue from the numbered
// prefix. A host stop identified a Continue, but only locally recognized
// calls spent the allowance. A person cleared the queue without releasing it.
func (c conversation) legacyQueue(t []roomstore.Line) legacyQueue {
	const batch = 3
	free := batch
	q := legacyQueue{blocked: map[string]bool{}}
	for i, l := range t {
		switch {
		case l.Seq == 0:
			return q
		case personsLine(l):
			free, q.stop, q.pending = batch, nil, nil
		case l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomStopped:
			q.stop = &t[i]
		case q.stop != nil && l.Kind == assistantwire.RoomKindContinue:
			var action assistantwire.RoomContinue
			if json.Unmarshal(l.Body, &action) == nil && action.Pause == q.stop.ID {
				n := min(batch, len(q.pending))
				for _, released := range q.pending[:n] {
					delete(q.blocked, released.ID)
				}
				free, q.stop, q.pending = batch-n, nil, q.pending[n:]
			}
		case l.Assistant && len(c.calls[l.ID]) > 0:
			if free > 0 {
				free--
			} else {
				q.pending = append(q.pending, &t[i])
				if l.Limited {
					q.blocked[l.ID] = true
				}
			}
		}
	}
	return q
}

// nextTurn reads the first unhandled request. It leaves later calls on the
// numbered log, including ones arriving while another turn is busy.
func (c conversation) nextTurn(qs []*question, r roomstore.Room, me string) (Turn, int64) {
	t := c.lines
	after := c.callCursor(t, r.Heard)
	// A cursor cannot cross a queued request. Later, unrelated inputs still
	// run and have their own admission receipts while this gap is open.
	var gap int64
	var blocked map[string]bool
	for i, l := range t {
		if l.Seq == 0 {
			continue
		}
		calls := c.calls[l.ID]
		// A local reply can commit before Admit and before the host assigns
		// it a number. It settles either direction of delivery.
		if l.Collected || slices.ContainsFunc(c.answers[l.ID], func(reply roomstore.Line) bool { return reply.Side == me }) {
			continue
		}
		requested := slices.ContainsFunc(calls, func(m Mention) bool { return m.Side == me })
		if l.Stopped || c.stopped[l.Call] {
			if gap == 0 && l.Seq > r.Heard && (requested || l.Call != "" && l.Side == me) {
				gap = l.Seq
			}
			continue
		}
		if l.Assistant && l.Side == me && len(calls) > 0 && !c.typed[l.ID] {
			if l.Limited && blocked == nil {
				blocked = c.legacyQueue(t).blocked
			}
			if blocked[l.ID] {
				continue
			}
			if answers := c.answersFor(l.ID); answers != nil {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Returned: true, Lines: linesOf(answers, r, me)}, r.Heard
			}
		}
		if l.Seq <= after {
			continue
		}
		until := max(r.Heard, l.Seq)
		if gap != 0 {
			until = gap - 1
		}
		if l.Seq > r.Heard {
			if l.Call != "" && l.Side == me {
				return Turn{Call: linesOf([]roomstore.Line{l}, r, me)[0], Result: l.Todo, Answers: l.Call}, until
			}
			if ask := closedQuestion(l); ask != "" {
				if q := find(qs, ask); q != nil && !q.line.Collected && q.line.Side == me && q.closed != nil && q.closed.ID == l.ID {
					return Turn{Call: linesOf([]roomstore.Line{q.line}, r, me)[0], Questions: []Question{q.view(me, peopleOf(r))}}, until
				}
			}
		}
		if !requested || l.Kind == assistantwire.RoomKindRoomTask && (l.Task == nil || l.Task.ReadOnly || l.Task.Rev != l.Seq) {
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
		return turn, until
	}
	return Turn{}, r.Heard
}

func (c conversation) needsReview(answers []roomstore.Line, me string) bool {
	// A callback covers its own answer only. Other recipients' evidence
	// may be outside the callback's background, regardless of arrival order.
	for _, l := range answers {
		if slices.ContainsFunc(c.calls[l.ID], func(m Mention) bool { return m.Side == me }) {
			continue
		}
		if l.Kind == assistantwire.RoomKindRoomTask || saidBody(l).Outcome == assistantwire.RoomOutcomeMessage {
			return true
		}
	}
	return false
}

// answersFor returns the first reply from each recipient once all have answered.
func (c conversation) answersFor(call string) []roomstore.Line {
	replies := c.answers[call]
	var answers []roomstore.Line
	for _, m := range c.calls[call] {
		i := slices.IndexFunc(replies, func(l roomstore.Line) bool { return l.Seq != 0 && l.Side == m.Side })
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
