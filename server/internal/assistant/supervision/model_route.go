package supervision

import (
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Tier = assistantwire.ModelTier

// Tiers resolves supervision from the active profile.
type Tiers map[string]Tier

func (p Tiers) Paired(workerTier string) string {
	name := "supervisor-" + workerTier
	if _, ok := p[name]; ok && workerTier != "" {
		return name
	}
	return ""
}

// Launch identifies the execution settings workers vote on, independent of preset names.
type Launch struct{ Launcher, Model, Effort string }

type Route struct {
	Tier string
	Launch
}

func (p Tiers) preset(name string) Route {
	t := p[name]
	return Route{name, Launch{t.Launcher, t.Model, t.Effort}}
}

// Worker keeps the plan's tier for pairing. A session without a recorded tier
// identifies a preset only by matching all three settings.
func (p Tiers) Worker(name string, launch Launch) Route {
	if name != "" {
		p[name].Apply(&launch.Launcher, &launch.Model, &launch.Effort)
		return Route{name, launch}
	}
	if launch.Launcher != "" {
		for _, tier := range slices.Sorted(maps.Keys(p)) {
			if tier != "supervisor" && !strings.HasPrefix(tier, "supervisor-") && p.preset(tier).Launch == launch {
				return Route{tier, launch}
			}
		}
	}
	return Route{Launch: launch}
}

// A launcher dedicated to one paired tier retains its supervision boundary
// across model revisions. This does not bind the worker to an edited preset.
func (p Tiers) pair(w Route) string {
	if w.Tier != "" || w.Launcher == "" {
		return p.Paired(w.Tier)
	}
	var pair string
	for name, t := range p {
		if name == "supervisor" || strings.HasPrefix(name, "supervisor-") || t.Launcher != w.Launcher {
			continue
		}
		if pair != "" || p.Paired(name) == "" {
			return ""
		}
		pair = p.Paired(name)
	}
	return pair
}

// Supervisor prefers the shared tier's pair and the profile's supervisor.
// Otherwise vote by launch, breaking ties in input order, and honor the winning tier's pair.
func (p Tiers) Supervisor(workers []Route) Route {
	var shared string
	counts := make(map[Launch]int)
	for i, w := range workers {
		if i == 0 {
			shared = p.pair(w)
		} else if p.pair(w) != shared {
			shared = ""
		}
		if w.Launcher != "" {
			counts[w.Launch]++
		}
	}
	if shared != "" {
		return p.preset(shared)
	}
	if _, ok := p["supervisor"]; ok {
		return p.preset("supervisor")
	}
	var best Route
	for _, w := range workers {
		if counts[w.Launch] > counts[best.Launch] {
			best = w
		}
	}
	if paired := p.pair(best); paired != "" {
		return p.preset(paired)
	}
	if best.Tier != "" && p.preset(best.Tier).Launch == best.Launch {
		return best
	}
	return p.Worker("", best.Launch)
}

func matchesTier(t Tier, row proto.Session) bool {
	return t.Launcher == row.Launcher && (t.Model == "" || t.Model == row.Model) &&
		(t.Effort == "" || t.Effort == "auto" || t.Effort == row.Effort)
}

// AllowsLeader keeps paired supervision within the assigned execution profile.
// A leader on a dedicated launcher cannot inherit work assigned to a different launcher.
func (p Tiers) AllowsLeader(worker Route, leader proto.Session) bool {
	if paired := p.pair(worker); paired != "" {
		return matchesTier(p[paired], leader)
	}
	configured := worker.Launcher
	if general, ok := p["supervisor"]; ok {
		configured = general.Launcher
	}
	if configured != "" && configured != leader.Launcher {
		for name := range p {
			if strings.HasPrefix(name, "supervisor-") && p[name].Launcher == leader.Launcher {
				return false
			}
		}
	}
	return true
}

// AllowsModel keeps a model selected through a profile on a launcher that provides it.
// Unlisted models still go to the launcher for validation.
func (p Tiers) AllowsModel(launcher, model string) bool {
	if launcher == "" || model == "" {
		return true
	}
	found := false
	for _, tier := range p {
		if tier.Model == model {
			found = true
			if tier.Launcher == launcher {
				return true
			}
		}
	}
	return !found
}
