package supervision

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// NoEffectCap is how many supervision runs in a row may change nothing on a to-do before Persona stops waking for it.
// A turn that only writes text makes no tool call for a repetition gate to count, so the runs themselves are the bound.
const NoEffectCap = 5

// Breaker is what the supervision circuit breaker reads of one to-do.
type Breaker struct {
	Runs []Run
	// Progress: when anything outside a supervision run moved the to-do (a review, a spec change, a new Agent).
	Progress []time.Time
	// Supervisors: the sessions whose completed turns are no progress. A supervisor Agent that also works its own
	// to-do would otherwise close the breaker with the very turns that loop.
	Supervisors []string
	// Workers lists the to-do's Agent sessions; asked only once the runs reach the cap.
	Workers func() []proto.Session
	Now     time.Time
}

// Stopped reports whether the breaker is open: the latest NoEffectCap finished runs changed nothing and all of them
// started after the to-do last moved. since is the start of the run that reached the cap, so one stop keeps one
// identity until progress closes the breaker.
func (b Breaker) Stopped() (since time.Time, stopped bool) {
	var progress time.Time
	for _, at := range b.Progress {
		if at.After(progress) {
			progress = at
		}
	}
	if since, stopped = stoppedSince(b.Runs, progress); !stopped || b.Workers == nil {
		return since, stopped
	}
	for _, c := range b.Workers() {
		// A completion stamped after now comes from a computer whose clock runs ahead and says nothing.
		if at := c.CompletedAt; at != nil && !at.After(b.Now) && at.After(progress) && !slices.Contains(b.Supervisors, c.SessionID) {
			progress = *at
		}
	}
	return stoppedSince(b.Runs, progress)
}

func stoppedSince(runs []Run, progress time.Time) (time.Time, bool) {
	n := 0
	for i := len(runs) - 1; i >= 0 && runs[i].Summary.Action == NoEffect && runs[i].At.After(progress); i-- {
		n++
	}
	if n < NoEffectCap {
		return time.Time{}, false
	}
	return runs[len(runs)-n+NoEffectCap-1].At, true
}

// HeldWhileStopped reports whether g is a routine or watchdog wake an open breaker holds back. A worker's question or
// report, a lost worker, a change of the to-do's state and a line sent above still go through.
func HeldWhileStopped(g Signal) bool {
	if g.SupervisorUp || g.Handoff {
		return false
	}
	switch g.Kind {
	case "check_due", "worker_stopped":
		return true
	case "worker_fault":
		return g.FaultKind == FaultTaskStalled || g.FaultKind == "turn_error"
	}
	return false
}
