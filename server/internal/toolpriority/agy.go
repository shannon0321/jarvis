package toolpriority

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// AgyDeclareBytes is what Antigravity is given to declare up front, in bytes of the list the MCP server sends (each
// declaration as AgyDeclaredSize weighs it, the commas and the brackets). It is the one figure for both sides: the
// Manager ranks no more core tools than fit it beside persona_call (AgyCoreBudget), and the MCP server declares
// within it what it is given, deferring behind persona_call, and naming there, a tool that still does not fit.
const AgyDeclareBytes = 18_800

// AgyDeclaredSize is what one declaration weighs in Antigravity's list: the JSON the MCP server sends of it (name,
// description, input schema and its alwaysLoad mark). The MCP server weighs its schema after it projects it for
// Antigravity, which only drops keywords, so the Manager's weight of the same tool is never less.
func AgyDeclaredSize(name, description string, schema any) int {
	body, _ := json.Marshal(map[string]any{"name": name, "description": description, "inputSchema": schema,
		"_meta": map[string]bool{"antigravity/alwaysLoad": true}})
	return len(body)
}

// AgyCoreBudget is the room AgyDeclareBytes leaves the core tools beside the persona_call gateway; each tool takes
// its AgyDeclaredSize and one comma of it.
func AgyCoreBudget() int {
	g := prompts.Tool(prompts.PersonaCall)
	return AgyDeclareBytes - len("[]") - AgyDeclaredSize(g.Name, g.Description, g.InputSchema)
}

// CoreTask: the task tools the main conversation acts through on most turns. Where declared space is short they go
// ahead of every other tool, so they are declared directly and never reached only through persona_call. Like Direct,
// it never grants a tool.
func CoreTask(name string) bool {
	switch name {
	case "todo_get", "todo_list", "task_plan", "task_review", "agent_read", "agent_send":
		return true
	}
	return false
}
