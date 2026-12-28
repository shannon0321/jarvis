package prompts

import "strings"

// SupervisionWaitingReport is a supervision report queued for a conversation while its turn runs: its to-do and the
// signal's kind, or task_stalled where the signal is about a task that nothing moves.
type SupervisionWaitingReport struct {
	ID, Title, Kind string
}

// SupervisionWaiting is the one line a tool result of the main conversation carries while supervision reports wait for
// its turn to end, so the turn hears of them at its next tool call. It names them; it never carries their text.
type SupervisionWaiting struct {
	Reports []SupervisionWaitingReport
}

// RenderSupervisionWaiting renders the line naming the waiting reports.
func RenderSupervisionWaiting(w SupervisionWaiting) string {
	return strings.TrimSpace(render("assistant/supervision_waiting", w))
}
