package codex

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
)

// mcpCall is a running call of an MCP tool.
type mcpCall struct{ server, tool string }

// Codex identifies the tool on the running call, not on the approval.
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
	if !ok {
		return nil, false
	}
	return ManagerToolApproval(call.server, call.tool, method, params)
}

// ManagerToolApproval handles both forms of a Codex approval for a manager-scoped call.
func ManagerToolApproval(server, tool, method string, params CardRequest) (any, bool) {
	if !compat.IsMCPServer(server) || !slices.Contains(assistantwire.ManagerTools, tool) {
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
