package supervision

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// PredecessorsClosed reports whether park r waits on predecessor to-dos (task_review wait.after) that closed reports
// all closed while its time is still ahead: WakeAfterPredecessors may bring it due.
func PredecessorsClosed(r *TaskReview, closed func(string) bool, now time.Time) bool {
	return r != nil && len(r.After) > 0 && r.Until.After(now) && !slices.ContainsFunc(r.After, func(id string) bool { return !closed(id) })
}

// WakeAfterPredecessors brings park r due at now together with the task's next check (next), so the supervision
// watch wakes its supervisor on this look, when r still waits on exactly the predecessors found closed (after); a
// park replaced meanwhile is left alone. It reports whether it moved anything, so the caller writes the ledger.
func WakeAfterPredecessors(r *TaskReview, next **time.Time, after []string, now time.Time) bool {
	if r == nil || len(after) == 0 || !slices.Equal(r.After, after) || !r.Until.After(now) {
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
