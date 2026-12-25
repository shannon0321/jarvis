package hubedge

import (
	"context"
	"time"
)

// AwaitForeground leaves the control plane reachable while a newly activated
// transport waits for the Manager attached to that transport.
func AwaitForeground(ctx context.Context, ready func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
	return true
}
