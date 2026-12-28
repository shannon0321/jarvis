package supervision

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type TaskReview = todorecord.TaskReview

type TaskHandoffTarget = todorecord.TaskHandoffTarget

type TaskHandoff = todorecord.TaskHandoff

// ReworkBatch is the number of rounds granted at the start and by each answer.
const ReworkBatch = 10

func ReworkAvailable(round, limit int) bool {
	return round < max(ReworkBatch, limit)
}

// CanAnswerRework identifies the conversation above or the current Main.
func CanAnswerRework(question *Escalation, self, main string) bool {
	return question != nil && question.ReworkRound != 0 && question.ReplyTo != "" && self != "" &&
		(self == question.ReplyTo || self == main)
}

// GrantRework consumes approval for this exhausted set of rounds once.
func GrantRework(round int, limit *int, question *Escalation) bool {
	if question == nil || question.ReworkRound != round || ReworkAvailable(round, *limit) {
		return false
	}
	*limit = round + ReworkBatch
	return true
}

// RepeatedCriteria finds criteria that failed in each of the last three
// rework rounds. A wait between rounds does not change what was reworked.
func RepeatedCriteria(reviews []TaskReview) []string {
	if len(reviews) == 0 {
		return nil
	}
	last := reviews[len(reviews)-1]
	if last.Verdict != "rework" || last.Round < 3 {
		return nil
	}
	var repeated []string
	for _, check := range last.Checks {
		if !check.Met && !slices.Contains(repeated, check.Criterion) {
			repeated = append(repeated, check.Criterion)
		}
	}
	next := last.Round - 1
	for i := len(reviews) - 2; i >= 0 && len(repeated) > 0; i-- {
		r := reviews[i]
		switch r.Verdict {
		case "accepted", "cancelled", MainCloseout:
			return nil
		case "rework":
			if r.Round != next {
				return nil
			}
			repeated = slices.DeleteFunc(repeated, func(name string) bool {
				return !slices.ContainsFunc(r.Checks, func(c assistantwire.ReviewCheck) bool {
					return !c.Met && c.Criterion == name
				})
			})
			if next == last.Round-2 {
				return repeated
			}
			next--
		}
	}
	return nil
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
