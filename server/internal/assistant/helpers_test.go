package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// Shortcuts the tests use into the assistant's own code paths, with the defaults a test wants. Production calls the
// functions underneath (triage, replyInboxFrom, acceptTry) with its own arguments.

// len is how many cards have a lock kept.
func (c *cardLocks) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// waiting is how many hold or wait on card id's lock.
func (c *cardLocks) waiting(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l := c.m[id]; l != nil {
		return l.n
	}
	return 0
}

// jsonText marshals v to a compact JSON string for test fixtures.
func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// accepted is acceptTry without the error.
func (s *Service) accepted(ctx context.Context, id, card string) bool {
	ok, _ := s.acceptTry(ctx, id, card)
	return ok.taken
}

// waitWorkEvents returns once the events recorded so far are in the store (or failed): what reads the stats right
// after acting sees them. The caller must know nothing else is recording events meanwhile (no Run,
// no triage goroutine from workTick), as a WaitGroup's Add from zero must not race its Wait.
func (s *Service) waitWorkEvents() { s.work.eventWrites.Wait() }

// logBuffer keeps what the inbox logged.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, format+"\n", args...)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
