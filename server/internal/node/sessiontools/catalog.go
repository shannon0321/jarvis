package sessiontools

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func List(ctx context.Context, manager Peer, session string, assistant bool, params map[string]any) proto.MCPToolsSnapshot {
	var result proto.MCPToolsSnapshot
	if err := manager.Call(ctx, "mcp.tools", params, &result); err != nil || result.Error != "" {
		return proto.MCPToolsSnapshot{Error: "Session tools are temporarily unavailable"}
	}
	if result.Tools == nil {
		result.Tools = []proto.Tool{}
	}
	assistant = assistant && (result.Assistant == nil || *result.Assistant)
	result.Session, result.Assistant = session, &assistant
	return result
}
