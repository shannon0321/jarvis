package hookengine

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

func NativeEvent(name, notification string) hookwire.Event {
	switch name {
	case "SessionStart":
		return hookwire.SessionStart
	case "UserPromptSubmit":
		return hookwire.UserInputSubmit
	case "TurnStart":
		return hookwire.TurnStart
	case "PreToolUse":
		return hookwire.PreToolCall
	case "PostToolUse", "PostToolUseFailure":
		return hookwire.PostToolCall
	case "PermissionRequest", "Elicitation":
		return hookwire.InteractionRequested
	case "Stop":
		return hookwire.TurnEnd
	case "SessionIdle":
		return hookwire.SessionIdle
	case "Notification":
		if notification == "idle_prompt" {
			return hookwire.SessionIdle
		}
	}
	return ""
}

func Tool(name, id string, input, output json.RawMessage) hookwire.ToolPayload {
	tool := hookwire.ToolPayload{ToolName: name, RawToolName: name, ToolUseID: id, ToolInput: input, ToolResult: output}
	switch strings.ToLower(name) {
	case "bash", "execute", "exec_command", "run_command":
		tool.ToolName, tool.ToolKind = "Bash", "execute"
	case "read", "read_file", "grep", "glob", "ls":
		tool.ToolKind = "read"
	case "write", "write_file":
		tool.ToolKind = "write"
	case "edit", "multiedit", "notebookedit", "apply_patch":
		tool.ToolKind = "edit"
	}
	return tool
}

func ValidToolTransform(tool hookwire.ToolPayload, raw json.RawMessage) bool {
	var updated hookwire.ToolPayload
	if json.Unmarshal(raw, &updated) != nil || updated.ToolName != tool.ToolName || updated.RawToolName != tool.RawToolName ||
		updated.ToolKind != tool.ToolKind || updated.ToolUseID != tool.ToolUseID || updated.TurnID != tool.TurnID ||
		!bytes.Equal(updated.ToolResult, tool.ToolResult) {
		return false
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(updated.ToolInput, &input) != nil || input == nil {
		return false
	}
	if tool.ToolName == "Bash" {
		var command string
		return json.Unmarshal(input["command"], &command) == nil && command != ""
	}
	return true
}

func UpdatedToolInput(result eval.Result) json.RawMessage {
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(result.TransformPayload, &tool)
	return tool.ToolInput
}

func NativeUpdatedInput(out any) json.RawMessage {
	top, _ := out.(map[string]any)
	specific, _ := top["hookSpecificOutput"].(map[string]any)
	input, _ := specific["updatedInput"].(json.RawMessage)
	return input
}

func NativeBlock(name, reason string) any {
	switch name {
	case "PreToolUse":
		return map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": name, "permissionDecision": "deny", "permissionDecisionReason": reason,
		}}
	case "PermissionRequest":
		return map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": name, "decision": map[string]any{"behavior": "deny", "message": reason},
		}}
	case "Elicitation":
		return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": name, "action": "decline"}}
	default:
		return map[string]any{"decision": "block", "reason": reason}
	}
}

func NativeOutput(name string, result eval.Result) any {
	if result.Action == hookwire.Deny || result.Action == hookwire.ContinueTurn {
		return NativeBlock(name, result.Reason)
	}
	out := map[string]any{}
	hook := map[string]any{}
	if name == "PreToolUse" {
		if input := UpdatedToolInput(result); input != nil {
			hook["updatedInput"] = input
		}
	}
	var text []string
	for _, item := range result.InjectContext {
		if item.Text != "" {
			text = append(text, item.Text)
		}
	}
	if len(text) != 0 {
		hook["additionalContext"] = strings.Join(text, "\n\n")
	}
	var messages []string
	for _, item := range result.EmitMessages {
		if item.Summary != "" {
			messages = append(messages, item.Summary)
		}
	}
	if len(messages) != 0 {
		out["systemMessage"] = strings.Join(messages, "\n")
	}
	if len(hook) != 0 {
		hook["hookEventName"], out["hookSpecificOutput"] = name, hook
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MergeNative keeps the harness adapter's existing permission decision and adds hook output.
func MergeNative(native, lifecycle any) any {
	if native == nil {
		return lifecycle
	}
	extra, ok := lifecycle.(map[string]any)
	if !ok {
		return native
	}
	if base, ok := native.(map[string]any); ok {
		mergeNativeMap(base, extra)
	}
	return native
}

func mergeNativeMap(base, extra map[string]any) {
	for key, value := range extra {
		if _, exists := base[key]; !exists {
			base[key] = value
		} else if a, ok := base[key].(map[string]any); ok {
			if b, ok := value.(map[string]any); ok {
				mergeNativeMap(a, b)
			}
		} else if key == "additionalContext" || key == "systemMessage" {
			base[key] = base[key].(string) + "\n\n" + value.(string)
		}
	}
}
