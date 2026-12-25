package runnergen

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DrainBound is how long a generation may drain and still hold back the start of the installed build's runner. Past
// it the generation is pinned (a session of it never reaches a quiet boundary, or its runner holds on), and the
// installed build's runner starts beside it: pinned or not, a draining runner's sessions still move only at a quiet
// boundary.
const DrainBound = time.Hour

// MaxLive is how many generations of one kind may run at once, pinned ones included: a further build waits for one
// of them to end.
const MaxLive = 3

// Generation is a live runner as the registry (noderunner) has it, and what the lineup makes of it.
type Generation struct {
	noderunner.Record
	// Installed: it runs the installed build. Current: it takes its kind's new sessions (Current's choice).
	Installed, Current bool
	// DrainingSince is when the first runner of its kind registered after it (its own registration when none did:
	// a newer runner that is not current drains from its start); zero for the current one. Pinned: drained longer than
	// DrainBound.
	DrainingSince time.Time
	Pinned        bool
}

// Lineup is the live runners of entries by kind, oldest first, against the installed build's fingerprint. The service and the host read the same registry, so they agree on it.
func Lineup(entries []noderunner.Entry, installed string, now time.Time) []Generation {
	var out []Generation
	for _, e := range entries {
		if e.Alive {
			out = append(out, Generation{Record: e.Record, Installed: installed != "" && e.Exe == installed})
		}
	}
	slices.SortStableFunc(out, func(a, b Generation) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), a.At.Compare(b.At), cmp.Compare(a.Gen, b.Gen))
	})
	for start := 0; start < len(out); {
		end := start + 1
		for end < len(out) && out[end].Kind == out[start].Kind {
			end++
		}
		kind := out[start:end]
		conns := make([]Conn, len(kind))
		for i, g := range kind {
			conns[i] = Conn{Serial: i, Born: g.At, Kind: g.Kind, Outdated: !g.Installed}
		}
		current, found := Current(conns)
		for i := range kind {
			if kind[i].Current = found && i == current.Serial; kind[i].Current {
				continue
			}
			kind[i].DrainingSince = kind[i].At
			if i+1 < len(kind) {
				kind[i].DrainingSince = kind[i+1].At
			}
			kind[i].Pinned = now.Sub(kind[i].DrainingSince) > DrainBound
		}
		start = end
	}
	return out
}

// Admit says, for kind, whether the installed build's runner runs already, and whether the service may start it now:
// fewer than MaxLive generations of the kind run, and fewer than two hold it back (the current one and one draining
// within DrainBound).
func Admit(lineup []Generation, kind, installed string) (running, start bool) {
	live, holding := 0, 0
	for _, g := range lineup {
		if g.Kind != kind {
			continue
		}
		if g.Exe == installed {
			return true, false
		}
		live++
		if !g.Pinned {
			holding++
		}
	}
	return false, live < MaxLive && holding < 2
}

// Report is lineup as node.info and the node.runners event say it; installed is the installed build's generation
// ("" when it cannot be told).
func Report(lineup []Generation, installed string) proto.RunnerBuilds {
	out := proto.RunnerBuilds{Installed: installed, Runners: make([]proto.RunnerGeneration, 0, len(lineup))}
	for _, g := range lineup {
		r := proto.RunnerGeneration{Kind: g.Kind, Gen: g.Gen, Current: g.Current, Installed: g.Installed, Pinned: g.Pinned}
		if !g.DrainingSince.IsZero() {
			since := g.DrainingSince.UTC()
			r.DrainingSince = &since
		}
		out.Runners = append(out.Runners, r)
	}
	return out
}

// Builds keeps what a host last reported of its runners. Its zero value, and nil, report nothing.
type Builds struct {
	served, version string // the build the host runs: its fingerprint when it started, and its version

	mu   sync.Mutex
	last *proto.RunnerBuilds
}

// NewBuilds is the report of a host that runs version, from the file whose fingerprint was served when it started.
func NewBuilds(served, version string) *Builds { return &Builds{served: served, version: version} }

// Observe reads the registry in dir against the installed build's fingerprint and returns the report, and whether it
// differs from the last one (the first one does).
func (b *Builds) Observe(dir, installed string, now time.Time) (proto.RunnerBuilds, bool) {
	if b == nil {
		return proto.RunnerBuilds{}, false
	}
	entries, _ := noderunner.List(dir)
	lineup := Lineup(entries, installed, now)
	gen := ""
	if installed != "" && installed == b.served {
		gen = proto.RunnerGen(b.version)
	} else if i := slices.IndexFunc(lineup, func(g Generation) bool { return g.Installed }); i >= 0 {
		gen = lineup[i].Gen
	}
	report := Report(lineup, gen)
	raw, _ := json.Marshal(report)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last != nil {
		if before, _ := json.Marshal(b.last); string(before) == string(raw) {
			return report, false
		}
	}
	b.last = &report
	return report, true
}

// Last is the last report Observe made; nil before the first.
func (b *Builds) Last() *proto.RunnerBuilds {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

// Run calls pass every period until ctx ends: the host's generation passes.
func Run(ctx context.Context, every time.Duration, pass func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pass(ctx)
		}
	}
}
