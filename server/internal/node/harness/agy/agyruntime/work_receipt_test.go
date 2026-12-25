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
	if _, item := w.tool(completed, at); item.WorkReceipt != nil {
		t.Fatal("bound a result without its call declaration")
	}
	if _, item := other.tool(started, at); item.WorkReceipt != nil {
		t.Fatal("bound a result from another conversation")
	}
	if _, item := w.tool(started, at); item.WorkReceipt == nil || item.WorkReceipt.PlanID != "plan-a" || item.WorkReceipt.Count != 2 || item.ToolUseID != "native-call" {
		t.Fatalf("receipt after replay = %+v, %+v", item, item.WorkReceipt)
	}
	late := completed
	late.ToolCallID, late.RawOutput = "late-output", nil
	lateStart := started
	lateStart.ToolCallID = late.ToolCallID
	_, _ = w.tool(lateStart, at)
	if _, item := w.tool(late, at); item.WorkReceipt != nil {
		t.Fatal("completion alone supplied a receipt")
	}
	late.Status, late.RawOutput = "", json.RawMessage(output)
	if _, item := w.tool(late, at); item.WorkReceipt == nil || item.ToolUseID != "late-output" {
		t.Fatalf("output after completion = %+v", item)
	}
	_, _ = w.tool(started, at)
	completed.RawOutput = json.RawMessage(`{"content":[{"type":"text","text":"persona_work_receipt"}]}`)
	if _, item := w.tool(completed, at); item.WorkReceipt != nil {
		t.Fatal("used text as structured output")
	}
	_, _ = w.tool(started, at)
	completed.Status, completed.RawOutput = acp.ToolFailed, json.RawMessage(output)
	if _, item := w.tool(completed, at); item.WorkReceipt != nil {
		t.Fatal("bound a failed call")
	}
}
