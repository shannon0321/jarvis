package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
)

// An assistant conversation's tool calls are counted through the path every call takes (mcpCall): the tool and whether
// it failed, never an argument. An Agent's calls are counted under the workers' runtime.
func TestAssistantToolCallsAreCounted(t *testing.T) {
	s, _, _ := roleContractStoredService(t)
	before := time.Now().Add(-time.Minute)
	if res := s.mcpCall(context.Background(), "server", "conv1", "no_such_tool", json.RawMessage(`{"note":"private words"}`), true); !res.IsError {
		t.Fatal("an unknown tool answered")
	}
	s.mcpCall(context.Background(), "server", "agent-session", "no_such_tool", nil, false) // an Agent's call

	if got := s.toolUse.Usage(tooluse.WorkerRuntime, before)["no_such_tool"]; got.Calls != 1 || got.Errors != 1 {
		t.Errorf("the Agent's no_such_tool usage = %+v", got)
	}
	if got := s.toolUse.Usage(s.callerRuntime(context.Background()), before)["no_such_tool"]; got.Calls != 1 || got.Errors != 1 {
		t.Errorf("the main conversation's no_such_tool usage = %+v", got)
	}
}
