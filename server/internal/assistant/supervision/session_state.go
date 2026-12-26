package supervision

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The readings of one Agent session the supervision watch and the fleet share: whether it still runs, waits on
// something that brings it back, or is closed for good.

// SessionClosed: c's tab is gone: it runs in no host (no pane, no engine host), is not working or starting, and only
// its transcript is listed.
//
// The status does not say so. A closed session often reads `interrupted`, not `offline`: when a node restarts, it
// marks the offline rows Persona had started in a pane before that boot as interrupted, so the apps offer "Continue"
// (node interrupted.go), and the mark stays until a message resumes the session; their state is `offline` (agentState,
// fleet.go). A row can also keep the `idle` or `unknown` its host last said after the pane went. So `unknown` means
// "the host cannot tell" only while there is a host or a pane.
//
// A session another tool lists (SourceKind) never has a pane of ours: it is closed only when that tool says offline.
func SessionClosed(c proto.Session) bool {
	if c.PaneID != "" || c.Host != "" || c.Starting {
		return false
	}
	if c.Status == proto.StatusWorking || c.Status == proto.StatusBlocked || c.State == proto.StateWorking {
		return false
	}
	return c.SourceKind == "" || c.Status == proto.StatusOffline
}

// WakePending: the manager is to act on c by itself (a wake to check, a "Continue"), or c waits on something the
// manager follows for it (the user's answer, another agent, CI, a moment's model failure).
func WakePending(c proto.Session) bool {
	return c.Work != nil && (c.Work.Phase == proto.WorkBlocked || c.Work.WakeAt != nil)
}

// AgentWaits: c's turn ended and the hub or its own background work brings it back, so its task waits rather than
// stopped (#3274): only background commands, subagents, Monitors or workflows still run and will report back
// (BackgroundWorking), or the hub waits out another agent, a deploy / CI / a time, or a moment's model failure for it
// and wakes it (Work blocked on anything but the user).
func AgentWaits(c proto.Session) bool {
	if c.State == proto.StateWorking {
		return c.BackgroundWorking
	}
	w := c.Work
	return c.State != proto.StateNeedsYou && c.State != proto.StateUnread && w != nil && w.Phase == proto.WorkBlocked &&
		(w.On == proto.WaitAgent || w.On == proto.WaitExternal || w.On == proto.WaitTransient)
}

// BackgroundRunning: sess runs background commands, subagents or workflows that will report back.
func BackgroundRunning(sess proto.Session) bool {
	if len(sess.Background) > 0 {
		return true
	}
	for _, a := range sess.Subagents {
		if a.Running {
			return true
		}
	}
	for _, w := range sess.Workflows { // a running one is in Background too; not from every source
		if w.Running {
			return true
		}
	}
	return false
}

// Active children still own work. A stopped read-only terminal can retain its host name.
func OrphanSessionClosed(c proto.Session) bool {
	children := c.Children()
	return children.Working == 0 && children.NeedsYou == 0 && (SessionClosed(c) || c.PaneID == "" && !c.Starting &&
		(c.Status == proto.StatusInterrupted || c.Status == proto.StatusOffline) &&
		c.Capabilities != nil && c.Capabilities.Read && c.Capabilities.Terminal && !c.Capabilities.Send)
}

// Retirable is retirable with the time the agent must have been still.
func Retirable(s proto.Session, doneAt, now time.Time, idle time.Duration) bool {
	switch {
	case s.Assistant, s.IsSubagent, s.SourceKind != "" && !idlereap.ManagedNative(s), s.Starting, !s.StartedByPersona:
		return false
	case !idlereap.Running(s) || s.BackgroundWorking || s.PaneID == "" && (s.Status != proto.StatusIdle || idlereap.SessionRecovering(s) || WakePending(s)):
		return false // not running: nothing to close
	case s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked || s.Status == proto.StatusUnknown:
		return false // working, waiting, or the engine cannot tell
	case s.State == proto.StateWorking || s.State == proto.StateNeedsYou || s.PendingInteractions > 0:
		return false
	case len(s.Queued) > 0 || len(s.Background) > 0 || s.Loop != nil || len(s.Ports) > 0:
		return false // more to come, or something it runs that the user may be using
	}
	for _, sa := range s.Subagents {
		if sa.Running {
			return false
		}
	}
	for _, w := range s.Workflows { // closing it would kill the run (#2935)
		if w.Running {
			return false
		}
	}
	// Only the engines Persona ships a driver for, which the node knows how to retire.
	if _, shipped := harnesspolicy.EngineOf(s.Agent); s.Agent != "" && !shipped {
		return false
	}
	last := doneAt
	if s.UpdatedAt.After(last) {
		last = s.UpdatedAt
	}
	return now.Sub(last) >= idle
}

// AgentState maps a host status plus Persona's own knowledge onto the unified states:
//
//	herdr blocked, or a pending question / plan / permission  → needs_you (red)
//	herdr working                                              → working
//	herdr done (finished, unseen in herdr) and not seen in the app since it finished → unread (green)
//	herdr idle (seen in herdr), or done but seen in the app    → idle (gray)
//	offline or interrupted                                     → offline
//	offline after an idle stop                                 → unread or idle, using the same seen check
func AgentState(sess proto.Session, seenAt time.Time) string {
	if sess.PendingInteractions > 0 || sess.Status == proto.StatusBlocked {
		return proto.StateNeedsYou
	}
	status := sess.Status
	if status == proto.StatusOffline && sess.Capabilities != nil && sess.Capabilities.StopCause == proto.StopIdle {
		status = proto.StatusIdle
	}
	if (status == proto.StatusDone || status == proto.StatusIdle) && sess.CompletedAt != nil {
		if seenAt.Before(*sess.CompletedAt) {
			return proto.StateUnread
		}
		return proto.StateIdle
	}
	switch status {
	case proto.StatusWorking:
		return proto.StateWorking
	case proto.StatusDone:
		// The transcript stops changing when the turn ends, so updated_at is when it finished.
		if !seenAt.IsZero() && !seenAt.Before(sess.UpdatedAt.Add(-2*time.Second)) {
			return proto.StateIdle
		}
		return proto.StateUnread
	case proto.StatusIdle:
		return proto.StateIdle
	case proto.StatusOffline, proto.StatusInterrupted:
		return proto.StateOffline
	}
	return proto.StateUnknown
}
