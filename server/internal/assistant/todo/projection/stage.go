package projection

// Stage is where a to-do stands in its lifecycle. StageOf is the one rule for it: its control_phase
// (todo.Supervision.ControlPhaseFor), the section the apps list it in (View) and who holds its next move (actor) are all
// read off it, so what a supervisor, a tool and the owner see of one to-do agrees.
type Stage int

const (
	StageRunning     Stage = iota // its Agents or its supervisor carry it on
	StageClosed                   // done or cancelled
	StageStartFailed              // its Agent did not start: the owner's until a retry, a close, or they give it to Main
	StageAsks                     // someone has to answer: the owner, or the conversation above its supervisor
	StageWaits                    // parked, or an Agent waits for something outside
	StageReview                   // its work is finished and waits for its review
)

// Standing are the facts a stage is decided by. More than one may hold; the first in the order of the fields decides.
type Standing struct{ Closed, StartFailed, Asks, Waits, Review bool }

// StageOf is the stage of a to-do standing at s.
func StageOf(s Standing) Stage {
	switch {
	case s.Closed:
		return StageClosed
	case s.StartFailed:
		return StageStartFailed
	case s.Asks:
		return StageAsks
	case s.Waits:
		return StageWaits
	case s.Review:
		return StageReview
	}
	return StageRunning
}

// stage is the to-do's stage. The rows place an open one more finely than it does: by what its Agents' sessions show now.
func (r *reading) stage() Stage {
	f, sv := r.f, r.f.Supervision
	return StageOf(Standing{Closed: f.closed(), StartFailed: f.StartError != "" && !r.handed(f.startFailedAt()),
		Asks:  len(f.OwnerCards) > 0 || !f.MainPending.IsZero() || sv != nil && sv.Escalation != nil,
		Waits: sv != nil && sv.State == reviewParked && sv.Parked != nil, Review: reviewState(f) == reviewPending})
}
