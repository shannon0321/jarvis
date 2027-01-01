// Package mcpledger keeps a resident node's tool calls by their attempt id (nodeclient.Request.Attempt), so a call
// that `personad mcp` asks again after its connection broke is answered once: a host swap (a reload, a crash and the
// supervisor's restart) never runs it twice, and never returns an error for a call that ran.
//
// Each call sent to the manager leaves a journal file named by its attempt: empty while the call is out, its result
// once it has one. A repeat while the call runs joins it; a repeat after it, on this host or the next, is answered
// from its result; a repeat of an attempt whose journal is empty (the host ended with the call out) is sent on marked
// prior, so the manager answers it from its own record or says it may have run (assistant/mcpdedupe). A call whose
// answer was lost on the way (the manager's connection went away) keeps no result: it is asked again.
package mcpledger

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// keepDone is how long a finished call answers a repeat from memory; keepJournal how long its journal does (it covers
// nodeclient.ResumeWait, the longest a client asks again); maxResult the largest result the journal keeps.
var (
	keepDone    = 2 * time.Minute
	keepJournal = 10 * time.Minute
	maxResult   = 1 << 20
)

// sweepEvery: how often a call clears the journal of calls past keepJournal.
const sweepEvery = time.Minute

// Ledger is one process's tool calls by attempt, with their journal in the directory dir names.
type Ledger struct {
	dir     func() string
	mu      sync.Mutex
	flights map[string]*flight
	swept   time.Time
}

type flight struct {
	done chan struct{}
	res  proto.ToolResult
	err  error
}

// New is a ledger whose journal is in the directory dir names when a call comes (made on first use): the data
// directory is read then, not when the process starts.
func New(dir func() string) *Ledger { return &Ledger{dir: dir, flights: map[string]*flight{}} }

// Valid reports whether attempt can name a call: what nodeclient.NewAttempt makes, a short token of letters, digits
// and hyphens (it is a file name in the journal).
func Valid(attempt string) bool {
	if len(attempt) < 8 || len(attempt) > 64 {
		return false
	}
	for _, r := range attempt {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// Lost reports whether err says a call's answer was lost on the way (the connection to the manager went away, or the
// call was cut off) rather than being the manager's answer: such a call is asked again, never answered with err.
func Lost(err error) bool {
	var coded *rpc.Error
	return err != nil && (!errors.As(err, &coded) || coded.Code == "node_gone" || errors.Is(err, rpc.ErrClosed))
}

// Do runs call for attempt once. resume says the client asks again; call is told (prior) whether a host before this one
// sent the attempt on already, and returns the manager's answer or the error that lost it (Lost). A repeat while it
// runs, or after it, gets its answer; a lost one is asked again by the client (Do returns its error). An empty or
// invalid attempt (an older `personad mcp`) runs call as before.
func (l *Ledger) Do(ctx context.Context, attempt string, resume bool, call func(prior bool) (proto.ToolResult, error)) (proto.ToolResult, error) {
	if l == nil || !Valid(attempt) {
		return call(false)
	}
	l.mu.Lock()
	if f := l.flights[attempt]; f != nil {
		l.mu.Unlock()
		select {
		case <-f.done:
			return f.res, f.err
		case <-ctx.Done():
			return proto.ToolResult{}, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	l.flights[attempt] = f
	sweep := time.Since(l.swept) > sweepEvery
	if sweep {
		l.swept = time.Now()
	}
	l.mu.Unlock()
	dir := l.dir()
	if sweep {
		Sweep(dir, keepJournal)
	}
	path := filepath.Join(dir, attempt)
	kept, err := os.ReadFile(path)
	var stored proto.ToolResult
	switch {
	case err == nil && len(kept) > 0 && json.Unmarshal(kept, &stored) == nil:
		f.res = stored // a host before this one had the answer: never asked again
	default:
		prior := resume && err == nil // its journal says it was sent on, its answer not back
		if err := os.MkdirAll(dir, 0o700); err == nil && !prior {
			_ = os.WriteFile(path, nil, 0o600)
		}
		f.res, f.err = call(prior)
		if !prior && errors.Is(f.err, rpc.ErrNotSent) {
			// Only this dispatch was refused. An earlier, unacknowledged
			// dispatch must still be marked prior on the next connection.
			_ = os.Remove(path)
		} else if f.err == nil {
			if raw, err := json.Marshal(f.res); err == nil && len(raw) <= maxResult {
				_ = writeAtomic(path, raw)
			}
		}
	}
	close(f.done)
	l.mu.Lock()
	if f.err != nil {
		delete(l.flights, attempt) // a lost answer is no answer: the next try asks again
	}
	l.mu.Unlock()
	if f.err == nil {
		time.AfterFunc(keepDone, func() {
			l.mu.Lock()
			if l.flights[attempt] == f {
				delete(l.flights, attempt)
			}
			l.mu.Unlock()
		})
	}
	return f.res, f.err
}

// Sweep removes journal files in dir older than age: calls whose client has stopped asking.
func Sweep(dir string, age time.Duration) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > age && Valid(e.Name()) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
