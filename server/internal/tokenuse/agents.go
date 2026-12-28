package tokenuse

import "slices"

// FileAgents are the agents whose usage can be reconstructed from local records.
// Keep runtime event admission and full-window replacement on the same boundary.
func FileAgents() []string { return []string{Claude, Codex, Agy} }

// FileMetered reports whether an agent uses local records rather than runtime events.
func FileMetered(agent string) bool { return slices.Contains(FileAgents(), agent) }

// ReplacementAgents scopes a node's full window to the adapters it ran.
// Reports predating file_agents covered Claude, Codex and unattributed usage.
func ReplacementAgents(reported []string) []string {
	if reported == nil {
		return []string{"", Claude, Codex}
	}
	return reported
}
