package assistant

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// taskState follows docs/assistant/todos.md "State calculation rules"(clients compute the same). One more for the
// assistant: an agent a usage limit stopped until its reset (usage_limit.go) is not interrupted for the user to
// continue. It waits for the reset (its CLI or the manager goes on then), and a "Continue" before it is refused at once.
func taskState(t Todo, agents []proto.Session) string {
	if t.FailedStart() {
		return "failed"
	}
	// A cancelled task is closed but did not finish: it reads as "cancelled", never "done", however its agents settle.
	// Cancelled() is the single source of truth the receipt and auto-completion paths already use (#2272). Reopen
	// rebuilds the todo row without DoneAt/DoneBy, and Supervision.state masks a stale cancel verdict while the task
	// is open; re-finished work closes with a non-cancel marker, so Cancelled() is false then and it falls through to
	// "done" without a separate reopen guard here.
	if t.DoneAt != nil && t.Cancelled() {
		return "cancelled"
	}
	if t.DoneAt != nil {
		return "done"
	}
	has := map[string]bool{}
	interrupted, limited, working, waiting := false, false, false, false
	now := time.Now()
	for _, c := range agents {
		has[c.State] = true
		if agentWaits(c) {
			waiting = true
		} else if c.State == proto.StateWorking {
			working = true
		}
		if usagelimit.Waiting(c, now) {
			limited = true
		} else {
			interrupted = interrupted || c.TurnError != ""
		}
	}
	switch {
	case has[proto.StateNeedsYou]:
		return "needs_you"
	case interrupted: // stopped on a model API error: not done, waiting for "Continue" (#1516)
		return "interrupted"
	case limited:
		return "usage_limit"
	case has[proto.StateUnread]:
		return "unread"
	case working:
		return "working"
	case waiting:
		return "waiting"
	case len(agents) > 0:
		return "followup"
	}
	return "not_started"
}

func taskStateLabel(st string) string {
	return map[string]string{"done": "done", "auto_done": "done (the hub judged it finished and closed it automatically)", "failed": "did not start", "needs_you": "waiting for the user",
		"owner_wait": "waiting for you to handle it", "awaiting_review": "delivered; awaiting a look",
		"interrupted": "interrupted by a model service error (not finished; waiting for the user to let it continue)", "unread": "delivered; awaiting a look", "working": "working",
		"followup": "idle", "not_started": "not started yet", "timed_out": "Timed out; Continue resumes the retained session",
		"stopped":   "stopped along with its conversation (not finished: the user stopped the conversation that handed it out, and it has no output yet; waiting for the user to let it continue)",
		"cancelled": "cancelled", "waiting": "waiting (on a background command, a sub-Agent or an external condition; the hub will wake it, no action needed)", "usage_limit": "the subscription's usage quota ran out; waiting for the quota to reset (not finished; a “Continue” sent before the reset is also refused)"}[st]
}
