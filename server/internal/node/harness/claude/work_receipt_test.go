package claude

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestWorkReceiptUsesClaudeNativeResultAcrossLiveAndSavedHistory(t *testing.T) {
	t.Parallel()
	const result = `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","input_id":"input-1","delivery":"visible","todo_id":"todo-1"}}}`
	const receipt = `{"type":"tool_result","tool_use_id":"native-send","content":"Sent"}`
	const alternate = `{"type":"tool_result","tool_use_id":"native-other","content":"Sent"}`
	rows := []string{
		`{"type":"assistant","uuid":"use-main","message":{"role":"assistant","content":[{"type":"tool_use","id":"native-send","name":"mcp__persona__agent_send","input":{"session_id":"peer","text":"Review"}},{"type":"tool_use","id":"native-other","name":"mcp__persona__agent_send","input":{"session_id":"another-peer","text":"Review"}}]}}`,
		`{"type":"user","uuid":"user-text","message":{"role":"user","content":"A user can mention persona_work_receipt"},"toolUseResult":` + result + `}`,
		`{"type":"user","uuid":"batch","message":{"role":"user","content":[` + receipt + `,` + alternate + `]},"toolUseResult":` + result + `}`,
		`{"type":"assistant","uuid":"use-confirmed","message":{"role":"assistant","content":[{"type":"tool_use","id":"native-confirmed","name":"mcp__persona__agent_send","input":{"session_id":"peer","text":"Review"}}]}}`,
		`{"type":"user","uuid":"result-confirmed","message":{"role":"user","content":[` + strings.Replace(receipt, "native-send", "native-confirmed", 1) + `]},"toolUseResult":` + result + `}`,
	}
	f := connect(t)
	take(t, f.ctx, f.hello)
	p := f.start(t, "Check the example", nil)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	p.emit(t, `{"type":"system","subtype":"init"}`)
	meta := transcript.Meta{ClaudeReader: Reader{}}
	var saved []proto.Item
	for i, row := range rows {
		saved = append(saved, transcript.ParseLine(i+1, []byte(row), &meta)...)
		p.emit(t, strings.Replace(row, `"toolUseResult"`, `"tool_use_result"`, 1))
	}
	p.emit(t, `{"type":"result","subtype":"success"}`)
	var streamed page
	f.next(t, "session.items", func(raw json.RawMessage) bool {
		var event page
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		for _, item := range event.Items {
			if item.ToolUseID == "native-confirmed" && item.Kind == proto.KindToolResult {
				streamed = event
				return true
			}
		}
		return false
	})
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
	var live page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &live)
	want := &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "peer", InputID: "input-1", Delivery: "visible", TodoID: "todo-1"}
	for _, items := range [][]proto.Item{saved, live.Items, streamed.Items} {
		seen := 0
		for _, it := range items {
			if it.WorkReceipt == nil {
				continue
			}
			if it.Kind != proto.KindToolResult || it.ToolUseID != "native-confirmed" || !reflect.DeepEqual(it.WorkReceipt, want) {
				t.Fatalf("unexpected binding: %+v, %+v", it, it.WorkReceipt)
			}
			seen++
		}
		if seen != 1 {
			t.Fatalf("preserved %d receipts, want one", seen)
		}
	}
}

func TestStringWorkReceiptsRequireAPairedSuccessfulClaudeCall(t *testing.T) {
	t.Parallel()
	const send = `{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","input_id":"input-1","delivery":"delivered","todo_id":"todo-1"}}`
	const plan = `{"persona_work_receipt":{"v":1,"tool":"task_plan","plan_id":"plan-1","todo_ids":["todo-2","todo-3"],"count":3}}`
	const unconfirmed = `{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","delivery":"unconfirmed"}}`
	sendReceipt := &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "peer", InputID: "input-1", Delivery: "delivered", TodoID: "todo-1"}
	cases := []struct {
		name, tool, payload string
		unpaired, failed    bool
		denial              string
		want                *proto.WorkReceipt
	}{
		{name: "send", payload: send, want: sendReceipt},
		{name: "plan", tool: "mcp__persona__task_plan", payload: plan,
			want: &proto.WorkReceipt{V: 1, Tool: "task_plan", PlanID: "plan-1", TodoIDs: []string{"todo-2", "todo-3"}, Count: 3}},
		{name: "unconfirmed", payload: unconfirmed,
			want: &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "peer", Delivery: "unconfirmed"}},
		{name: "failed", payload: send, failed: true},
		{name: "denied", payload: send, denial: "permission-rule"},
		{name: "mcp-error", payload: `{"isError":true,` + send[1:]},
		{name: "foreign-tool", tool: "mcp__example__agent_send", payload: send},
		{name: "missing-call", payload: send, unpaired: true},
		{name: "truncated", payload: send[:len(send)-1]},
		{name: "trailing", payload: send + " extra"},
		{name: "nested-string", payload: fmt.Sprintf("%q", send)},
		{name: "conflicting-delivery", payload: strings.Replace(send, `"delivery":"delivered"`, `"delivery":"unconfirmed","delivery":"delivered"`, 1)},
		{name: "wrong-tool", payload: plan},
		{name: "wrong-version", payload: strings.Replace(send, `"v":1`, `"v":2`, 1)},
		{name: "missing-delivery-id", payload: strings.Replace(send, `"input-1"`, `""`, 1)},
	}
	f := connect(t)
	take(t, f.ctx, f.hello)
	p := f.start(t, "Check the example", nil)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	p.emit(t, `{"type":"system","subtype":"init"}`)
	meta := transcript.Meta{ClaudeReader: Reader{}}
	seq := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := tc.tool
			if tool == "" {
				tool = "mcp__persona__agent_send"
			}
			callID := "call-" + tc.name
			resultID := callID
			if tc.unpaired {
				resultID = "unknown-call"
			}
			encoded, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			use := fmt.Sprintf(`{"type":"assistant","uuid":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":{}}]}}`, "use-"+tc.name, callID, tool)
			result := fmt.Sprintf(`{"type":"user","uuid":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"is_error":%t,"content":%s}]},"toolDenialKind":%q,"toolUseResult":%s}`,
				"result-"+tc.name, resultID, tc.failed, encoded, tc.denial, encoded)
			check := func(source string, it proto.Item) {
				t.Helper()
				if it.Kind != proto.KindToolResult || it.ToolUseID != resultID || it.IsError != tc.failed || !reflect.DeepEqual(it.WorkReceipt, tc.want) {
					t.Fatalf("%s result: %+v, receipt: %+v, want: %+v", source, it, it.WorkReceipt, tc.want)
				}
			}
			transcript.ParseLine(seq+1, []byte(use), &meta)
			saved := transcript.ParseLine(seq+2, []byte(result), &meta)
			seq += 2
			if len(saved) != 1 {
				t.Fatalf("saved result: %+v", saved)
			}
			check("saved", saved[0])
			p.emit(t, use)
			p.emit(t, strings.Replace(result, `"toolUseResult"`, `"tool_use_result"`, 1))
			f.next(t, "session.items", func(raw json.RawMessage) bool {
				var live page
				if err := json.Unmarshal(raw, &live); err != nil {
					t.Fatal(err)
				}
				for _, it := range live.Items {
					if it.Kind == proto.KindToolResult && it.ToolUseID == resultID {
						check("live", it)
						return true
					}
				}
				return false
			})
		})
	}
}
