package agentguard

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// SilentTurnRow: c stopped on the hub's own word that its turn had no output (silent_turns.go, #10187): not finished, and
// the owner's to continue, as the apps' Needs-you tray has an interrupted task.
func SilentTurnRow(c proto.Session) bool {
	return c.TurnError != "" && proto.SilentTurnKind(c.TurnErrorKind) && (c.State == proto.StateUnread || c.State == proto.StateIdle)
}

// UpstreamStallRow: c stopped on an exhausted upstream account pool or >= 2 consecutive no-work upstream 5xx turns (#13372):
// surfaced in agents_list while keeping wire State and TurnErrorKind unchanged.
func UpstreamStallRow(c proto.Session) bool {
	return c.TurnError != "" && c.TurnErrorCode == proto.TurnErrorUpstreamUnavailable &&
		(c.State == proto.StateUnread || c.State == proto.StateIdle)
}

// ListState is c's state as agents_list filters and sorts it: a SilentTurnRow or UpstreamStallRow is needs_you, as the
// snapshot groups it (SnapshotGroupOf), never "done, not seen" or hidden under idle.
func ListState(c proto.Session) string {
	if SilentTurnRow(c) || UpstreamStallRow(c) {
		return proto.StateNeedsYou
	}
	if c.State == proto.StateIdle && c.Work != nil && c.Work.Phase == proto.WorkDone &&
		c.CompletedAt != nil && c.SeenAt.Before(*c.CompletedAt) && !c.IsSupervisor() {
		return proto.StateUnread
	}
	return c.State
}

// ListStateLabel is how agents_list names c's state: as the apps' rows do, a SilentTurnRow or UpstreamStallRow as what it is.
func ListStateLabel(c proto.Session) string {
	c.State = c.FoldedState()
	switch {
	case UpstreamStallRow(c):
		return "upstream unavailable"
	case SilentTurnRow(c) && c.TurnErrorKind == proto.TurnErrorStopped:
		return "stopped, not finished"
	case SilentTurnRow(c):
		return "interrupted, not finished"
	case EndedSession(c) && c.State == proto.StateIdle:
		return textfmt.StateNames[proto.StateOffline]
	default:
		return textfmt.StateNames[ListState(c)]
	}
}

// RelayBusy reports whether c is starting, working, or blocked on an interaction and cannot accept a non-follow-up relay now.
func RelayBusy(c proto.Session) bool {
	return c.Starting || TurnActive(c)
}

// SnapshotGroup is how agents_list groups a session for its done and muted views.
type SnapshotGroup string

const (
	SnapshotOutside  SnapshotGroup = ""
	SnapshotNeedsYou SnapshotGroup = "needs_you"
	SnapshotWorking  SnapshotGroup = "working"
	SnapshotAwaiting SnapshotGroup = "awaiting"
	SnapshotWaiting  SnapshotGroup = "waiting"
	SnapshotDone     SnapshotGroup = "done"
	SnapshotUnread   SnapshotGroup = "unread"
)

// SnapshotGroupOf classifies sessions for the agents_list muted view. Time-limited categories use UpdatedAt.
func SnapshotGroupOf(c proto.Session, now time.Time) SnapshotGroup {
	recent := now.Sub(c.UpdatedAt) < 24*time.Hour
	w := c.Work
	switch {
	case c.State == proto.StateNeedsYou, SilentTurnRow(c), UpstreamStallRow(c):
		return SnapshotNeedsYou // a turn with no output or a persistent upstream stall needs visibility (#10187, #13372)
	case c.State == proto.StateWorking:
		return SnapshotWorking
	case c.AwaitsReply && c.State == proto.StateIdle && recent:
		return SnapshotAwaiting // seen, its question unanswered (#5096)
	// A decision with no card up (cards off, muted, "Not now") is not "Needs you": the lists, the badges and the Live
	// Activity go by the state (AGENTS/protocol/agent-states.md), so it stays "Unread" with what it waits for, or is seen.
	case w != nil && w.Phase == proto.WorkBlocked && w.On != proto.WaitUser && c.State != proto.StateUnread && recent:
		return SnapshotWaiting // the hub waits it out (an unread one is left for the user)
	case w != nil && w.Phase == proto.WorkDone && recent:
		return SnapshotDone
	case c.State == proto.StateUnread && recent:
		return SnapshotUnread
	default:
		return SnapshotOutside
	}
}

// UltracodeState preserves unknown separately from a switch explicitly read back as off.
func UltracodeState(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "on"
	}
	return "off"
}
