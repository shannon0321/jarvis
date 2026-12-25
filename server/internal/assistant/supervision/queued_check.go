package supervision

import (
	"slices"
	"time"
)

// FirstCheckIn is how long after its Agent starts a planned task's first check falls due when the plan gives no
// check_in. A start still waiting for its prerequisites keeps its check that far ahead (WaitsForPrerequisites).
const FirstCheckIn = 20 * time.Minute

// PlanCheckAt is when a planned task's first check falls due for work that starts at now: its check_in (a duration or
// an RFC 3339 time), else FirstCheckIn later.
func PlanCheckAt(checkIn string, now time.Time) (time.Time, error) {
	if checkIn == "" {
		return now.UTC().Add(FirstCheckIn), nil
	}
	return ParseParkUntil(checkIn, now)
}

// StartCheckAt is PlanCheckAt for a start that waited in a queue: a check_in time that passed meanwhile gives
// FirstCheckIn.
func StartCheckAt(checkIn string, now time.Time) time.Time {
	if at, err := PlanCheckAt(checkIn, now); err == nil {
		return at
	}
	return now.UTC().Add(FirstCheckIn)
}

// WaitsForPrerequisites reports whether a to-do that no worker Agent works on yet still waits, as planned, for its
// after prerequisites. Its start is gated by them and waits unclaimed in the prerequisite queue, or in its workspace's
// queue when it shares a checkout with one (q). Everything blocking it (blockers, read only then) must be one of its
// prerequisites (after) that is still open (AwaitingPrerequisites).
func WaitsForPrerequisites(gated bool, q *TaskQueue, blockers func() []string, after []string, open func(id string) bool) bool {
	if !gated || q == nil || q.Claimed || q.Key != RequestGateKey && q.Key != WorkspaceQueueKey {
		return false
	}
	return AwaitingPrerequisites(blockers(), after, open)
}

// AwaitingPrerequisites reports whether everything blocking a start (blockers) is one of its after prerequisites
// (after) and still open. Until they finish there is nothing to check, so its due check is no reason to wake its
// supervisor. A blocker that is missing, failed, cancelled, finished without satisfying the start, or no prerequisite
// at all leaves the start stuck: that is no wait, and its check falls due as ever.
func AwaitingPrerequisites(blockers, after []string, open func(id string) bool) bool {
	if len(blockers) == 0 {
		return false
	}
	for _, id := range blockers {
		if !slices.Contains(after, id) || !open(id) {
			return false
		}
	}
	return true
}

// StartArmsCheck reports whether a queued start that just got its Agent may have its first check armed, given its
// ledger's control phase. It may not while the owner decides. While the ledger waits outside, it may only when the
// wait is a parking that waits for nothing but its time (DatePark) and no external condition holds (external): that
// parking ends with the start.
func StartArmsCheck(phase string, park *TaskReview, dateKind string, external bool) bool {
	switch phase {
	case WaitingHuman:
		return false
	case WaitingExternal:
		return DatePark(park, dateKind) && !external
	}
	return true
}

// Defers is how many deferrals in a row the decision's liveness record counts (0: none kept).
func (d LivenessDecision) Defers() int {
	if d.NextState == nil {
		return 0
	}
	return d.NextState.DeferCount
}
