package agyruntime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
)

func TestACPWorkReceiptSurvivesCompletionBeforeToolDeclaration(t *testing.T) {
	t.Parallel()
	var runtime Runtime
	runtime.live = make(map[string]*liveWork)
	w := runtime.liveLocked("session-a")
	other := runtime.liveLocked("session-b")
	at := time.Unix(10, 0).UTC()
	const output = `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"task_plan","plan_id":"plan-a","count":2,"todo_ids":["todo-a"]}}}`
	const rawArgs = `{"name":"task_plan","arguments":{"tasks":[]}}`
	completed := acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: "native-call", Status: acp.ToolCompleted, RawOutput: json.RawMessage(output)}
	started := acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: "native-call", Name: "mcp_persona_persona_call", Status: acp.ToolInProgress, RawInput: json.RawMessage(rawArgs)}
	if res := w.tool(completed, at, nil); res.receipt.WorkReceipt != nil {
		t.Fatal("bound a result without its call declaration")
	}
	if res := other.tool(started, at, nil); res.receipt.WorkReceipt != nil {
		t.Fatal("bound a result from another conversation")
	}
	if res := w.tool(started, at, nil); res.receipt.WorkReceipt == nil || res.receipt.WorkReceipt.PlanID != "plan-a" || res.receipt.WorkReceipt.Count != 2 || res.receipt.ToolUseID != "native-call" {
		t.Fatalf("receipt after replay = %+v, %+v", res.receipt, res.receipt.WorkReceipt)
	}
	late := completed
	late.ToolCallID, late.RawOutput = "late-output", nil
	lateStart := started
	lateStart.ToolCallID = late.ToolCallID
	_ = w.tool(lateStart, at, nil)
	if res := w.tool(late, at, nil); res.receipt.WorkReceipt != nil {
		t.Fatal("completion alone supplied a receipt")
	}
	late.Status, late.RawOutput = "", json.RawMessage(output)
	if res := w.tool(late, at, nil); res.receipt.WorkReceipt == nil || res.receipt.ToolUseID != "late-output" {
		t.Fatalf("output after completion = %+v", res.receipt)
	}
	_ = w.tool(started, at, nil)
	completed.RawOutput = json.RawMessage(`{"content":[{"type":"text","text":"persona_work_receipt"}]}`)
	if res := w.tool(completed, at, nil); res.receipt.WorkReceipt != nil {
		t.Fatal("used text as structured output")
	}
	_ = w.tool(started, at, nil)
	completed.Status, completed.RawOutput = acp.ToolFailed, json.RawMessage(output)
	if res := w.tool(completed, at, nil); res.receipt.WorkReceipt != nil {
		t.Fatal("bound a failed call")
	}
}
