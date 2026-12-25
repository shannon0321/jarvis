package voice

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The voice names the agent by its catalog display name, and by what the session reports for one the catalog lacks.
func TestAgentLabel(t *testing.T) {
	for _, c := range []struct {
		name  string
		agent string
		label string
		want  string
	}{
		{name: "agy without a label", agent: "agy", want: "Antigravity"},
		{name: "no agent is Claude Code", agent: "", want: "Claude Code"},
		{name: "claude", agent: "claude", want: "Claude Code"},
		{name: "codex", agent: "codex", want: "Codex"},
		{name: "an unknown agent keeps its name", agent: "foo", want: "foo"},
		{name: "a label wins", agent: "codex", label: "My Codex", want: "My Codex"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := agentLabel(&proto.Session{Agent: c.agent, AgentLabel: c.label}); got != c.want {
				t.Fatalf("agentLabel(%q, %q) = %q, want %q", c.agent, c.label, got, c.want)
			}
		})
	}
}
