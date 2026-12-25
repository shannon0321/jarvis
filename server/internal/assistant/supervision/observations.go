package supervision

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type TaskProgress = todorecord.TaskProgress

// PendingSince is a ledger's PendingSince after a write at now that took its stored state from before to after, given
// the one it held (since): now on the way into pending_review, unchanged while the review waits (whatever else the write
// changed: a criterion's report, a new supervisor), nil in every other state. A review that already waited with no
// time recorded gets none: the apps then keep it under Needs you, where it was.
func PendingSince(before, after string, since *time.Time, now time.Time) *time.Time {
	switch {
	case after != "pending_review":
		return nil
	case before != "pending_review":
		return &now
	}
	return since
}
