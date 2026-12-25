// Package autosupervise is the bookkeeping of the supervisor Agent the hub attaches to a dispatched request by itself
// when its task asked for one (supervisor: true): which starts are on their way, which roots just failed to get one and wait
// out their cooldown, which conversation is above a supervisor, and how many of a root's pieces a supervisor can
// take. It is pure apart from the Gate's own memory and a clock the caller injects: starting the Agent, linking it and
// moving the ledgers are the assistant root's.
package autosupervise

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Where a ledger's supervisor came from (supervisor_source): Auto for a supervisor Agent the hub attached to a task that
// asked for one, Explicit once the owner moved or removed it, after which the hub attaches no other by itself.
const (
	Auto     = "auto"
	Explicit = "explicit"
)

// Ask records whether a task that starts asks for a supervisor Agent. Asking again clears an earlier Explicit source on a
// conversation-supervised to-do, so the new round may attach one.
func Ask(dst *bool, source *string, wanted, agentSupervised bool) {
	*dst = wanted
	if wanted && *source == Explicit && !agentSupervised {
		*source = ""
	}
}

// Cooldown is how long a root whose supervisor could not be started (or reached) goes without a new try: its signals
// go to the main conversation meanwhile. RetryAfter is the short wait when only another start of the root was in the way.
const (
	Cooldown   = 30 * time.Minute
	RetryAfter = time.Minute
)

// UnlistedMost is how many digests may find a supervisor Agent's session not listed before the to-dos it supervises go
// back to the conversation above.
const UnlistedMost = 5

// Why an attach took nothing, with no start failure: nothing of the root can be adopted now, or the supervisor's bound of
// workers is reached (only what does not fit stays with the main conversation).
var (
	ErrNothing = errors.New("nothing to adopt now")
	ErrBound   = errors.New("its supervisor Agent has room for no more workers")
)

// Cooling says how long a root waits for a new try after an attach ended in err (nil: no wait), and what the log says
// of it. again: err is another start of the root in the way.
func Cooling(err error, again bool) (time.Duration, string) {
	switch {
	case err == nil, errors.Is(err, ErrNothing):
		return 0, "nothing to adopt now"
	case errors.Is(err, ErrBound):
		return 0, "the supervisor's bound of workers is reached"
	case again:
		return RetryAfter, "a start of the request is on its way or retrying"
	}
	return Cooldown, "the start failed"
}

// Back is the ledger of a to-do that returns from its supervisor Agent to the conversation above it: that conversation,
// and the source ("" when only the start failed; Explicit when the owner removed the Agent: the hub starts no new one by
// itself).
func Back(above string, removed bool) (supervisor, source string) {
	if removed {
		return above, Explicit
	}
	return above, ""
}

// Clock is the time the Gate counts the cooldown by.
type Clock interface{ Now() time.Time }

// Step is what a caller does with a signal that needs a supervisor for a root.
type Step int

const (
	// Start: no start is on its way and none failed lately: this caller starts the supervisor (and calls End).
	Start Step = iota
	// Wait: a start for this root is on its way: the signal stays pending and goes to the supervisor once it exists.
	Wait
	// Fallback: the last start failed less than Cooldown ago: the signal goes to the main conversation as before.
	Fallback
)

// ClockFunc is a Clock that is a function.
type ClockFunc func() time.Time

// Now is f().
func (f ClockFunc) Now() time.Time { return f() }

// Gate keeps one start per root. It has no package state; its tests drive a fake clock.
type Gate struct {
	clock  Clock
	mu     sync.Mutex
	flying map[string]bool
	until  map[string]time.Time // a root's next try, by the time its wait ends
	missed map[string]int       // supervisor Agents by reference: digests that found the session not listed
	gone   map[string]bool      // supervisor Agents by reference whose to-dos went back to the conversation above
}

// New is a Gate counting time by clock.
func New(clock Clock) *Gate {
	return &Gate{clock: clock, flying: map[string]bool{}, until: map[string]time.Time{}, missed: map[string]int{}, gone: map[string]bool{}}
}

// Begin says what to do about root and, for Start, records that a start is on its way: two callers asking for the same
// root get one Start.
func (g *Gate) Begin(root string) Step {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.flying[root] {
		return Wait
	}
	if at, ok := g.until[root]; ok {
		if g.clock.Now().Before(at) {
			return Fallback
		}
		delete(g.until, root)
	}
	g.flying[root] = true
	return Start
}

// End ends the start Begin allowed; ok false starts the root's cooldown.
func (g *Gate) End(root string, ok bool) {
	if ok {
		g.Wait(root, 0)
	} else {
		g.Wait(root, Cooldown)
	}
}

// Wait ends the start Begin allowed and makes root wait d for its next try (0: none).
func (g *Gate) Wait(root string, d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.flying, root)
	if d > 0 {
		g.until[root] = g.clock.Now().Add(d)
	}
}

// Cooling is whether root waits out a cooldown now.
func (g *Gate) Cooling(root string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.until[root]
	return ok && g.clock.Now().Before(at)
}

// Flying is whether a start for root is on its way: its supervisor is being attached and its signals wait for it.
func (g *Gate) Flying(root string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.flying[root]
}

// Fail starts root's cooldown without a start of ours: its supervisor exists but cannot be reached.
func (g *Gate) Fail(root string) { g.End(root, false) }

// Above picks the conversation for a supervisor Agent's escalations. It keeps an existing route when eligible,
// then tries the originating conversation, the prior supervisor, and finally main.
func Above(above, origin, supervisor, main string, unfit func(string) bool) string {
	for _, c := range []string{above, origin, supervisor} {
		if c != "" && !unfit(c) {
			return c
		}
	}
	return main
}

// Fit splits candidates (a supervisor's pieces to adopt, in order) into those that fit under most open workers, given
// that open of them are open already, and those that stay with the conversation above.
func Fit[T any](open int, candidates []T, most int) (take, left []T) {
	room := max(0, most-open)
	if room >= len(candidates) {
		return candidates, nil
	}
	return candidates[:room], candidates[room:]
}

// Missed counts one more digest that found supervisor Agent ref's session not listed, and says how many in a row.
func (g *Gate) Missed(ref string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.missed[ref]++
	return g.missed[ref]
}

// Seen forgets the digests that found ref's session missing: it is listed again.
func (g *Gate) Seen(ref string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.missed, ref)
}

// Gone records that the to-dos of supervisor Agent ref went back to the conversation above them; Left says so.
func (g *Gate) Gone(ref string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gone[ref] = true
	delete(g.missed, ref)
}

// Left is whether Gone was recorded for supervisor Agent ref: what was still to be told it is moot.
func (g *Gate) Left(ref string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gone[ref]
}

// GoneNotice is the one notice the conversation above hears when supervisor Agent session is gone: n to-dos are its
// own to supervise again. removed: the owner took the Agent away.
func GoneNotice(session string, n int, removed bool) string {
	why, next := "it stopped and did not take its messages", "A new supervisor Agent may start for it later."
	if removed {
		why, next = "it was removed", "No new supervisor Agent is started for it by itself."
	}
	return fmt.Sprintf("Its supervisor Agent %s is gone (%s), so %d to-do(s) of this request are yours again: you supervise them as before. %s", session, why, n, next)
}
