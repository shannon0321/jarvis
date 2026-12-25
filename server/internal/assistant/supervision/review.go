package supervision

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type TaskReview = todorecord.TaskReview

type TaskHandoffTarget = todorecord.TaskHandoffTarget

type TaskHandoff = todorecord.TaskHandoff

// StalledReworkRounds returns the effective consecutive stalled rework count for the current
// supervision round. It reconstructs cleanly from persisted Reviews JSON (without needing a new DB column)
// and treats legacy/unaccounted Round counts conservatively as stalled for full backward compatibility.
func StalledReworkRounds(reviews []TaskReview, round, stalled int) int {
	if round <= 0 {
		return 0
	}
	var last *TaskReview
	for i := len(reviews) - 1; i >= 0; i-- {
		r := &reviews[i]
		if (r.Verdict == "accepted" && !r.UserCheck) || r.Verdict == "cancelled" {
			break
		}
		if r.Verdict == "rework" {
			last = r
			break
		}
	}
	if last == nil {
		return max(stalled, round)
	}
	base := last.StalledReworkRounds
	if last.ReworkKind == "" && last.StalledReworkRounds == 0 {
		base = max(1, last.Round)
	}
	if round > last.Round {
		base += round - last.Round
	}
	return max(stalled, base)
}

// ApplyReworkAccounting updates round and stalled rework counters for one rework verdict.
func ApplyReworkAccounting(reviews []TaskReview, round, stalled *int, kind string) (int, int) {
	cur := StalledReworkRounds(reviews, *round, *stalled)
	*round++
	switch kind {
	case "external_input":
		*stalled = cur
	case "substantive_new":
		*stalled = 0
	default:
		*stalled = cur + 1
	}
	return *round, *stalled
}

// EndPark closes the historical wait and consumes only the deadline that belonged to it.
func EndPark(reviews []TaskReview, parkedAt, at time.Time, previous *time.Time, next **time.Time, note *string, consumeCheck bool) {
	for i := len(reviews) - 1; i >= 0; i-- {
		review := &reviews[i]
		if review.Verdict != "parked" || !review.At.Equal(parkedAt) {
			continue
		}
		review.ParkEndedAt = at
		if i+1 < len(reviews) {
			review.ParkEndedAt = reviews[i+1].At
		}
		if consumeCheck && previous != nil && *next == previous && CheckKey(*previous) == CheckKey(review.Until) {
			*next, *note = nil, ""
		}
		return
	}
}

// Unparked is state with a park ended: running again (ResumedState); any other state as it is.
func Unparked(state string, round int) string {
	if state == "parked" {
		return ResumedState(round)
	}
	return state
}

func ResumedState(round int) string { return todorecord.ResumedState(round) }
