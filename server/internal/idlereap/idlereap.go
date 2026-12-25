// Package idlereap decides when the resident child process a runtime keeps for one conversation (an Antigravity ACP
// server, for one) has sat idle long enough to be stopped, and stops a batch of them. The conversation itself stays:
// only its process goes, and the runtime starts a new one that resumes it when the conversation is used next.
//
// A runtime stamps each process when it is used (Stamp.Touch) and, on its own timer, asks which ones are past the TTL
// (Stamp.Idle) and also not busy by its own reckoning (a turn running, a request in flight, background work, an open
// question): only the runtime knows the latter.
//
// The manager applies the same rule to the Agents of closed to-dos (closed.go): the owner's policy for that pass and
// what the pass remembers of each Agent between its runs.
package idlereap

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EnvTTL names the environment variable that overrides DefaultTTL for the node: a Go duration ("30m"), or "0" / "off"
// to keep idle processes for as long as their runtime runs.
const EnvTTL = "PERSONA_NODE_ACP_IDLE_TTL"

// DefaultTTL is how long a conversation's process may sit idle before it is stopped. A conversation picked up again
// after that pays one process start and a resume.
const DefaultTTL = 20 * time.Minute

// MinTTL is the shortest TTL an override may set: a shorter one would restart a conversation's process between two
// messages of one exchange.
const MinTTL = time.Minute

// TTL is the idle TTL value asks for (EnvTTL): DefaultTTL when it is empty or not a duration, 0 (never stop) for "0"
// or "off", at least MinTTL otherwise.
func TTL(value string) time.Duration {
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "":
		return DefaultTTL
	case "0", "off":
		return 0
	}
	ttl, err := time.ParseDuration(value)
	switch {
	case err != nil:
		return DefaultTTL
	case ttl <= 0:
		return 0
	}
	return max(ttl, MinTTL)
}

// Stamp is the last time a process was used. The zero Stamp was never used: it is idle from the start.
type Stamp struct{ at atomic.Int64 }

// Touch records a use at now. A use never moves the stamp back.
func (s *Stamp) Touch(now time.Time) {
	at := now.UnixNano()
	for {
		last := s.at.Load()
		if last >= at || s.at.CompareAndSwap(last, at) {
			return
		}
	}
}

// Idle reports whether the process has gone unused for at least ttl at now. A ttl of 0 or less is never reached.
func (s *Stamp) Idle(now time.Time, ttl time.Duration) bool {
	return ttl > 0 && now.UnixNano()-s.at.Load() >= int64(ttl)
}

// Since is the time of the last use; the zero time when there was none.
func (s *Stamp) Since() time.Time {
	if at := s.at.Load(); at != 0 {
		return time.Unix(0, at)
	}
	return time.Time{}
}

// StopAll stops every process at once and returns when each stop has returned: a stop that waits for its process to
// exit leaves no zombie behind, and one slow process does not hold up the others.
func StopAll[P any](procs []P, stop func(P)) {
	var wg sync.WaitGroup
	for _, p := range procs {
		wg.Go(func() { stop(p) })
	}
	wg.Wait()
}
