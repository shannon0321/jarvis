package assistant

import (
	"context"
	"encoding/json"
	"strings"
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

// A refused call is recorded with why, an Agent's as the main conversation's: the start of the refusal, without the to-do
// title and the message it repeats. Of a tool that is not Persona's own only the counts are kept.
func TestARefusedCallIsRecordedWithWhy(t *testing.T) {
	s, _, _ := roleContractStoredService(t)
	ctx := context.Background()
	for _, c := range []struct {
		session, tool, args, repeats string
		assistant                    bool
	}{
		{"conv1", "todo_get", `{"id":"Ship the invoice fix"}`, "Ship the invoice fix", true},
		{"conv1", "schedule_state_set", `{"text":"cursor 7"}`, "run key", true},
		{"agent-session", "tool_info", `{"name":"Meet me at the old mill"}`, "Meet me at the old mill", false},
		{"agent-session", "no_such_tool", `{}`, "no_such_tool", false},
	} {
		res := s.mcpCall(ctx, "server", c.session, c.tool, json.RawMessage(c.args), c.assistant)
		if !res.IsError || !strings.Contains(resultText(res), c.repeats) {
			t.Fatalf("%s: %+v", c.tool, res)
		}
	}
	if err := s.toolUse.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var stored json.RawMessage
	if ok, err := s.store().Setting(ctx, tooluse.UsageKey, &stored); !ok || err != nil {
		t.Fatalf("stored %v, %v", ok, err)
	}
	for _, want := range []string{
		`"todo_get":{"calls":1,"errors":1,"refusals":{"no to-do …: todo_list has their ids":1}}`,
		`"schedule_state_set":{"calls":1,"errors":1,"refusals":{"schedule_state_set requires the current run key and state text":1}}`,
		`"tool_info":{"calls":1,"errors":1,"refusals":{"Tool … is not available in this session. Available tools: `,
		`"no_such_tool":{"calls":1,"errors":1}`,
	} {
		if !strings.Contains(string(stored), want) {
			t.Errorf("the record lacks %s", want)
		}
	}
	if strings.Contains(string(stored), "invoice") || strings.Contains(string(stored), "old mill") || t.Failed() {
		t.Errorf("the record: %s", stored)
	}
}
