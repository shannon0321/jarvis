package profile

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func ConfiguredModelDefault(settings map[string]any, inherited map[string]string, args []string, models []proto.AgentModel) []proto.AgentModel {
	model, _ := settings["model"].(string)
	env := make(map[string]string, len(inherited))
	maps.Copy(env, inherited)
	maps.Copy(env, StringSettingsEnv(settings))
	selectedID := strings.TrimSpace(cmp.Or(shellcmd.LastModelArg(args), env["ANTHROPIC_MODEL"], strings.TrimSpace(model)))
	model = ResolveTier(selectedID, func(key string) string { return env[key] })
	if !proto.ValidModelID(model) {
		return models
	}
	// An exact ID is the explicit selection; only without one may a uniquely
	// resolved alias stand for it. Several aliases for one model are ambiguous.
	match := func(exact bool) int {
		found := -1
		for i, m := range models {
			if exact && m.ID == model || !exact && m.Resolved == model {
				if found >= 0 {
					return -2
				}
				found = i
			}
		}
		return found
	}
	selected := match(true)
	if selected == -1 {
		selected = match(false)
	}
	if selected < 0 {
		if selected == -1 && (shellcmd.LastModelArg(args) != "" || env["ANTHROPIC_MODEL"] != "") && !IsTierAlias(model) {
			// The gateway can name a model that the CLI's account catalog did not enumerate.
			out := slices.Clone(models)
			for i := range out {
				if out[i].Default {
					out[i].Resolved = model
					return out
				}
			}
		}
		return models
	}
	out := slices.Clone(models)
	for i := range out {
		out[i].Default = i == selected
	}
	// Environment beats --effort, which beats the persisted default. An unknown or unsupported override is not
	// permission to display the lower-priority setting; keep the native catalog's effort in that case.
	effort := env["CLAUDE_CODE_EFFORT_LEVEL"]
	if effort == "" {
		effort = claude.CatalogEffortArg(args)
	}
	if effort == "" {
		// A saved per-model level beats effortLevel in the same file. Native matching also covers aliases, dated
		// snapshots and provider-specific IDs; keep its answer whenever that matching may apply.
		if value, present := settings["modelSettings"]; present {
			perModel, readable := value.(map[string]any)
			if !readable || len(perModel) > 0 {
				return out
			}
		}
		if configured, _ := settings["effortLevel"].(string); SupportsDefaultEffort(configured) {
			effort = configured
		}
	}
	if slices.Contains(out[selected].Efforts, effort) {
		out[selected].DefaultEffort = effort
	}
	return out
}

// StringSettingsEnv is a Claude Code settings document's string env values.
func StringSettingsEnv(s map[string]any) map[string]string {
	out := map[string]string{}
	env, _ := s["env"].(map[string]any)
	for k, v := range env {
		if v, ok := v.(string); ok {
			out[k] = v
		}
	}
	return out
}
