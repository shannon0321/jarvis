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

// WorkerPreset identifies an existing worker by its launcher and current execution settings.
// A launcher shared by different profiles needs a model match to identify its supervision route.
func (p Tiers) WorkerPreset(row proto.Session) string {
	var selected string
	ambiguous := false
	for _, name := range slices.Sorted(maps.Keys(p)) {
		tier := p[name]
		if row.Launcher == "" || tier.Launcher != row.Launcher || name == "supervisor" || strings.HasPrefix(name, "supervisor-") {
			continue
		}
		if matchesTier(tier, row) {
			return name
		}
		if selected == "" {
			selected = name
		} else if SupervisorPreset(p, selected) != SupervisorPreset(p, name) {
			ambiguous = true
		}
	}
	if ambiguous {
		return ""
	}
	return selected
}

func matchesTier(t Tier, row proto.Session) bool {
	return t.Launcher == row.Launcher && (t.Model == "" || t.Model == row.Model) &&
		(t.Effort == "" || t.Effort == "auto" || t.Effort == row.Effort)
}

// AllowsLeader keeps paired supervision within the assigned execution profile.
// A leader on a dedicated launcher cannot inherit work assigned to a different launcher.
func (p Tiers) AllowsLeader(workerTier string, leader proto.Session) bool {
	if paired := p.Paired(workerTier); paired != "" {
		return matchesTier(p[paired], leader)
	}
	if configured, ok := p[SupervisorPreset(p, workerTier)]; ok && configured.Launcher != leader.Launcher {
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

// WorkerTier uses the root worker's recorded tier, or the tier shared by every supervised piece.
func WorkerTier[T any](workers []T, root string, tierOf func(T) (id, tier string)) string {
	var common string
	for i, worker := range workers {
		id, tier := tierOf(worker)
		if id == root && tier != "" {
			return tier
		}
		if i == 0 {
			common = tier
		} else if tier != common {
			common = ""
		}
	}
	return common
}

// SupervisorPreset finds the first matching key in the active model profile.
func SupervisorPreset(tiers Tiers, workerTier string) string {
	if name := tiers.Paired(workerTier); name != "" {
		return name
	}
	for _, name := range [...]string{"supervisor", "simple"} {
		if _, ok := tiers[name]; ok {
			return name
		}
	}
	return ""
}
