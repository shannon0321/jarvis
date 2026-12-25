// Package mcpdedupe is the manager's record of the tool calls nodes forward with an attempt id (node mcpledger): a
// call re-asked after its node's host swapped is answered by the run already under way or its result, never run
// again. An attempt the record does not have but its node says was sent before (prior: the manager restarted
// meanwhile) is answered as possibly run, so the model checks its effect instead of the tool running twice.
package mcpdedupe

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// keep is how long a finished call answers a repeat of its attempt; most bounds the record.
var (
	keep = 10 * time.Minute
	most = 4096
)

// Uncertain is the result of a re-asked call the record does not have.
const Uncertain = "The call was sent before Persona's manager restarted, so it may have run; check its effect before retrying."

type entry struct {
	done chan struct{}
	res  proto.ToolResult
	at   time.Time
}

var (
	mu    sync.Mutex
	calls = map[string]*entry{}
)

// Do runs call for machine's attempt once (attempt "": an older node, run as before).
func Do(ctx context.Context, machine, attempt string, prior bool, call func() proto.ToolResult) proto.ToolResult {
	if attempt == "" {
		return call()
	}
	key := machine + "\x00" + attempt
	mu.Lock()
	if e := calls[key]; e != nil {
		mu.Unlock()
		select {
		case <-e.done:
			return e.res
		case <-ctx.Done():
			return proto.ErrorResult(proto.ToolErrorUnavailable, "the call is still running: "+ctx.Err().Error(), 0)
		}
	}
	if prior {
		mu.Unlock()
		return proto.TextResult(Uncertain, true)
	}
	e := &entry{done: make(chan struct{})}
	calls[key] = e
	prune(time.Now())
	mu.Unlock()
	e.res = call()
	mu.Lock()
	e.at = time.Now()
	if ctx.Err() != nil {
		delete(calls, key) // cut off with its node's connection: no answer to keep, a repeat says it may have run
	}
	mu.Unlock()
	close(e.done)
	return e.res
}

// prune drops finished calls past keep, and the oldest finished ones past most (mu held).
func prune(now time.Time) {
	for key, e := range calls {
		if !e.at.IsZero() && now.Sub(e.at) > keep {
			delete(calls, key)
		}
	}
	for len(calls) > most {
		oldest, at := "", now
		for key, e := range calls {
			if !e.at.IsZero() && e.at.Before(at) {
				oldest, at = key, e.at
			}
		}
		if oldest == "" {
			return // every one is running
		}
		delete(calls, oldest)
	}
}
