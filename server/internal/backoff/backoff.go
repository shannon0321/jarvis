// Package backoff paces the restarts of something that keeps ending: a program, a connection, a stream.
package backoff

import (
	"context"
	"math/rand/v2"
	"time"
)

// Backoff waits First after a run that ended early, twice as long after each further one up to Max, and First again
// after a run that held for Steady. With Spread each wait is randomized down to its half, so that what broke together
// does not come back together. One goroutine uses it.
type Backoff struct {
	First, Max, Steady time.Duration
	Spread             bool
	next               time.Duration
}

// After is how long to wait after a run that lasted ran (0: it never came up, or its length says nothing).
func (b *Backoff) After(ran time.Duration) time.Duration {
	if b.next == 0 || b.Steady > 0 && ran >= b.Steady {
		b.next = b.First
	}
	wait := b.next
	b.next = min(wait*2, b.Max)
	if b.Spread {
		return wait/2 + rand.N(wait/2+1)
	}
	return wait
}

// Reset makes the next wait the First.
func (b *Backoff) Reset() { b.next = 0 }

// Sleep waits d; false when ctx ended first.
func Sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
