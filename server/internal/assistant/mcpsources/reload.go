package mcpsources

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
)

var ErrReloadInactive = errors.New("no approved MCP source with this ID")

// Reload replaces an idle connection at its approved revision and publishes its newly discovered tools.
func (d *Domain) Reload(ctx context.Context, id string) (assistantwire.MCPSourceReloadResult, error) {
	var out assistantwire.MCPSourceReloadResult
	st := d.deps.Store()
	if st == nil {
		return out, i18n.Err("assistant-mcp_sources.store")
	}
	b, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, id)
	if err != nil {
		return out, err
	}
	if !b.Approved() {
		return out, ErrReloadInactive
	}
	if b.Paused {
		return out, i18n.Err("assistant-mcp_sources.paused")
	}
	def, err := sourceFrom(b)
	if err != nil {
		return out, err
	}
	s := d.state(id)
	if s == nil {
		return out, mcpclient.ErrClosed
	}
	s.mu.Lock()
	if s.retired >= b.Revision || s.revision > b.Revision || s.users != 0 || s.opening != nil || s.pausing {
		s.mu.Unlock()
		return out, i18n.Err("assistant-mcp_sources.busy")
	}
	// Configuration retirement permanently fences a revision. A reload only replaces its connection.
	a := &attempt{done: make(chan struct{})}
	old := s.conn
	s.conn, s.opening, s.revision = nil, a, b.Revision
	if s.idle != nil {
		s.idle.Stop()
	}
	s.mu.Unlock()
	if old != nil {
		_ = old.client.Close()
	}

	deadline, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	c, err := d.connect(deadline, def, b)
	var tools []declaredTool
	if err == nil {
		tools = *c.catalog.Load()
		err = publishReload(deadline, st, b, tools)
	}
	s.mu.Lock()
	if err == nil && s.retired >= b.Revision {
		err = managerstore.ErrBrickChanged
	}
	if err == nil {
		s.conn, s.failures, s.retryAt = c, nil, time.Time{}
		if s.users == 0 {
			s.armIdle(time.Duration(def.IdleTimeoutSec) * time.Second)
		}
	}
	a.err, s.opening = err, nil
	close(a.done)
	s.mu.Unlock()
	if err != nil {
		if c != nil {
			_ = c.client.Close()
		}
		return out, err
	}
	d.deps.Changed()
	out = assistantwire.MCPSourceReloadResult{ID: id, Tools: make([]string, 0, len(tools))}
	for _, tool := range tools {
		out.Tools = append(out.Tools, tool.Name)
	}
	return out, nil
}

func publishReload(ctx context.Context, st Store, b managerstore.ExtensionBrick, tools []declaredTool) error {
	body := jsonString(tools)
	changed, err := st.PublishExtensionSourceCatalog(ctx, b.ID, b.Revision, body)
	if err != nil || changed {
		return err
	}
	// False also means an intervening pause or edit prevented publication.
	current, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, b.ID)
	if err != nil {
		return err
	}
	if !current.Approved() || current.Paused || current.Revision != b.Revision || current.ToolCatalog != body {
		return managerstore.ErrBrickChanged
	}
	return nil
}
