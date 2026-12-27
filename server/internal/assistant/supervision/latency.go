package supervision

import "time"

// CompletionGather joins simultaneous completions without waiting for a routine digest.
const CompletionGather = 200 * time.Millisecond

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

// NeedsReview keeps reviews separate from questions that can join a running Main turn.
func (g Signal) NeedsReview() bool { return g.WorkerReview() || g.Kind == MainCloseout }

// CanJoinTurn distinguishes input and announcements from reviews that require idle.
func (g Signal) CanJoinTurn() bool {
	return g.Kind == "worker_input" || g.Completion() && !g.NeedsReview()
}

// Routine identifies news subject to an attached supervisor Agent's busy and spacing policy.
func (g Signal) Routine() bool {
	return !g.SupervisorUp && !g.Handoff && (g.Kind == "check_due" || g.Kind == "worker_stopped")
}

// Window anchors gathering to the first occurrence. A bound worker review can advance a routine digest.
func (g Signal) Window(routine, completion time.Duration) time.Duration {
	switch {
	case g.SupervisorUp:
		return 0
	case g.Routine() && !g.WorkerReview():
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
