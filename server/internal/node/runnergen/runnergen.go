// Package runnergen decides a node's runner generations (noderunner): which runner of each kind is current, which
// drain, and which sessions move between them under an epoch the host keeps
// (AGENTS/operations/node-runners.md "Generations").
//
// The newest runner of the installed build is a kind's current one; with none of it running, the newest there is: a
// build whose runner does not come up leaves the older generation serving. Every other runner of the kind drains into
// it: it takes no new session, and each of its sessions moves to the current one at its turn's end. Which runner is
// newer is told by when each registered, so a host that starts again (and knows nothing of what it told the runners
// before) comes to the same decisions, and a draining runner that is left alone is told to stop draining.
//
// The service and the host read the same registry for which generations run (Lineup): when the service may start the
// installed build's runner (Admit: a generation drained past DrainBound no longer holds it back), and
// what the host reports to the manager (Builds).
package runnergen

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
)

// DrainState is the last role acknowledged on this connection. A runner
// keeps its role across a host replacement, even if a reply was lost.
type DrainState uint8

const (
	Serving DrainState = iota
	Draining
	Unconfirmed
)

// Conn is a runner's connection as the host sees it.
type Conn struct {
	Serial   int       // the connection's, after Born in telling the newer runner
	Born     time.Time // when the runner registered (noderunner.Record.At)
	Kind     string
	Outdated bool // its build is no longer the installed one
	Drain    DrainState
}

// Plan says which runners to tell to drain and which to tell to stop draining, by serial.
func Plan(conns []Conn) (drain, undrain []int) {
	kinds := map[string][]Conn{}
	for _, c := range conns {
		kinds[c.Kind] = append(kinds[c.Kind], c)
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		current, found := Current(kinds[kind])
		for _, c := range newestFirst(kinds[kind]) {
			switch {
			case found && c.Serial == current.Serial:
				if c.Drain != Serving {
					undrain = append(undrain, c.Serial)
				}
			case c.Drain != Draining:
				drain = append(drain, c.Serial)
			}
		}
	}
	return drain, undrain
}

// Current is the runner of conns (one kind's) that takes its new sessions.
func Current(conns []Conn) (Conn, bool) {
	if len(conns) == 0 || !noderunner.Supports(conns[0].Kind) {
		return Conn{}, false
	}
	newest := newestFirst(conns)
	return newest[max(0, slices.IndexFunc(newest, func(c Conn) bool { return !c.Outdated }))], true
}

func newestFirst(conns []Conn) []Conn {
	out := slices.Clone(conns)
	slices.SortFunc(out, func(a, b Conn) int {
		if c := b.Born.Compare(a.Born); c != 0 {
			return c
		}
		return cmp.Compare(b.Serial, a.Serial)
	})
	return out
}
