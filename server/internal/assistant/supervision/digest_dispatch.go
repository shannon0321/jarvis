package supervision

import (
	"context"
	"time"
)

type LeaderTarget struct {
	Machine, Session string
}

type DigestDisposition uint8

const (
	DigestWait DigestDisposition = iota
	DigestRetry
	DigestRetire
	DigestAbsorb
	DigestLeader
	DigestConversation
)

type DigestDispatch struct {
	Signal      Signal
	Disposition DigestDisposition
	Leader      LeaderTarget
	To          string
}

// DigestRoutes resolves task ownership against the currently connected Manager.
// Replacements are persisted before the dispatcher continues to the next route.
type DigestRoutes interface {
	Refresh(Signal) Signal
	DeferHealthyCheck(context.Context, Signal, time.Time) bool
	SupervisorLaunching(context.Context, Signal) bool
	AttachedLeader(Signal) (target LeaderTarget, handled, absorbed bool)
	BoundLeader(Signal) (target LeaderTarget, handled, reachable bool)
	Escalate(context.Context, Signal) (next Signal, wait bool)
	StartSupervisor(context.Context, Signal) bool
	Settled(Signal) bool // nobody needs to be told of it any more
	Conversation(context.Context, Signal) string
}

// DispatchDigestSignal routes one admitted signal. Admission retains its sent
// marker until delivery, absorption, or an explicit return to pending.
func DispatchDigestSignal(ctx context.Context, g Signal, now time.Time, routes DigestRoutes) DigestDispatch {
	g = routes.Refresh(g)
	result := DigestDispatch{Signal: g}
	if g.Kind == "check_due" && routes.DeferHealthyCheck(ctx, g, now) {
		result.Disposition = DigestRetire
		return result
	}
	if routes.SupervisorLaunching(ctx, g) {
		return result
	}
	if lead, handled, absorbed := routes.AttachedLeader(g); handled {
		result.Leader, result.Disposition = lead, DigestLeader
		if absorbed {
			result.Disposition = DigestAbsorb
		}
		return result
	}
	if lead, handled, reachable := routes.BoundLeader(g); handled {
		if reachable {
			result.Leader, result.Disposition = lead, DigestLeader
			return result
		}
		next, wait := routes.Escalate(ctx, g)
		if next.Todo == "" {
			if !wait {
				result.Disposition = DigestRetry
			}
			return result
		}
		g, result.Signal = next, next
	}
	if routes.StartSupervisor(ctx, g) {
		return result
	}
	if routes.Settled(g) {
		result.Disposition = DigestAbsorb
		return result
	}
	if to := routes.Conversation(ctx, g); to != "" {
		result.To, result.Disposition = to, DigestConversation
	}
	return result
}
