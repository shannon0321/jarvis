package codex

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Codex asking whether one of an Agent's own tools may run is answered without a card, asked as an elicitation or as a
// question. A request to execute a command still asks the owner.
func TestAnAgentsOwnToolRunsWithoutACard(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServer(t)
	call := func(id, tool string) {
		app.onThread("item/started", map[string]any{"turnId": "active",
			"item": map[string]any{"id": id, "type": "mcpToolCall", "server": "persona", "tool": tool, "status": "inProgress"}})
	}
	approval := func(id string) {
		app.write(map[string]any{"id": id, "method": "mcpServer/elicitation/request", "params": map[string]any{"threadId": "thread-main",
			"serverName": "persona", "mode": "form", "message": "Allow?", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"_meta": map[string]any{"codex_approval_kind": "mcp_tool_call"}}})
	}
	call("report", "report_to_supervisor")
	approval("elicit")
	if reply := app.receive(""); !strings.Contains(string(reply.Result), `"action":"accept"`) {
		t.Fatalf("the report: %s %v", reply.Result, reply.Error)
	}
	app.write(map[string]any{"id": "question", "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "thread-main",
		"itemId": "report", "questions": []any{map[string]any{"id": "mcp_tool_call_approval_report", "question": "Allow this tool?",
			"options": []any{map[string]string{"label": "Accept"}, map[string]string{"label": "Decline"}}}}}})
	if reply := app.receive(""); !strings.Contains(string(reply.Result), "Accept") {
		t.Fatalf("the report, asked as a question: %s", reply.Result)
	}
	app.onThread("item/completed", map[string]any{"turnId": "active",
		"item": map[string]any{"id": "report", "type": "mcpToolCall", "server": "persona", "tool": "report_to_supervisor", "status": "completed"}})

	for _, tool := range []string{"room_read", "room_send", "room_confirm", "agent_read", "knowledge_search", "task_plan", "persona_call"} {
		call(tool, tool)
		approval(tool)
		if reply := app.receive(""); !strings.Contains(string(reply.Result), `"action":"accept"`) {
			t.Fatalf("%s: %s %v", tool, reply.Result, reply.Error)
		}
		app.onThread("item/completed", map[string]any{"turnId": "active",
			"item": map[string]any{"id": tool, "type": "mcpToolCall", "server": "persona", "tool": tool, "status": "completed"}})
	}
	call("exec", "machine_exec")
	approval("other")
	if card := nextQuestionCard(t, cards); card.MCPServerName != "persona" {
		t.Fatalf("another tool: %+v", card)
	}
	answers <- proto.Resolution{Action: "decline"}
	if reply := app.receive(""); !strings.Contains(string(reply.Result), `"action":"decline"`) {
		t.Fatalf("another tool: %s", reply.Result)
	}
}
