package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// prepareSupervisorTools observes the thread's MCP connection after the Manager
// has bound its supervisor profile. Launcher-level MCP configuration alone
// cannot attest to the catalog that this thread actually received.
func (r *Runtime) prepareSupervisorTools(ctx context.Context, request assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error) {
	var out assistantwire.PrepareToolsResult
	r.mu.Lock()
	s := r.sessions[request.SessionID]
	r.mu.Unlock()
	if s == nil {
		return out, errors.New("managed session does not exist")
	}
	s.op.Lock()
	defer s.op.Unlock()
	r.mu.Lock()
	app, row := s.process, s.row
	r.mu.Unlock()
	if app == nil || row.Status == proto.StatusOffline || row.Archived {
		return out, errors.New("the app-server session is not running")
	}
	var status struct {
		Data []struct {
			Name  string                     `json:"name"`
			Tools map[string]json.RawMessage `json:"tools"`
		} `json:"data"`
	}
	if err := app.wire.Call(ctx, "mcpServerStatus/list", map[string]string{
		"threadId": row.SourceThreadID, "serverName": "persona", "detail": "toolsAndAuthOnly",
	}, &status); err != nil {
		return out, err
	}
	for _, server := range status.Data {
		if server.Name == "persona" && server.Tools["task_review"] != nil {
			return assistantwire.PrepareToolsResult{Reachable: "mcp", Model: row.Model, Effort: row.Effort}, nil
		}
	}
	return out, errors.New("the app-server thread does not expose Persona supervisor tools")
}
