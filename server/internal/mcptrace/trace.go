// Package mcptrace records timing across the authenticated MCP call path.
package mcptrace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

var generation = proto.SendTraceID(rand.Text())

type call struct {
	parent     *call
	id         string
	mu         sync.Mutex
	locks      bool // whether lock timings were reported here
	wait, hold time.Duration
}

type callKey struct{}

// Start records only the opaque call ID, the tool's name, durations and the outcome. The returned
// context collects the lock timings reported under it, for this call and the ones around it; the
// returned func records the call's end. Without an ID of its own or from ctx nothing is recorded.
func Start(ctx context.Context, logf func(string, ...any), component, tool, id string) (context.Context, func(outcome string)) {
	parent, _ := ctx.Value(callKey{}).(*call)
	if id == "" && parent != nil {
		id = parent.id
	}
	if id == "" {
		return ctx, func(string) {}
	}
	c := &call{parent: parent, id: id}
	trace, name, start := proto.SendTraceID(id), label(tool), time.Now()
	logf("mcp_timing trace=%s generation=%s component=%s tool=%s phase=admitted attempt=1 elapsed_ms=0", trace, generation, component, name)
	return context.WithValue(ctx, callKey{}, c), func(outcome string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A proxy takes no lock: it says nothing rather than zero.
		locks := ""
		if c.locks {
			locks = fmt.Sprintf(" lock_wait_ms=%d lock_hold_ms=%d", c.wait.Milliseconds(), c.hold.Milliseconds())
		}
		logf("mcp_timing trace=%s generation=%s component=%s tool=%s phase=completed attempt=1 elapsed_ms=%d%s outcome=%s",
			trace, generation, component, name, time.Since(start).Milliseconds(), locks, outcome)
	}
}

// Traced says whether ctx already belongs to a recorded call.
func Traced(ctx context.Context) bool {
	_, ok := ctx.Value(callKey{}).(*call)
	return ok
}

// LockWait reports time the calls on ctx spent waiting for a lock.
func LockWait(ctx context.Context, d time.Duration) { add(ctx, d, 0) }

// LockHold reports time the calls on ctx held a lock others notice.
func LockHold(ctx context.Context, d time.Duration) { add(ctx, 0, d) }

func add(ctx context.Context, wait, hold time.Duration) {
	c, _ := ctx.Value(callKey{}).(*call)
	for ; c != nil; c = c.parent {
		c.mu.Lock()
		c.locks = true
		c.wait += wait
		c.hold += hold
		c.mu.Unlock()
	}
}

// Outcome names how a call ended. A call its caller gave up on is told apart from one that failed.
func Outcome(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timeout"
	case err != nil:
		return "error"
	}
	return "ok"
}

// ErrFailed marks a call that answered with an error result rather than returning one.
var ErrFailed = errors.New("tool call failed")

// Result is ErrFailed for a failed result, else nil.
func Result(failed bool) error {
	if failed {
		return ErrFailed
	}
	return nil
}

// label keeps a caller's tool name from forging log fields.
func label(tool string) string {
	if tool == "" || len(tool) > 64 || strings.ContainsFunc(tool, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == ':')
	}) {
		return "other"
	}
	return tool
}
