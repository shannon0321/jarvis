package assistantrt

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// ReleaseDue checks the quiet interval before the process owner verifies background work.
func ReleaseDue(idle time.Duration, minutes int) bool {
	policy := assistantwire.IdleCompaction{ReleaseMinutes: minutes}
	return idle >= time.Duration(policy.EffectiveReleaseMinutes())*time.Minute
}

// ReapWhileConnected schedules routine sweeps until the process owner must hand over or shut down.
func ReapWhileConnected(ctx context.Context, sweep func()) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sweep()
		}
	}
}
