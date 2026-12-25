package proto

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// AgentFilter is an extension's rule of agent sessions kept out of Agents (extension point agent_filters, #2428), as
// the hub hands it to a node (node.configure agent_filters): a session of one of Agents (none: both) goes when any
// matcher fits it. Only the filters that hold are sent.
type AgentFilter struct {
	Extension            string   `json:"extension"`
	ID                   string   `json:"id"`
	Agents               []string `json:"agents,omitempty"`
	Originators          []string `json:"originators,omitempty"`
	AddedDirs            []string `json:"added_dirs,omitempty"`
	FirstMessagePrefixes []string `json:"first_message_prefixes,omitempty"`
	// Sources: Codex and its forks: the thread's source as SessionMarks.Source names it, a path.Match glob
	// ("custom:*"). Absent from older managers; an older node ignores it.
	Sources []string `json:"sources,omitempty"`
}

// SessionMarks are what a session file says of where the session came from, read from its head.
type SessionMarks struct {
	Originator string   // Codex: session_meta.originator
	AddedDirs  []string // Claude Code: the environment's additionalWorkingDirectories
	First      string   // the first user message
	// Source: Codex and its forks: where the thread came from, as its rollout's session_meta or its database row says
	// (codex.SourceName: "cli", "exec", "subagent", "custom:<name>").
	Source string
}

// Matches says whether the filter takes a session of agent ("claude", "codex") with these marks; home expands "~/".
func (f AgentFilter) Matches(agent string, m SessionMarks, home string) bool {
	if len(f.Agents) > 0 && !slices.Contains(f.Agents, agent) {
		return false
	}
	if m.Originator != "" && slices.Contains(f.Originators, m.Originator) {
		return true
	}
	if m.Source != "" && slices.ContainsFunc(f.Sources, func(p string) bool { ok, _ := path.Match(p, m.Source); return ok }) {
		return true
	}
	for _, want := range f.AddedDirs {
		want = filepath.Clean(ExpandHome(want, home))
		for _, d := range m.AddedDirs {
			d = filepath.Clean(d)
			if d == want || strings.HasPrefix(d, want+string(filepath.Separator)) {
				return true
			}
		}
	}
	first := strings.TrimSpace(m.First)
	for _, p := range f.FirstMessagePrefixes {
		if p = strings.TrimSpace(p); p != "" && strings.HasPrefix(first, p) {
			return true
		}
	}
	return false
}

// ValidSourcePattern: p is a source (SessionMarks.Source) or a path.Match glob of sources, narrower than "*": a glob
// every source matches would take the user's own threads with the rest.
func ValidSourcePattern(p string) bool {
	_, err := path.Match(p, "")
	return err == nil && p == strings.TrimSpace(p) && strings.Trim(p, "*") != ""
}

// AgentFiltered says whether any of filters takes the session.
func AgentFiltered(filters []AgentFilter, agent string, m SessionMarks, home string) bool {
	return slices.ContainsFunc(filters, func(f AgentFilter) bool { return f.Matches(agent, m, home) })
}
