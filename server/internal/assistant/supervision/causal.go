package supervision

import (
	"maps"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Coverage = todorecord.Coverage

// CausalTurn is the coordinate of a worker turn that every worker-origin signal and every verdict carries: the native
// turn's id (turn: nil on nodes that do not report one) with the to-do's work stretch, which starts at each turn start
// (WorkerTurnKey of an open turn). A later stretch of the same native turn is another coordinate, and a report and the
// end of its turn are one.
func CausalTurn(turn *proto.TurnState, stretch time.Time) string {
	id := ""
	if turn != nil {
		id = turn.ID
	}
	return WorkerTurnKey(id, true, stretch, stretch, true)
}

// Covers reports whether this verdict already ruled on the turn worker stop g ends, so telling the stop would wake a
// supervisor a second time for one worker turn: a rework of the same coordinate and session (its message waits for
// the turn's end), or a wait (parked, or a running worker's armed check) made after a signal of that turn was told,
// each recorded after any done report g carries. A stop of a later turn or stretch, the first notice of a turn, a
// hand-off result, or one whose done report came after the verdict is news.
func covers(c Coverage, g Signal) bool {
	if c.Turn == "" || g.Handoff || g.WorkerTurn != c.Turn || c.Session != "" && g.Session != "" && c.Session != g.Session {
		return false
	}
	if c.Verdict != "rework" && (c.Verdict != "parked" || !c.Told) {
		return false
	}
	return g.ReportSaid == "" || c.At.After(g.ReportAt)
}

// ToldTurns remembers, by to-do, the causal coordinate of the last worker turn a delivered signal told a supervisor
// of. It lives in memory: after a restart a wait covers no turn until a signal of it is told again, so a stop is told
// rather than lost.
type ToldTurns struct {
	mu    sync.Mutex
	turns map[string]string
	last  map[string]Told
}

// Told is the last message that reached a to-do's supervisor: the signal's kind, the turn it told of ("" when the
// signal names none, as a due check) and the session that has messaged the worker since.
type Told struct{ Signal, Turn, AnsweredBy string }

// Note records delivered signal g and its turn, when it has one. One for the conversation above a supervisor Agent
// (SupervisorUp) is nothing that Agent was told.
func (t *ToldTurns) Note(g Signal) {
	if g.Todo == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.turns == nil {
		t.turns, t.last = map[string]string{}, map[string]Told{}
	}
	if g.WorkerTurn != "" {
		t.turns[g.Todo] = g.WorkerTurn
	}
	if !g.SupervisorUp {
		t.last[g.Todo] = Told{Signal: g.Kind, Turn: g.WorkerTurn}
	}
}

// Answered records that session by messaged todo's worker.
func (t *ToldTurns) Answered(todo, by string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if told, ok := t.last[todo]; ok {
		told.AnsweredBy = by
		t.last[todo] = told
	}
}

// Last is the last message about todo that reached its supervisor (zero: none).
func (t *ToldTurns) Last(todo string) Told {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last[todo]
}

// Turn is the coordinate last told for todo ("" none).
func (t *ToldTurns) Turn(todo string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.turns[todo]
}

// Keep forgets every to-do open does not keep.
func (t *ToldTurns) Keep(open func(id string) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	maps.DeleteFunc(t.turns, func(id, _ string) bool { return !open(id) })
	maps.DeleteFunc(t.last, func(id string, _ Told) bool { return !open(id) })
}

// StaleStop reports whether a worker_stopped signal g no longer needs telling: its to-do reached a state no stop
// changes (state, as ReviewState gives it), the park in force (nil: none) was recorded after it was raised, or the
// latest verdict already covers its turn (Coverage.Covers).
func StaleStop(state string, park *TaskReview, covered Coverage, g Signal) bool {
	switch state {
	case "accepted", "cancelled", MainCloseout:
		return true
	case "parked":
		if park != nil && !g.At.After(park.At) {
			return true
		}
	}
	return covers(covered, g)
}

// Superseded reports whether g, raised before the task's latest review (last), was acted on by it, so delivering g
// now would only wake its recipient again for what is handled:
//   - a stall, always: the stall watch raises it again on its next look if it still holds;
//   - a stop, a turn error or a progress or done report, after a rework, acceptance or close;
//   - a turn error or a progress or done report while the wait last recorded is still current (parked); a stop
//     then is StaleStop's, and once the wait ends what it held flows again.
//
// A question or blocked report and a native question card are never: a review does not answer them.
func Superseded(g Signal, last *TaskReview, parked bool) bool {
	if last == nil || g.At.IsZero() || !g.At.Before(last.At) || g.NativeWorkerQuestion() || g.Handoff {
		return false
	}
	// A rework targets one member. Its timestamp cannot speak for another
	// member or turn, even when that occurrence was waiting before the verdict.
	if h := last.Handoff; last.Verdict == "rework" && h != nil && g.Session != "" {
		if g.Session != h.Session || g.Machine != "" && g.Machine != h.Machine {
			return false
		}
		if g.WorkerTurn != "" && g.WorkerTurn != last.WorkerTurn {
			return false
		}
	}
	if g.Kind == "worker_fault" && g.FaultKind == FaultTaskStalled {
		return true
	}
	held := g.Kind == "worker_fault" && g.FaultKind == "turn_error" || g.Kind == "worker_input" && (g.Report == "progress" || g.Report == "done")
	switch last.Verdict {
	case "rework", "accepted", "cancelled":
		return held || g.Kind == "worker_stopped"
	case "parked":
		return held && parked
	}
	return false
}
