package transcript

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCollaborationSurvivesTranscriptFolding(t *testing.T) {
	t.Parallel()
	const receipt = `{"machine_id":"example-computer","session_id":"codex-peer","title":"Review","launcher":"codex","input_id":"example-input"}`
	for _, test := range []struct {
		name string
		rows []string
		kind string
	}{
		{"Claude create", []string{
			`{"type":"assistant","uuid":"start","message":{"role":"assistant","content":[{"type":"tool_use","id":"call","name":"mcp__persona__a2a_create","input":{"prompt":"Check this sample","launcher":"codex"}}]}}`,
			`{"type":"user","uuid":"result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":` + jsonString(receipt) + `}]}}`,
		}, "create"},
		{"Codex MCP send", []string{
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"call","server":"persona","tool":"a2a_send","arguments":{"session_id":"codex-peer","text":"Check this sample"},"status":"completed","result":{"structuredContent":` + receipt + `}}}}`,
		}, "send"},
		{"Codex MCP send with content result", []string{
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"call","server":"persona","tool":"agent_send","arguments":{"session_id":"codex-peer","text":"Check this sample"},"status":"completed","result":{"content":[{"type":"text","text":` + jsonString("Sent.\nPersona delivery: "+receipt) + `}]}}}}`,
		}, "send"},
		{"Codex rollout response pair", []string{
			`{"type":"response_item","payload":{"type":"function_call","call_id":"call","name":"mcp__persona__a2a_send","arguments":"{\"session_id\":\"codex-peer\",\"text\":\"Check this sample\"}"}}`,
			`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call","output":[{"type":"text","text":` + jsonString(receipt) + `}]}}`,
		}, "send"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			meta := &Meta{}
			meta.TrackTurnState()
			var items []proto.Item
			for i, row := range test.rows {
				items = append(items, ParseLine(i+1, []byte(row), meta)...)
			}
			if len(items) != 2 || items[0].Facets == nil || items[1].Facets == nil {
				t.Fatalf("missing tool pair: %+v", items)
			}
			use, result := items[0].Facets.Collaboration, items[1].Facets.Collaboration
			if use == nil || use.Kind != test.kind || use.Text != "Check this sample" {
				t.Fatalf("call projection: %+v", use)
			}
			wantStatus := "delivered"
			if test.kind == "create" {
				wantStatus = "started"
			}
			if result == nil || result.Status != wantStatus || result.TargetMachine != "example-computer" ||
				result.TargetSessionID != "codex-peer" || result.Title != "Review" || result.Launcher != "codex" ||
				result.InputID != "example-input" {
				t.Fatalf("receipt projection: %+v", result)
			}
			folded := FoldWork(append([]proto.Item{{ID: "thought", Kind: proto.KindThinking}}, items...))
			if len(folded) != 3 || folded[1].Kind != proto.KindToolUse || folded[2].Kind != proto.KindToolResult {
				t.Fatalf("collaboration folded: %+v", folded)
			}
		})
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestWorkProcessCardsStayAtTheirToolPositions(t *testing.T) {
	t.Parallel()
	use := func(id, name, args string) proto.Item {
		return proto.Item{ID: id, Kind: proto.KindToolUse, ToolUseID: id, ToolName: name, ToolInput: json.RawMessage(args)}
	}
	result := func(id string) proto.Item {
		return proto.Item{ID: "result-" + id, Kind: proto.KindToolResult, ToolUseID: id}
	}
	items := []proto.Item{
		use("command", "Bash", `{"command":"printf example"}`), result("command"),
		{ID: "thought", Kind: proto.KindThinking},
		use("plan", "mcp__persona__task_plan", `{"tasks":[{"title":"Review","prompt":"Check the sample"}]}`), result("plan"),
		use("schedule", "call_mcp_tool", `{"ServerName":"persona","ToolName":"schedule_followup","Arguments":"{\"at\":\"30m\",\"prompt\":\"Check again\"}"}`), result("schedule"),
		use("cancel", "Bash", `{"command":"personad tool schedule_cancel '{\"id\":\"once_example\"}'"}`), result("cancel"),
	}
	for i := range items {
		items[i].Seq = i + 1
	}
	folded := FoldWork(items)
	if len(folded) != 7 || folded[0].Kind != proto.KindFold {
		t.Fatalf("missing compact command range or process receipts: %+v", folded)
	}
	for i, item := range folded[1:] {
		if item.ID != items[i+3].ID || item.Seq != items[i+3].Seq {
			t.Fatalf("process item %d moved or disappeared: %+v", i, item)
		}
	}
}
