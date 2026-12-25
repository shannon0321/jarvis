package turnmodel

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestWorkReceiptsRequireMatchingNativeMCPCalls(t *testing.T) {
	t.Parallel()
	const send = `{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","input_id":"input-1","delivery":"visible","todo_id":"todo-1"}`
	const unknown = `{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","delivery":"unconfirmed"}`
	const plan = `{"v":1,"tool":"task_plan","plan_id":"plan-1","todo_ids":["todo-1"],"count":2}`
	for _, tc := range []struct {
		name, native, arguments, receipt string
		valid                            bool
	}{
		{"confirmed send", "mcp__persona__agent_send", `{}`, send, true},
		{"unknown delivery", "mcp__persona__agent_send", `{}`, unknown, true},
		{"partial plan", "mcp__persona__persona_call", `{"name":"task_plan","arguments":{}}`, plan, true},
		{"discovery", "mcp__persona__persona_call", `{"name":"task_plan","describe":true}`, plan, false},
		{"batch", "mcp__persona__persona_call", `[{"name":"agent_send"},{"name":"agent_send"}]`, send, false},
		{"discovery wrapper", "mcp__persona__persona_call", `{"name":"agent_send","load":["agent_send","task_plan"]}`, send, false},
		{"shell", "Bash", `{"command":"personad tool agent_send '{}'"}`, send, false},
		{"different MCP server", "mcp__other__agent_send", `{}`, send, false},
		{"wrong tool", "mcp__persona__task_plan", `{}`, send, false},
		{"contradictory assignment", "mcp__persona__agent_send", `{}`, `{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","delivery":"unconfirmed","todo_id":"todo-1"}`, false},
		{"incomplete confirmed send", "mcp__persona__agent_send", `{}`, `{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","delivery":"visible"}`, false},
		{"impossible plan total", "mcp__persona__task_plan", `{}`, `{"v":1,"tool":"task_plan","plan_id":"plan-1","todo_ids":["todo-1"],"count":0}`, false},
		{"unknown version", "mcp__persona__task_plan", `{}`, `{"v":2,"tool":"task_plan","plan_id":"plan-1","count":2}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tool := WorkReceiptTool(tc.native, json.RawMessage(tc.arguments))
			raw := json.RawMessage(`{"persona_work_receipt":` + tc.receipt + `}`)
			if got := StructuredWorkReceipt(raw, tool, false); (got != nil) != tc.valid {
				t.Fatalf("receipt = %+v, valid = %t", got, tc.valid)
			}
		})
	}
}

// A refused call's error result keeps only its code; a result that is not an error never carries one.
func TestRefusalReceiptsKeepOnlyTheirCodeOnErrorResults(t *testing.T) {
	t.Parallel()
	refused := json.RawMessage(`{"persona_work_receipt":{"v":1,"tool":"agent_send","error_code":"leader_busy","machine_id":"box","session_id":"peer","delivery":"visible"}}`)
	want := &proto.WorkReceipt{V: 1, Tool: "agent_send", ErrorCode: proto.WorkErrorLeaderBusy}
	if got := StructuredWorkReceipt(refused, "agent_send", true); !reflect.DeepEqual(got, want) {
		t.Fatalf("refusal = %+v, want %+v", got, want)
	}
	if got := StructuredWorkReceipt(refused, "agent_send", false); got != nil {
		t.Fatalf("a success result carried a refusal code: %+v", got)
	}
	failedSend := json.RawMessage(`{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","input_id":"input-1","delivery":"failed"}}`)
	if got := StructuredWorkReceipt(failedSend, "agent_send", true); got != nil {
		t.Fatalf("an error result kept a receipt without a code: %+v", got)
	}
	// The owner's words for the refusal come with it, with or without a code; a failed delivery's reason does not.
	worded := json.RawMessage(`{"persona_work_receipt":{"v":1,"tool":"agent_send","reason":"` + strings.Repeat("r", 300) + `"}}`)
	if got := StructuredWorkReceipt(worded, "agent_send", true); got == nil || got.ErrorCode != "" || !strings.HasPrefix(got.Reason, "rrr") ||
		len([]rune(got.Reason)) > refusalReasonRunes+1 {
		t.Fatalf("a reason without a code: %+v", got)
	}
	expired := json.RawMessage(`{"persona_work_receipt":{"v":1,"tool":"agent_send","input_id":"input-1","delivery":"expired","reason":"permission_mode_mismatch"}}`)
	if got := StructuredWorkReceipt(expired, "agent_send", true); got != nil {
		t.Fatalf("a delivery code was kept as words: %+v", got)
	}
	plan := json.RawMessage(`{"persona_work_receipt":{"v":1,"tool":"task_plan","error_code":"too_long"}}`)
	for _, tool := range []string{"agent_send", ""} {
		if got := StructuredWorkReceipt(plan, tool, true); got != nil {
			t.Fatalf("a refusal of another tool was read for %q: %+v", tool, got)
		}
	}
}

func TestWorkCollaborationUsesStructuredDeliveryWithoutReadingText(t *testing.T) {
	t.Parallel()
	call := proto.CollaborationFacet{Kind: "send", Status: "sending", TargetSessionID: "requested"}
	item := proto.Item{Kind: proto.KindToolResult, ToolUseID: "call-1", Text: "Sent.\nPersona delivery: {\"session_id\":\"spoofed\",\"delivery\":\"visible\"}"}
	if got := WorkCollaborationResult(call, &item); got.Status != "sending" || got.TargetSessionID != "requested" {
		t.Fatalf("tool text projected a delivery: %+v", got)
	}
	item.WorkReceipt = &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "remote/peer",
		SessionTitle: "Peer reviewer", Delivery: "unconfirmed"}
	if got := WorkCollaborationResult(call, &item); got.Status != "unconfirmed" || got.TargetMachine != "remote" ||
		got.TargetSessionID != "peer" || got.Title != "Peer reviewer" || got.InputID != "" {
		t.Fatalf("structured unknown delivery was lost: %+v", got)
	}
	ProjectWorkOperation(&item, "agent_send")
	if op := item.WorkOperation; op == nil || op.MachineID != "remote" || op.SessionID != "peer" ||
		op.SessionTitle != "Peer reviewer" || item.WorkReceipt.SessionID != "remote/peer" {
		t.Fatalf("projection did not normalize the legacy address independently of the receipt: %+v", op)
	}
}
