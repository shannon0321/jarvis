package supervision

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// PredecessorsClosed reports whether every predecessor of a future check has closed.
func PredecessorsClosed(r *TaskReview, closed func(string) bool, now time.Time) bool {
	return r != nil && len(r.After) > 0 && r.Until.After(now) && !slices.ContainsFunc(r.After, func(id string) bool { return !closed(id) })
}

// WakePark advances both deadlines once, only for the review whose condition was observed.
func WakePark(r *TaskReview, next **time.Time, parkedAt, now time.Time) bool {
	if r == nil || !r.At.Equal(parkedAt) || !r.Until.After(now) {
		return false
	}
	r.Until, *next = now, &now
	return true
}

// CheckPredecessors refuses a wait of task id on predecessors (after) that do not exist (known) or include itself.
func CheckPredecessors(id string, after []string, known func(string) bool) error {
	for _, p := range after {
		if p == id || !known(p) {
			return fmt.Errorf("wait.after names %q, which is not another task: give the todo_id of each predecessor it waits for", p)
		}
	}
	return nil
}

// PredecessorCheck completes task_review's reply to a wait on predecessor to-dos: what brings the check forward,
// and that an open question of the task's supervisor Agent rests until then.
func PredecessorCheck(after []string) string {
	if len(after) == 0 {
		return ""
	}
	return ", or as soon as " + strings.Join(after, ", ") + " closed; an open question of its supervisor Agent rests until then"
}
