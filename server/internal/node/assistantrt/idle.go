package assistantrt

import (
	"context"
	"time"
)

// CanReap protects a busy conversation or its background tasks. A forgotten task or compaction
// eventually stops keeping the process alive.
func CanReap(idle time.Duration, compacting, busy, tasks bool) bool {
	switch {
	case compacting:
		return idle > 10*time.Minute
	case busy:
		return false
	case tasks:
		return idle > 12*time.Hour
	default:
		return idle > 20*time.Minute
	}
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
