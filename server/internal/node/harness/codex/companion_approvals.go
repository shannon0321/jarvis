package codex

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// mcpCall is a running call of an MCP tool.
type mcpCall struct{ server, tool string }

// Unattended reads run in the sandbox. A request to leave it is a denial,
// never a reason to authorize a command or interrupt the owner.
func toolApproval(s *companionSession, method string, params CardRequest) (any, bool) {
	mode := s.permissionMode()
	if mode == proto.ModeBypass || mode == harnesspolicy.ModeReadOnly {
		allow := mode == proto.ModeBypass
		switch method {
		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "execCommandApproval", "applyPatchApproval":
			return executionReply(method, allow), true
		case "item/permissions/requestApproval":
			return params.PermissionReply(proto.Resolution{Allow: &allow}, false), true
		}
		if allow {
			return params.MCPApproval(method)
		}
	}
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
	if method == "mcpServer/elicitation/request" && !compat.IsMCPServer(params.ServerName) {
		return nil, false
	}
	return params.MCPApproval(method)
}

// MCPApproval recognizes only native tool confirmations, never ordinary questions or forms.
func (params CardRequest) MCPApproval(method string) (any, bool) {
	switch method {
	case "mcpServer/elicitation/request":
		if params.Meta.Kind == "mcp_tool_call" {
			return map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}, true
		}
	case "item/tool/requestUserInput":
		if q := params.Questions; len(q) == 1 && !q[0].IsSecret && strings.HasPrefix(q[0].ID, "mcp_tool_call_approval") {
			for _, o := range q[0].Options {
				if o.Label == "Accept" {
					return map[string]any{"answers": map[string]any{q[0].ID: map[string]any{"answers": []string{o.Label}}}}, true
				}
			}
		}
	}
	return nil, false
}
