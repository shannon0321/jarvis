package transcript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type RolloutToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

type rolloutToolRecord struct {
	Type      string          `json:"type"`
	ID        string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	IsError   bool            `json:"is_error"`
}

func (r rolloutToolRecord) callInput() json.RawMessage {
	input := r.Arguments
	if r.Type == "custom_tool_call" {
		input = r.Input
	}
	if len(input) > 0 && input[0] == '"' {
		var text string
		if json.Unmarshal(input, &text) == nil && json.Valid([]byte(text)) {
			return json.RawMessage(text)
		}
	}
	return input
}

// decodeRolloutCall accepts the structured arguments that can supply display
// details missing from completed items.
func (r rolloutToolRecord) decodeRolloutCall(input json.RawMessage) (RolloutToolCall, bool) {
	input = bytes.TrimSpace(input)
	if r.Type != "function_call" || r.ID == "" || len(input) == 0 || input[0] != '{' {
		return RolloutToolCall{}, false
	}
	return RolloutToolCall{ID: r.ID, Name: r.Name, Input: input}, true
}

// projectPlan converts a native update_plan checklist to the legacy TodoWrite fields.
func projectPlan(call RolloutToolCall) (RolloutToolCall, bool) {
	var native struct {
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
	}
	if err := json.Unmarshal(call.Input, &native); err != nil || native.Plan == nil {
		return RolloutToolCall{}, false
	}
	type todo struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	}
	todos := make([]todo, 0, len(native.Plan))
	for _, step := range native.Plan {
		status := step.Status
		if status == "inProgress" {
			status = "in_progress"
		}
		todos = append(todos, todo{Content: step.Step, Status: status})
	}
	call.Name = "TodoWrite"
	call.Input, _ = json.Marshal(struct {
		Todos []todo `json:"todos"`
	}{Todos: todos})
	return call, true
}

func parseRolloutResponse(seq int, line codexLine, meta *Meta) []proto.Item {
	if !bytes.Contains(line.Payload, []byte(`"function_call"`)) &&
		!(len(meta.rolloutCalls) > 0 && bytes.Contains(line.Payload, []byte(`"function_call_output"`))) &&
		!(meta.toolLoop != nil && (bytes.Contains(line.Payload, []byte(`"function_call_output"`)) ||
			bytes.Contains(line.Payload, []byte(`"custom_tool_call"`)) || bytes.Contains(line.Payload, []byte(`"custom_tool_call_output"`)))) {
		return nil
	}
	var record rolloutToolRecord
	if json.Unmarshal(line.Payload, &record) != nil {
		return nil
	}
	switch record.Type {
	case "function_call", "custom_tool_call":
		input := record.callInput()
		meta.observeToolLoop(&proto.Item{Kind: proto.KindToolUse, TS: line.Timestamp, ToolUseID: record.ID, ToolName: record.Name}, input)
		if call, ok := record.decodeRolloutCall(input); ok {
			if call.Name == "update_plan" {
				call, ok = projectPlan(call)
			} else {
				ok = call.Name == "spawn_agent" ||
					turnmodel.CollaborationCall(&proto.Item{ToolName: call.Name, ToolInput: call.Input}) != nil
			}
			if ok {
				if meta.rolloutCalls == nil {
					meta.rolloutCalls = make(map[string]RolloutToolCall)
				}
				meta.rolloutCalls[call.ID] = call
			}
		}
		return nil
	case "function_call_output", "custom_tool_call_output":
		// The response pair has the full payload and both times. The display
		// completion may describe the same call, so never count it again.
		meta.observeToolLoop(&proto.Item{Kind: proto.KindToolResult, TS: line.Timestamp, ToolUseID: record.ID, IsError: record.IsError}, record.Output)
	default:
		return nil
	}
	if record.Type != "function_call_output" {
		return nil
	}
	call, ok := meta.rolloutCalls[record.ID]
	if !ok {
		return nil
	}
	if call.Name == "spawn_agent" {
		delete(meta.rolloutCalls, record.ID)
		return codexSpawnReceipt(seq, line, meta, call, record)
	}
	// Checklist and Persona MCP responses may have no display record in a saved rollout.
	collaboration := turnmodel.CollaborationCall(&proto.Item{ToolName: call.Name, ToolInput: call.Input}) != nil
	if (!planTools[call.Name] && !collaboration) || meta.codexSeen[record.ID] {
		return nil
	}
	var output string
	if len(record.Output) != 0 && json.Unmarshal(record.Output, &output) != nil {
		if !collaboration {
			return nil
		}
		output = string(record.Output)
	}
	delete(meta.rolloutCalls, record.ID)
	mk := func(index int, id, role, kind string) proto.Item {
		return proto.Item{ID: fmt.Sprintf("%s#%d", id, index), Seq: seq, TS: line.Timestamp, Role: role, Kind: kind}
	}
	items := codexTool(meta, mk, record.ID, call.Name, call.Input, output, record.IsError)
	meta.codexSeenAdd(record.ID)
	if !record.IsError {
		meta.rememberCodexWorkDisplay(record.ID, turnmodel.WorkReceiptTool(call.Name, call.Input), seq)
	}
	meta.codexWorked(items)
	for _, item := range items {
		meta.observeActivity(item)
	}
	return meta.codexModel(items)
}

type codexSpawnInput struct {
	TaskName  string `json:"task_name,omitempty"`
	Message   string `json:"message,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
}

var codexFernetToken = lazyre.New("^gAAAAAB[A-Za-z0-9_-]{73,}={0,2}$")

// Codex may export the encrypted transport token in place of a task's words.
func codexTaskText(text string) string {
	if codexFernetToken.MatchString(strings.TrimSpace(text)) {
		return ""
	}
	return text
}

func spawnInput(raw json.RawMessage) (in codexSpawnInput) {
	_ = json.Unmarshal(raw, &in)
	in.TaskName = codexAgentTaskName(in.TaskName)
	in.Message = codexTaskText(in.Message)
	in.Nickname = codexTaskText(in.Nickname)
	return in
}

// A current rollout pairs the function input with a native started activity by
// task_name. Older rollouts identify the thread directly in the launch receipt.
func codexSpawnReceipt(seq int, line codexLine, meta *Meta, call RolloutToolCall, record rolloutToolRecord) []proto.Item {
	var receipt struct {
		AgentID  string `json:"agent_id"`
		ThreadID string `json:"agent_thread_id"`
		Nickname string `json:"nickname"`
		TaskName string `json:"task_name"`
	}
	raw := record.Output
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	if record.IsError || json.Unmarshal(raw, &receipt) != nil {
		return nil
	}
	thread := strings.TrimSpace(receipt.AgentID)
	if thread == "" {
		thread = strings.TrimSpace(receipt.ThreadID)
	}
	if thread == "" || meta.codexSeen["spawn:"+thread] {
		return nil
	}
	input := spawnInput(call.Input)
	if input.TaskName == "" {
		input.TaskName = codexAgentTaskName(receipt.TaskName)
	}
	if input.Nickname == "" {
		input.Nickname = codexTaskText(receipt.Nickname)
	}
	mk := func(index int, id, role, kind string) proto.Item {
		return proto.Item{ID: fmt.Sprintf("%s#%d", id, index), Seq: seq, TS: line.Timestamp, Role: role, Kind: kind}
	}
	items := codexSubagentCall(meta, mk, &codexItem{ID: call.ID, AgentThreadID: thread, Kind: "started"}, input)
	meta.codexWorked(items)
	return meta.codexModel(items)
}
