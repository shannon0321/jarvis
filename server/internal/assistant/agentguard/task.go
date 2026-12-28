package agentguard

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// AssignRefusal answers an agent_send that still brings a task.
const AssignRefusal = `agent_send only messages an Agent; nothing was sent. Give it work with task_plan and agent: "<its session_id>" or "<the to-do it did>"`

// AssignsWork reports whether raw, the task that agent_send took before task_plan could name an Agent, holds an
// assignment. Runtimes that fill in every field of a tool's schema send an empty one with a plain message.
func AssignsWork(raw json.RawMessage) bool {
	var value any
	return len(raw) != 0 && (json.Unmarshal(raw, &value) != nil || !isObject(value) && value != nil || says(value))
}

func isObject(value any) bool { _, ok := value.(map[string]any); return ok }

// says reports whether value holds anything but blanks.
func says(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		return slices.ContainsFunc(v, says)
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(v)), says)
	}
	return true
}
