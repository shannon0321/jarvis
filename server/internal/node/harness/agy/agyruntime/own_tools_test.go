package agyruntime

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Persona's own tools run unasked in the default mode: the assistant's all, an Agent's own; commands and other servers
// still ask.
func TestPersonasOwnToolsRunUnasked(t *testing.T) {
	for _, c := range []struct {
		call      string
		assistant bool
		want      decision
	}{
		{"mcp_persona_report_to_supervisor", false, allowAction},
		{"mcp__persona__task_review", false, allowAction},
		{"mcp_persona_machine_exec", false, askOwner},
		{"mcp_persona_room_send", true, allowAction},
		{"run_command", true, askOwner},
		{"mcp_example_send", true, askOwner},
	} {
		s := row{sessionRow: sessionRow{PermissionMode: proto.ModeDefault, Assistant: c.assistant}}
		if got := permissionPolicy(s, false, acp.ToolCallRef{Name: c.call}); got != c.want {
			t.Errorf("%s (assistant %v): %v, want %v", c.call, c.assistant, got, c.want)
		}
	}
}
