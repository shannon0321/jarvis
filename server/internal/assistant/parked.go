package assistant

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const reviewParked = todo.ReviewParked

// What a parked task waits on (task_review waiting_on).
const (
	parkOwnerPriority = todo.ParkOwnerPriority // legacy reads only
	parkSomeoneElse   = "someone_else"         // another person has to do or answer something
	parkExternalEvent = "external_event"       // something outside has to happen (a release, a result, a fix upstream)
	parkDate          = "date"                 // nothing but the time
)

var parkWaitingOn = []string{parkSomeoneElse, parkExternalEvent, parkDate}

type Parked = todo.Parked

var parseParkUntil = supervision.ParseParkUntil

// readWait is a wait's park: until when, and what for. A wait that names what it waits on outside (its gate: the
// Agent's own label, summary, actor and link, or an older caller's on or source) is a park on an external event, which
// keeps those words for the apps to show; any other is a check on the date (a running check while a bound Agent works,
// supervision.RunningCheck). Its reason is the gate's summary, else its note.
func readWait(w supervision.Wait, now time.Time) (Parked, error) {
	until := cmp.Or(strings.TrimSpace(w.In), w.Until)
	at, err := parseParkUntil(until, now)
	if err != nil {
		return Parked{}, err
	}
	gate, on := w.Gate(), parkDate
	if w.External() {
		on = parkExternalEvent // something outside its Agents: a legal park whatever they do
	}
	return Parked{Reason: clip(oneLine(cmp.Or(gate.Summary, w.Note, w.For)), 200), Until: at, WaitingOn: on, After: w.After, Gate: gate}, nil
}

// roomNews takes one peer snapshot per room, from its oldest active wait.
// Matching tasks join the same Main digest, each retaining its own receipt.
func (s *Service) roomNews(ctx context.Context, tasks []Todo, now time.Time) map[string]roomstore.PeerMessages {
	from := map[string]int64{}
	for _, t := range tasks {
		r := t.Supervision.Parking()
		if g := r.RoomWait(); g != nil && r.Until.After(now) {
			if seq, ok := from[g.RoomID]; !ok || g.RoomSeq < seq {
				from[g.RoomID] = g.RoomSeq
			}
		}
	}
	news := map[string]roomstore.PeerMessages{}
	for room, seq := range from {
		messages, err := s.rooms.PeerMessagesAfter(ctx, room, seq)
		if err != nil {
			s.logf("room %s: check waits: %v", room, err)
			continue
		}
		news[room] = messages
	}
	return news
}

// wakePark checks durable inputs before the usual check_due pass, including after a restart.
func (s *Service) wakePark(ctx context.Context, t Todo, now time.Time, news map[string]roomstore.PeerMessages) Todo {
	r := t.Supervision.Parking()
	if r == nil || !r.Until.After(now) {
		return t
	}
	if room := r.RoomWait(); room != nil {
		if !news[room.RoomID].After(room.RoomSeq, room.RoomLine) {
			return t
		}
	} else if !supervision.PredecessorsClosed(r, func(id string) bool { p, ok := s.todoNow(id); return ok && p.DoneAt != nil }, now) {
		return t
	}
	if _, _, err := s.updateSupervisionAt(ctx, t.ID, now, func(v *Supervision) bool {
		return supervision.WakePark(v.Parking(), &v.NextCheckAt, r.At, now)
	}); err != nil {
		s.logf("task %s: wake parked check: %v", t.ID, err)
	}
	if cur, ok := s.todoNow(t.ID); ok {
		return cur
	}
	return t
}

func decisionEndsPark(source string) bool {
	return source == managerstore.DecisionManual || source == managerstore.DecisionCard || source == managerstore.DecisionThread
}

// parkWaitsForDecision: a task parked waiting on on waits for an answer (the owner's call, or someone else's), which
// a decision of the owner's recorded on it may be.
func parkWaitsForDecision(on string) bool {
	return on == parkOwnerPriority || on == parkSomeoneElse || on == parkTodoHandoff
}

// decidedPark is the latest park of v that a recorded decision ended (parkDecided), whatever was reviewed since: a
// review that followed it, parking it again included, does not mean its supervisor heard of the decision, so the
// decision is told until a supervision message carried it (DecidedTold). nil when no park of v was ended so.
func (s *Service) parkDecided(ctx context.Context, row managerstore.TodoDecisionRow) {
	if decisionEndsPark(row.Source) { // the owner decided: what its supervisor asked above is answered
		s.endEscalation(ctx, row.TodoID, row.CreatedAt)
	}
	if err := s.endParkOnDecision(ctx, row); err != nil {
		s.logf("task %s: decision %s on a parked task: %v (the watch ends the parking from the stored decision)", row.TodoID, row.ID, err)
	}
}

// endParkOnDecision is parkDecided's work: an error only when the ledger could not be written.
func (s *Service) endParkOnDecision(ctx context.Context, row managerstore.TodoDecisionRow) error {
	if !decisionEndsPark(row.Source) {
		return nil
	}
	t, ok := s.todoNow(row.TodoID)
	if !ok || t.DoneAt != nil || t.Supervision.Parking() == nil {
		return nil
	}
	_, _, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		r := v.Parking()
		if r == nil || !parkWaitsForDecision(r.WaitingOn) ||
			!row.CreatedAt.IsZero() && row.CreatedAt.Before(r.At.Truncate(time.Microsecond)) {
			return false // not parked for an answer, or parked again after this decision (parkDecidedRetry)
		}
		r.Decided = row.ID
		v.State = supervision.ResumedState(v.Round)
		return true
	})
	return err
}

type ParkEvidence = supervision.ParkEvidence
type ParkContact = supervision.ParkContact

// cardChanged tells the to-do lists that ix opened or ended: while it is pending its to-do waits for an answer (fillHolds).
func (s *Service) cardChanged(ix proto.Interaction) {
	if askroute.Gates(ix, asksForInput) && s.activeTodoOf(s.canonical(ix.MachineID), ix.SessionID) != "" {
		s.todosChanged(context.Background())
	}
}

// fillHolds reads what the Agents of list wait on from the books that own it (todo.Holds): the pending cards and the
// condition watches. The to-dos' lock must not be held.
func (s *Service) fillHolds(list ...*Todo) {
	if !slices.ContainsFunc(list, func(t *Todo) bool { return t.DoneAt == nil && t.Supervision != nil }) {
		return
	}
	type card struct {
		machine, session string
		at               time.Time
		owner            bool
	}
	var cards []card
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if askroute.Gates(p.ix, asksForInput) {
			cards = append(cards, card{p.ix.MachineID, p.ix.SessionID, p.ix.CreatedAt, !p.ix.SupervisorPending})
		}
	}
	s.fleet.mu.Unlock()
	var waits []conditions.Hold
	if s.conditions != nil {
		waits = s.conditions.Holding(context.Background())
	}
	if len(cards) == 0 && len(waits) == 0 {
		return
	}
	for _, t := range list {
		for _, c := range cards {
			if t.HeldBy(s.canonical(c.machine), c.session, c.at) {
				t.Holds.Card, t.Holds.Owner = true, t.Holds.Owner || c.owner
			}
		}
		if i := slices.IndexFunc(waits, func(h conditions.Hold) bool { return h.Todo == t.ID && h.Round == conditionRound(*t, h.Ref) }); i >= 0 && t.DoneAt == nil {
			t.Holds.Outside, t.Holds.What = true, waits[i].What
		}
	}
}
