package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
)

// machinePresets lists the computer's launchers and presets using the New Agent picker's discovery.
func (s *Service) machinePresets(ctx context.Context, machine string) agents.PresetList {
	launchers, err := s.pickerLaunchers(ctx, machine)
	if err != nil {
		return agents.PresetList{Err: err}
	}
	_, tiers := s.pickerTiers(ctx, machine, launchers)
	var out agents.PresetList
	for _, launcher := range launchers {
		out.Launchers = append(out.Launchers, launcher.Name)
	}
	for _, t := range tiers {
		_, unavailable := s.launcherUnusableFor(ctx, machine, t.Launcher, t.Model)
		out.Presets = append(out.Presets, agents.Preset{
			Name: t.Name, Launcher: t.Launcher, Model: t.Model, Effort: t.Effort, Speed: t.Speed,
			Description: t.Description, Unavailable: unavailable,
		})
	}
	return out
}
