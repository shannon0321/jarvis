package supervision

import "time"

// CompletionGather is how long an acceptance or a hand-off's result waits for other signals to go out with it, so the
// conversation above a finished to-do hears of it within seconds. A worker's ordinary turn end is routine instead
// (Signal.Routine): each wake of a long conversation costs far more than the seconds saved.
const CompletionGather = 3 * time.Second

// Completion reports whether a signal of kind says that work of a to-do finished and waits to be looked at: its
// supervisor or the hub accepted it, or its worker stopped (its turn ended, it reported done, or a handoff came back).
func Completion(kind string) bool { return kind == "accepted" || kind == "worker_stopped" }

// Completion reports whether g is a completion report (Completion).
func (g Signal) Completion() bool { return Completion(g.Kind) }

// WorkerReview includes the scheduled early completion fallback as well as
// settled turns. Only a settled turn can require an immediate decision.
func (g Signal) WorkerReview() bool {
	return g.Kind == "worker_stopped" && g.Session != "" && !g.Handoff && g.Report == ""
}

// Routine reports whether g is an ordinary update, a due check or a worker's turn ending, that waits the routine
// window so that ones arriving close together make one wake. A question, a fault, a closeout, a hand-off's result and
// whatever is sent above are not.
func (g Signal) Routine() bool {
	return !g.SupervisorUp && !g.Handoff && (g.Kind == "check_due" || g.Kind == "worker_stopped")
}

// Window is how long after it is raised g may wait for others: none when it is sent above, the whole routine window
// when it is routine, else Gather. A worker's fault, question and closeout are due at once whatever this says
// (channels.SignalDescriptor.DueAt).
func (g Signal) Window(routine, completion time.Duration) time.Duration {
	switch {
	case g.SupervisorUp:
		return 0
	case g.Routine():
		return routine
	}
	return Gather(routine, completion, g.Completion())
}

// Gather is a signal's merge window: a completion report's is completion, but never longer than the routine one.
func Gather(routine, completion time.Duration, isCompletion bool) time.Duration {
	if isCompletion && completion < routine {
		return completion
	}
	return routine
}

// Unspaced reports whether a recipient's group goes out without waiting for that recipient's routine cooldown or batch:
// a signal in it waits on a decision (immediate), or it carries a completion report to a recipient that acts on
// completions (the main conversation, a to-do's supervisor Agent) while no batch interval the owner set (interval)
// holds that recipient's messages.
func Unspaced(immediate, completion, actsOnCompletion bool, interval time.Duration) bool {
	return immediate || completion && actsOnCompletion && interval <= 0
}
