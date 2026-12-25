package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prefixobs"
)

type toolsListedKey struct{}

type toolSnapshot struct {
	Tools       []declaration
	Progressive bool
	Ordered     bool // the Manager ranked the tools or said how each is disclosed (agyDeclarations)
	Revision    string
	Session     string
	Disabled    []string // tools the owner's tool policy keeps from this conversation
}

func toolsChanged() notification {
	return notification{JSONRPC: "2.0", Method: "notifications/tools/list_changed", Params: map[string]any{}}
}

// Ignore ordering and ranks, but not schema/description/visibility changes.
// A task update or a rank change that did not change this Agent's capabilities must
// not refresh the client's model context.
func (s toolSnapshot) fingerprint() string {
	items := make([]string, 0, len(s.Tools))
	for _, tool := range s.Tools {
		b, _ := json.Marshal(tool)
		item := string(b)
		if tool.deferred {
			item = "discover:" + item
		}
		items = append(items, item)
	}
	slices.Sort(items)
	return strings.Join(items, "\n")
}

// A single long poll per MCP process waits on task-link changes, with a heartbeat
// for late pane identity. Errors retain the last list and retry with bounded
// backoff, so a hub/node restart cannot permanently remove the leader's tools.
func (c *progressiveCatalog) watchTools(ctx context.Context, snapshot toolSnapshot, send func(notification)) {
	_, agy := ctx.Value(agyGatewayKey{}).(func() (string, error))
	backoff := time.Second
	for ctx.Err() == nil {
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		next, err := listToolsOnce(callCtx, snapshot)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil || next.Revision == "" {
			// A temporary rollback can remove watch support. Keep the last cursor
			// and retry slowly so a later upgrade does not strand this session.
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(2*backoff, 30*time.Second)
			continue
		}
		if c.changed(snapshot, next, agy) {
			send(toolsChanged())
		}
		snapshot, backoff = next, time.Second
	}
}

// observe uses the list that was sent. A concurrent load may already have changed selection.
func (s toolSnapshot) observe(observer *prefixobs.Recorder, visible []declaration) {
	wire, err := json.Marshal(visible)
	if err == nil {
		observer.Catalog(s.fingerprint(), wire)
	}
}

// changed compares actual ordered wire declarations under a single selection
// snapshot. Revoked names leave this connection even when no notification is due.
func (c *progressiveCatalog) changed(before, after toolSnapshot, agy bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, _ := c.project(before, agy)
	for name := range c.selected {
		if before.Session != after.Session || findTool(after, name) == nil {
			delete(c.selected, name)
		}
	}
	b, _ := c.project(after, agy)
	left, err := json.Marshal(a)
	right, e := json.Marshal(b)
	return err != nil || e != nil || !bytes.Equal(left, right)
}
