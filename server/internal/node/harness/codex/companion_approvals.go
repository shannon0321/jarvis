package codex

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
)

// mcpCall is a running call of an MCP tool.
type mcpCall struct{ server, tool string }

// ownToolApproval answers Codex asking whether one of Persona's own tools of an Agent may run
// (assistantwire.AgentOwnTools): it runs without a card, as on every start of every CLI. Codex asks it as an MCP
// elicitation or, older, as a question, and names no tool in either: the running call does.
func ownToolApproval(s *companionSession, method string, params CardRequest) (any, bool) {
	call, ok := s.mcpRunning[params.ItemID]
	if !ok && params.ServerName != "" {
		for _, c := range s.mcpRunning {
			if c.server == params.ServerName {
				if ok {
					return nil, false // two run: which is asked about is not told
				}
				call, ok = c, true
			}
		}
	}
	if !ok || !compat.IsMCPServer(call.server) || !slices.Contains(assistantwire.AgentOwnTools, call.tool) {
		return nil, false
	}
	switch method {
	case "mcpServer/elicitation/request":
		if params.Meta.Kind == "mcp_tool_call" && compat.IsMCPServer(params.ServerName) {
			return map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}, true
		}
	case "item/tool/requestUserInput":
		if q := params.Questions; len(q) == 1 && strings.HasPrefix(q[0].ID, "mcp_tool_call_approval") {
			for _, o := range q[0].Options {
				if o.Label == "Accept" {
					return map[string]any{"answers": map[string]any{q[0].ID: map[string]any{"answers": []string{o.Label}}}}, true
				}
			}
		}
	}
	return nil, false
}
