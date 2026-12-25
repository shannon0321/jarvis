package claude

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func (c *connection) prepareSupervisorTools(ctx context.Context, req assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error) {
	var out assistantwire.PrepareToolsResult
	c.mu.Lock()
	s := c.sessions[req.SessionID]
	c.mu.Unlock()
	if s == nil {
		return out, refuse("not_found")
	}
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	w, row := s.worker, s.row
	s.mu.Unlock()
	if w == nil || row.Archived {
		return out, refuse("not_found")
	}
	if _, err := w.control(ctx, startupTimeout, map[string]any{"subtype": "initialize"}); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ControlTimeout)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := w.control(ctx, c.cfg.ControlTimeout, map[string]any{"subtype": "mcp_status"})
		if err != nil {
			return out, err
		}
		var status struct {
			Servers []struct{ Name, Status string } `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &status); err != nil {
			return out, err
		}
		for _, server := range status.Servers {
			if server.Name == "persona" && server.Status == "connected" {
				return assistantwire.PrepareToolsResult{Reachable: "mcp", Model: row.Model, Effort: row.Effort}, nil
			}
		}
		select {
		case <-ctx.Done():
			return out, errors.New("Claude Code did not connect its Persona MCP server")
		case <-tick.C:
		}
	}
}
