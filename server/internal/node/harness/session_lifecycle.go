package harness

import (
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// IsFinishSignal reports whether the engine recognizes the native success token.
func (b Bridge) IsFinishSignal(signal string) bool {
	return signal != "" && signal == b.hooks.Lifecycle.FinishSignal
}

// FinishedTurn distinguishes a verified native completion from an idle session.
func (b Bridge) FinishedTurn(signal string, clean bool) string {
	if clean && b.IsFinishSignal(signal) {
		return proto.StatusDone
	}
	return proto.StatusIdle
}

// PublishStatus exposes the completed turn as canonical idle.
func PublishStatus(status string) string {
	if status == proto.StatusDone {
		return proto.StatusIdle
	}
	return status
}

type ProcessEnd uint8

const (
	ProcessLost ProcessEnd = iota
	ProcessExitedQuietly
	ProcessReaped
)

// ProcessEnded projects a process-bound session offline once its driver has
// retired the process. Policy controls whether the turn's completion carries over.
func (b Bridge) ProcessEnded(s *proto.Session, active bool, end ProcessEnd) {
	policy := b.hooks.Lifecycle
	preserve := end == ProcessExitedQuietly && policy.PreserveOnQuietExit || end == ProcessReaped && policy.PreserveOnIdleReap
	endProcess(s, LastForegroundStatus(s, active), preserve)
}

// LastForegroundStatus is the observation kept in the existing last_status
// record. An idle session without a completion has no turn outcome to store.
func LastForegroundStatus(s *proto.Session, active bool) string {
	switch {
	case s.Status == proto.StatusOffline:
		if s.Capabilities != nil && s.Capabilities.StopCause == proto.StopIdle {
			return proto.StatusDone
		}
		return ""
	case active || s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked || turnOpen(s):
		return proto.StatusWorking
	case s.Status == proto.StatusIdle || s.Status == proto.StatusDone && !cleanResult(s):
		return ""
	default:
		return s.Status
	}
}

// ReopenedStatus preserves a verified result through a resume or model change.
// Only a new input starts another turn.
func ReopenedStatus(s *proto.Session) string {
	if LastForegroundStatus(s, false) == proto.StatusDone {
		return proto.StatusDone
	}
	return proto.StatusIdle
}

// ClearIdleStop withdraws a driver's idle stop on reopen or explicit close.
// The Node owns the cause of an explicit stop.
func ClearIdleStop(s *proto.Session) bool {
	if s.Capabilities == nil || s.Capabilities.StopCause != proto.StopIdle {
		return false
	}
	caps := *s.Capabilities
	caps.StopCause = proto.StopUnknown
	s.Capabilities = &caps
	return true
}

// RestoreOffline reads the last foreground observation. Older drivers stored
// idle for a clean stop instead of the completion receipt.
func RestoreOffline(s *proto.Session, last string) {
	if last == proto.StatusIdle {
		last = proto.StatusDone
	}
	endProcess(s, last, true)
}

func endProcess(s *proto.Session, last string, quiet bool) {
	if last == proto.StatusWorking && s.TurnError == "" {
		s.TurnError = i18n.T(i18n.Default, "rpc-errors.companion_turn_lost")
	}
	markOffline(s, quiet && last == proto.StatusDone)
}

func turnOpen(s *proto.Session) bool {
	return s.Facets != nil && s.Facets.Turn != nil && s.Facets.Turn.Open
}

func cleanResult(s *proto.Session) bool {
	return !s.AwaitingFirstMessage && s.TurnError == "" && s.TurnErrorCode == ""
}

func markOffline(s *proto.Session, clean bool) {
	if clean && cleanResult(s) && !turnOpen(s) &&
		s.Capabilities != nil && s.Capabilities.StopCause == proto.StopUnknown {
		caps := *s.Capabilities
		caps.StopCause = proto.StopIdle
		s.Capabilities = &caps
	}
	s.Status = proto.StatusOffline
}
