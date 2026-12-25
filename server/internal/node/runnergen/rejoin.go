package runnergen

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
)

// RejoinWait bounds Rejoin. A runner dials the next host within two seconds of its socket's return and lists its
// sessions at once. Whoever waits for that host waits longer: a tool call 15 s for a node to take it (mcpserver
// callRedialFor), the manager's calls 20 s, and it shows the computer as it was for 30 s (devices/reload.go).
const RejoinWait = 10 * time.Second

const rejoinEvery = 100 * time.Millisecond

// Rejoin returns once every runner alive in dir has told the host that starts which sessions it has (heard, by its
// instance), or after RejoinWait. A host that serves before that takes the sessions its runners went on with for
// stopped ones: it lists them so to the manager and refuses their tool calls.
func Rejoin(ctx context.Context, dir string, heard func(instance string) bool, logf func(string, ...any)) {
	missing := unheard(dir, heard)
	if len(missing) == 0 {
		return
	}
	logf("waiting for what these runners run: %s", strings.Join(missing, ", "))
	bound := time.NewTimer(RejoinWait)
	defer bound.Stop()
	tick := time.NewTicker(rejoinEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-bound.C:
			logf("serving without these runners, not heard within %s: %s", RejoinWait, strings.Join(missing, ", "))
			return
		case <-tick.C:
		}
		if missing = unheard(dir, heard); len(missing) == 0 {
			return
		}
	}
}

// unheard names the runners alive in dir that have not listed their sessions. One that ends is waited for no more.
func unheard(dir string, heard func(instance string) bool) (names []string) {
	entries, _ := noderunner.List(dir)
	for _, e := range entries {
		if e.Alive && noderunner.Rejoins(e.Kind) && !heard(e.Instance) {
			names = append(names, e.Kind+" "+e.Gen)
		}
	}
	return names
}
