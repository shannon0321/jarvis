package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestStringWorkReceiptClaudeWindowCanFindItsNativeParent(t *testing.T) {
	t.Parallel()
	const call = `{"type":"assistant","uuid":"work-parent","message":{"role":"assistant","content":[{"type":"tool_use","id":"native-plan","name":"mcp__persona__task_plan","input":{}}]}}`
	const result = `{"type":"user","uuid":"result","parentUuid":"work-parent","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"native-plan","content":"Plan recorded"}]},"toolUseResult":"{\"persona_work_receipt\":{\"v\":1,\"tool\":\"task_plan\",\"plan_id\":\"plan-1\",\"todo_ids\":[\"todo-1\"],\"count\":2}}"}`
	want := &proto.WorkReceipt{V: 1, Tool: "task_plan", PlanID: "plan-1", TodoIDs: []string{"todo-1"}, Count: 2}
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	prefix := call + "\n" + strings.Repeat("{\"type\":\"tools-used\"}\n", 100)
	if err := os.WriteFile(path, []byte(prefix), 0600); err != nil {
		t.Fatal(err)
	}
	f := NewParsedFile(path, Sources{WindowBytes: 512})
	if _, err := f.Refresh(); err != nil || f.base < 1 {
		t.Fatalf("open prefix with a cold window: base=%d err=%v", f.base, err)
	}
	spoof := strings.NewReplacer(`"uuid":"result"`, `"uuid":"wrong-result"`, `"tool_use_id":"native-plan"`, `"tool_use_id":"different-call"`).Replace(result)
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = handle.WriteString(result + "\n" + spoof + "\n")
	if closeErr := handle.Close(); err != nil || closeErr != nil {
		t.Fatalf("append: %v, close: %v", err, closeErr)
	}
	for _, reader := range []*File{f, NewParsedFile(path, Sources{WindowBytes: 512})} {
		got, err := reader.Refresh()
		if err != nil || reader.base < 1 || len(got) != 2 || got[0].ToolUseID != "native-plan" || !reflect.DeepEqual(got[0].WorkReceipt, want) || got[1].WorkReceipt != nil {
			t.Fatalf("receipt across window: base=%d, items=%+v, err=%v", reader.base, got, err)
		}
	}
}

func TestClaudeStringWithoutWorkReceiptDoesNotLookUpItsParent(t *testing.T) {
	t.Parallel()
	const call = `{"type":"assistant","uuid":"query","message":{"role":"assistant","content":[{"type":"tool_use","id":"native-query","name":"mcp__example__lookup","input":{}}]}}`
	const result = `{"type":"user","uuid":"result","parentUuid":"query","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"native-query","content":"Query complete"}]},"toolUseResult":`
	for name, payload := range map[string]string{
		"text":       "Query complete",
		"json":       `{"results":["example"]}`,
		"truncated":  `{"persona_work_receipt":{"v":1,"tool":"task_plan"`,
		"wrong type": `{"persona_work_receipt":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			lookups := 0
			meta := Meta{claudeReceiptParent: func(_, _ string) string {
				lookups++
				return ""
			}}
			ParseLine(1, []byte(call), &meta)
			encoded, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			items := ParseLine(2, []byte(result+string(encoded)+"}"), &meta)
			if len(items) != 1 || items[0].Kind != proto.KindToolResult || items[0].ToolUseID != "native-query" || items[0].WorkReceipt != nil {
				t.Fatalf("unexpected result: %+v", items)
			}
			if lookups != 0 {
				t.Fatalf("parent lookups = %d, want 0", lookups)
			}
		})
	}
}

// A refused call's error result keeps its refusal code where the runtime records the result's object; Claude Code's
// record of an error is its text, which carries none.
func TestRefusalReceiptOnErrorResults(t *testing.T) {
	t.Parallel()
	const refusal = `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","error_code":"leader_busy"}}}`
	const use = `{"type":"assistant","uuid":"use","message":{"role":"assistant","content":[{"type":"tool_use","id":"native-send","name":"mcp__persona__agent_send","input":{"session_id":"peer","text":"Review"}}]}}`
	const failed = `{"type":"user","uuid":"result","parentUuid":"use","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"native-send","is_error":true,"content":"the current leader is still running"}]},"toolUseResult":`
	want := proto.WorkReceipt{V: 1, Tool: "agent_send", ErrorCode: proto.WorkErrorLeaderBusy}
	for record, code := range map[string]string{refusal: want.ErrorCode, `"Error: the current leader is still running"`: ""} {
		var meta Meta
		var items []proto.Item
		for i, line := range []string{use, failed + record + "}"} {
			items = append(items, ParseLine(i+1, []byte(line), &meta)...)
		}
		result := items[len(items)-1]
		if got := result.WorkReceipt; result.Kind != proto.KindToolResult || !result.IsError || code == "" && got != nil || code != "" && !reflect.DeepEqual(got, &want) {
			t.Fatalf("claude %s: %+v, receipt %+v", record, result, got)
		}
	}
	codex := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"native-call","server":"persona","tool":"agent_send","arguments":{"session_id":"peer","text":"Review"},"status":"failed","result":{"isError":true,"content":[{"type":"text","text":"the current leader is still running"}],` + refusal[1:len(refusal)-1] + `}}}}`
	var meta Meta
	items := ParseLine(1, []byte(codex), &meta)
	if len(items) != 2 || !reflect.DeepEqual(items[1].WorkReceipt, &want) || !items[1].IsError || items[1].Outcome == nil || items[1].Outcome.Status == proto.OutcomeOK {
		t.Fatalf("codex refusal: %+v, receipt %+v", items, items[len(items)-1].WorkReceipt)
	}
}

func TestWorkReceiptReplacesAnEarlierCodexDisplay(t *testing.T) {
	t.Parallel()
	const use = `{"type":"response_item","payload":{"type":"function_call","call_id":"native-call","name":"mcp__persona__agent_send","arguments":"{\"session_id\":\"peer\",\"text\":\"Review\"}"}}`
	const display = `{"type":"response_item","payload":{"type":"function_call_output","call_id":"native-call","output":"Sent"}}`
	const completion = `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"native-call","server":"persona","tool":"agent_send","arguments":{"session_id":"peer","text":"Review"},"status":"completed","result":{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"peer","input_id":"input-1","delivery":"accepted"}}}}}}`
	decode := func(lines ...string) []CodexRecord {
		t.Helper()
		var records []CodexRecord
		for _, line := range lines {
			var record CodexRecord
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
			records = append(records, record)
		}
		return records
	}
	for _, indexed := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		write := func(lines ...string) {
			t.Helper()
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
			if closeErr := f.Close(); err != nil || closeErr != nil {
				t.Fatalf("append: %v, close: %v", err, closeErr)
			}
		}
		var f *File
		var advanced bool
		if indexed {
			f = NewIndexedFile("fixture:work-receipt", IndexedSource{
				Revision: func() string {
					if advanced {
						return "complete"
					}
					return "display"
				},
				Read: func() ([]CodexRecord, error) {
					if advanced {
						return decode(use, display, completion, completion), nil
					}
					return decode(use, display), nil
				},
			}, Sources{Agent: "codex"})
		} else {
			f = NewParsedFile(path, Sources{Agent: "codex"})
			write(use, display)
		}
		before, err := f.Refresh()
		if err != nil || len(before) != 2 || before[1].WorkReceipt != nil {
			t.Fatalf("display: %+v, %v", before, err)
		}
		advanced = true
		if !indexed {
			write(completion, completion)
		}
		fresh, err := f.Refresh()
		page, _, _ := f.Page(0, 10)
		catchup, _, _ := f.After(2, 10)
		if err != nil || len(fresh) != 1 || len(page) != 2 || len(catchup) != 1 || page[0].Kind != proto.KindToolUse {
			t.Fatalf("indexed=%t: delta=%+v, page=%+v, catchup=%+v, err=%v", indexed, fresh, page, catchup, err)
		}
		for _, result := range []proto.Item{fresh[0], page[1], catchup[0]} {
			if result.ID != before[1].ID || result.ToolUseID != page[0].ToolUseID || result.Seq != 3 || result.WorkReceipt == nil || result.WorkReceipt.InputID != "input-1" {
				t.Fatalf("upgraded result: %+v, receipt=%+v", result, result.WorkReceipt)
			}
		}
	}
}
