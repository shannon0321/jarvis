package assistantwire

import (
	"slices"
	"testing"
)

// An Agent keeps only report_to_supervisor and A2A of the tools that reach other Agents and the supervisor: the lists
// the node binds callers to and the Claude Code allowlist are these and no more.
func TestAgentToolLists(t *testing.T) {
	if want := []string{"a2a_sessions", "a2a_read", "a2a_create", "a2a_send"}; !slices.Equal(A2AToolNames, want) {
		t.Errorf("A2AToolNames = %v, want %v", A2AToolNames, want)
	}
	for _, gone := range []string{"task_spawn", "dispatch_start", "dispatch_read", "a2a_report", "a2a_cancel", "a2a_get", "todo_decisions", "todo_decision_add", "todo_bind_thread", "persona_call"} {
		for _, list := range [][]string{A2AToolNames, AgentOwnTools, AgentToolNames} {
			if slices.Contains(list, gone) {
				t.Errorf("%s is still in %v", gone, list)
			}
		}
	}
	for _, name := range []string{"report_to_supervisor"} {
		if !slices.Contains(AgentToolNames, name) || !slices.Contains(AgentOwnTools, name) {
			t.Errorf("%s is missing from the Agents' own tools", name)
		}
	}
}
