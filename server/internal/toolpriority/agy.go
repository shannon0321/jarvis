// Package toolpriority weighs what a runtime that declares only so much (Antigravity) is given up front.
package toolpriority

import "encoding/json"

// AgyDeclareBytes is what Antigravity is given to declare up front, in bytes of the list the MCP server sends (each
// declaration as AgyDeclaredSize weighs it, the commas and the brackets). The MCP server declares within it what the
// Manager ranks, from the top, deferring behind persona_call, and naming there, a tool that does not fit.
const AgyDeclareBytes = 18_800

// AgyDeclaredSize is what one declaration weighs in Antigravity's list: the JSON the MCP server sends of it (name,
// description, input schema and its alwaysLoad mark).
func AgyDeclaredSize(name, description string, schema any) int {
	body, _ := json.Marshal(map[string]any{"name": name, "description": description, "inputSchema": schema,
		"_meta": map[string]bool{"antigravity/alwaysLoad": true}})
	return len(body)
}
