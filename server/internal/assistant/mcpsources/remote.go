package mcpsources

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The Manager owns trust and approval. A stored machine ID cannot follow an alias
// to a different computer after approval.
func (d *Domain) nodeTarget(ctx context.Context, def definition) error {
	capability := nodeproto.MCPSourceBroker
	switch {
	case def.isAndroid():
		capability = nodeproto.AndroidMCP
		if d.deps.Trust == nil || d.deps.Trust(ctx, def.MachineID) != nil {
			return i18n.Err("assistant-mcp_sources.node_unavailable")
		}
	case def.Transport == streamableHTTP:
		capability = nodeproto.MCPSourceLoopbackHTTP
	}
	if d.deps.Canonical(def.MachineID) != def.MachineID || !d.deps.Announced(def.MachineID, capability) {
		return i18n.Err("assistant-mcp_sources.node_unavailable")
	}
	if !def.WorkComputers && d.deps.Work(def.MachineID) {
		return i18n.Err("assistant-mcp_sources.node_work")
	}
	return nil
}

func (d *Domain) inspectScript(ctx context.Context, def definition) (mcpscript.Inspection, error) {
	var info mcpscript.Inspection
	var err error
	if def.MachineID == "" {
		info, err = mcpscript.Inspect(def.Script)
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err = d.deps.NodeCall(ctx, def.MachineID, nodeproto.MCPSourceDiscover, proto.MCPSourceDiscoverRequest{
			Inspect: def.Script,
		}, &info)
	}
	if err != nil {
		return info, i18n.Err("assistant-mcp_sources.script_invalid")
	}
	return info, nil
}

type nodeClient struct {
	d      *Domain
	def    definition
	key    proto.MCPSourceKey
	closed atomic.Bool
}

func (d *Domain) connectNode(ctx context.Context, def definition, launch Launch) (sourceClient, []mcpclient.Tool, error) {
	c := &nodeClient{d: d, def: def, key: proto.MCPSourceKey{SourceID: def.ID, Generation: d.deps.Random()}}
	var tools []mcpclient.Tool
	err := d.deps.NodeCall(ctx, def.MachineID, nodeproto.MCPSourceDiscover, proto.MCPSourceDiscoverRequest{
		MCPSourceKey: c.key, Launch: &launch, DeadlineMS: remaining(ctx), IdleTimeoutMS: int64(def.IdleTimeoutSec) * 1000,
	}, &tools)
	if err != nil {
		_ = c.Close()
		if nodeCode(err) == nodeproto.CodeMCPSourceModified {
			return nil, nil, i18n.Err("assistant-mcp_sources.script_modified")
		}
		return nil, nil, err
	}
	return c, tools, nil
}

func (c *nodeClient) ListTools(ctx context.Context) ([]mcpclient.Tool, error) {
	if err := c.d.nodeTarget(ctx, c.def); err != nil {
		return nil, err
	}
	var tools []mcpclient.Tool
	err := c.d.deps.NodeCall(ctx, c.def.MachineID, nodeproto.MCPSourceDiscover, proto.MCPSourceDiscoverRequest{
		MCPSourceKey: c.key, DeadlineMS: remaining(ctx),
	}, &tools)
	return tools, err
}

func (c *nodeClient) CallTool(ctx context.Context, tool string, args json.RawMessage, _ func(mcpclient.Progress)) (mcpclient.ToolResult, error) {
	var result mcpclient.ToolResult
	if err := c.d.nodeTarget(ctx, c.def); err != nil {
		return result, err
	}
	id := c.d.deps.Random()
	req := proto.MCPSourceCallRequest{MCPSourceKey: c.key, CallID: id, Tool: tool, Args: args, DeadlineMS: remaining(ctx)}
	err := c.d.deps.NodeCall(ctx, c.def.MachineID, nodeproto.MCPSourceCall, req, &result)
	if err == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		c.control(nodeproto.MCPSourceCall, proto.MCPSourceCallRequest{MCPSourceKey: c.key, CallID: id, Cancel: true})
	}
	switch nodeCode(err) {
	case nodeproto.CodeMCPSourceSchema:
		return result, &mcpclient.RPCError{Code: -32602}
	case nodeproto.CodeMCPSourceClosed:
		return result, mcpclient.ErrClosed
	case nodeproto.CodeMCPSourceAmbiguous, "":
		return result, mcpclient.ErrAmbiguousOutcome
	default:
		return result, err
	}
}

func (c *nodeClient) Closed() bool { return c.closed.Load() }

func (c *nodeClient) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		return c.control(nodeproto.MCPSourceStop, c.key)
	}
	return nil
}

func (c *nodeClient) control(method string, params any) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return c.d.deps.NodeCall(ctx, c.def.MachineID, method, params, nil)
}

func nodeCode(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func remaining(ctx context.Context) int64 {
	end, _ := ctx.Deadline()
	return max(1, time.Until(end).Milliseconds())
}
