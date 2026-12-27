package rollover

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SessionTargetFromProto constructs a SessionTarget from a proto.Session row and main compact window.
func SessionTargetFromProto(machine, sessionID string, row proto.Session, mainCompactWindow int) SessionTarget {
	target := SessionTarget{
		Busy:      row.Starting || row.PendingInteractions > 0 || len(row.Queued) > 0 || row.Compaction != nil && row.Compaction.State == proto.CompactionRunning,
		MachineID: machine, SessionID: sessionID, Agent: row.Agent, Launcher: row.Launcher, Model: row.Model, Effort: row.Effort,
		PermissionMode: row.PermissionMode, Status: row.Status, MainCompactWindow: mainCompactWindow,
	}
	target.ContextTokens, target.ContextWindow = harnesspolicy.LegacyContextUsage(row)
	if o := contextpolicy.Native(row); o != nil || contextpolicy.Binding(row) != nil {
		t := contextpolicy.Project(row)
		target.NativeContext = true
		target.NativeIdentity = contextpolicy.Identity(o)
		if t.UsedTokens != nil {
			target.ContextTokens = int(*t.UsedTokens)
		} else if t.CompactBoundary != nil {
			target.ContextTokens = 0
		}
		if t.UsableWindowTokens > 0 {
			target.ContextWindow = int(t.UsableWindowTokens)
			if limit, _ := contextpolicy.ConfirmedLimit(*o); limit > 0 {
				target.ConfirmedLimit = true
				target.ContextWindow = int(limit)
				target.PeakContextTokens = int(o.PeakUsedTokens)
				if t.UsedTokens == nil {
					target.ContextTokens = 0
				}
			}
		}
	}
	return target
}

func crossingUsage(target SessionTarget, observedTurns int) ContextUsage {
	target.ContextTokens = max(target.ContextTokens, target.PeakContextTokens)
	return EstimateUsage(target, observedTurns)
}

// EffectiveContextWindow returns the effective token ceiling for the main conversation.
// When both session window and main compact window are set, the tighter ceiling governs.
func EffectiveContextWindow(sessionWindow, mainCompactWindow int) int {
	switch {
	case sessionWindow > 0 && mainCompactWindow > 0:
		return min(sessionWindow, mainCompactWindow)
	case sessionWindow > 0:
		return sessionWindow
	case mainCompactWindow > 0:
		return mainCompactWindow
	default:
		return fallbackWindow
	}
}

// FullAt is how many tokens of context the conversation takes before it goes on in a fresh segment.
func (t SessionTarget) FullAt() int {
	if t.ConfirmedLimit {
		return harnesspolicy.MainRolloverTokens(t.ContextWindow)
	}
	return harnesspolicy.MainRolloverTokens(EffectiveContextWindow(t.ContextWindow, t.MainCompactWindow))
}

// EstimateUsage measures the main conversation's context from live token telemetry, or from the turns it took when no
// token count is reported.
func EstimateUsage(target SessionTarget, observedTurns int) ContextUsage {
	used, full, unit := target.ContextTokens, target.FullAt(), "tokens"
	if target.ConfirmedLimit && used <= 0 {
		return ContextUsage{}
	}
	if used <= 0 {
		used, full, unit = max(target.TurnCount, observedTurns), fullTurns, "turns"
	}
	if used <= 0 {
		return ContextUsage{}
	}
	return ContextUsage{Percent: min(100, used*100/full), Metric: fmt.Sprintf("%d/%d %s", used, full, unit)}
}
