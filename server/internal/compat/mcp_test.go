package compat

import "testing"

func TestMCPCallToolNameResolvesAntigravitysSpellingOnly(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"mcp_persona_agent_send":          "agent_send",
		"mcp_persona_0a1b2c3d_todo_get":   "todo_get",
		"mcp_" + MCPServer + "_todo_list": "todo_list",
		"mcp_persona_nope":                "nope", // resolved, and unknown where it is looked up
		"agent_send":                      "agent_send",
		"mcp__persona__agent_send":        "mcp__persona__agent_send",
		"mcp_other_agent_send":            "mcp_other_agent_send",
		"mcp_persona_":                    "mcp_persona_",
	} {
		if got := MCPCallToolName(name); got != want {
			t.Errorf("MCPCallToolName(%q) = %q, want %q", name, got, want)
		}
	}
}
