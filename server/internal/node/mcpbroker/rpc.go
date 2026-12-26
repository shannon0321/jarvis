package mcpbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const Capability = nodeproto.MCPSourceBroker

var sourceID = lazyre.New(`^[a-z][a-z0-9]{0,15}$`)

func Methods() []string {
	return []string{nodeproto.MCPSourceDiscover, nodeproto.MCPSourceCall, nodeproto.MCPSourceStop}
}

// Handle is registered only on the Node's Manager RPC table.
func (d *Domain) Handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	invalid := brokerError("invalid_params")
	if len(raw) > 2<<20 {
		return nil, invalid
	}
	switch method {
	case nodeproto.MCPSourceDiscover:
		var in proto.MCPSourceDiscoverRequest
		if json.Unmarshal(raw, &in) != nil {
			return nil, invalid
		}
		if in.Inspect != "" && in.Launch == nil && filepath.IsAbs(in.Inspect) {
			info, err := mcpscript.Inspect(in.Inspect)
			if err != nil {
				return nil, brokerError("mcp_source_script_invalid")
			}
			return info, nil
		}
		if !validKey(in.MCPSourceKey) || !validDeadline(in.DeadlineMS) || !d.validLaunch(in) {
			return nil, invalid
		}
		if in.Launch != nil && in.Launch.URL != "" {
			if _, err := mcpclient.ParseHTTPEndpoint(in.Launch.URL, true); err != nil {
				return nil, invalid
			}
		}
		ctx, cancel := deadline(ctx, in.DeadlineMS)
		defer cancel()
		s, err := d.open(ctx, in)
		if err != nil {
			return nil, err
		}
		defer d.release(s)
		if err := s.wait(ctx); err != nil {
			return nil, err
		}
		tools, err := s.client.ListTools(ctx)
		if err != nil {
			return nil, discoveryError("mcp_source_catalog_failed", err)
		}
		return tools, nil
	case nodeproto.MCPSourceCall:
		var in proto.MCPSourceCallRequest
		if json.Unmarshal(raw, &in) != nil || !validKey(in.MCPSourceKey) || in.CallID == "" || len(in.CallID) > 64 {
			return nil, invalid
		}
		if in.Cancel {
			d.cancelCall(in)
			return struct{}{}, nil
		}
		args := bytes.TrimSpace(in.Args)
		if !validDeadline(in.DeadlineMS) || in.Tool == "" || len(args) == 0 || args[0] != '{' {
			return nil, invalid
		}
		return d.call(ctx, in)
	case nodeproto.MCPSourceStop:
		var key proto.MCPSourceKey
		if json.Unmarshal(raw, &key) != nil || !validKey(key) {
			return nil, invalid
		}
		d.stop(key)
		return struct{}{}, nil
	}
	return nil, brokerError("unknown_method")
}

func (d *Domain) validLaunch(in proto.MCPSourceDiscoverRequest) bool {
	l := in.Launch
	if l == nil {
		return true
	}
	if l.Builtin == "" {
		return in.IdleTimeoutMS > 0 && in.IdleTimeoutMS <= (1<<63-1)/int64(time.Millisecond)
	}
	_, registered := d.builtins[l.Builtin]
	return registered && in.SourceID == l.Builtin && in.Inspect == "" && l.URL == "" &&
		l.Script == "" && l.ScriptSHA256 == "" &&
		len(l.Command)+len(l.Env)+len(l.AllowedHosts)+len(l.Args)+len(l.Headers) == 0
}

func (d *Domain) call(ctx context.Context, in proto.MCPSourceCallRequest) (any, error) {
	ctx, cancel := deadline(ctx, in.DeadlineMS)
	defer cancel()
	d.mu.Lock()
	s := d.sources[in.MCPSourceKey]
	if s == nil || s.ctx.Err() != nil {
		d.mu.Unlock()
		return nil, closed()
	}
	if _, cancelled := s.cancelled[in.CallID]; cancelled {
		delete(s.cancelled, in.CallID)
		d.mu.Unlock()
		return nil, context.Canceled
	}
	if len(s.calls) >= 8 || s.calls[in.CallID] != nil {
		d.mu.Unlock()
		return nil, brokerError("mcp_source_busy")
	}
	s.calls[in.CallID] = cancel
	s.use()
	d.mu.Unlock()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer d.release(s)
	defer func() {
		d.mu.Lock()
		delete(s.calls, in.CallID)
		d.mu.Unlock()
	}()
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	result, err := s.client.CallTool(ctx, in.Tool, in.Args, nil)
	if err == nil {
		return result, nil
	}
	var upstream *mcpclient.RPCError
	if errors.As(err, &upstream) && upstream.Code == -32602 {
		return nil, brokerError(nodeproto.CodeMCPSourceSchema)
	}
	if errors.Is(err, mcpclient.ErrAmbiguousOutcome) {
		return nil, brokerError(nodeproto.CodeMCPSourceAmbiguous)
	}
	if s.client.Closed() {
		s.cancel()
		return nil, closed()
	}
	return nil, brokerError("mcp_source_call_failed")
}

func (d *Domain) cancelCall(in proto.MCPSourceCallRequest) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.sources[in.MCPSourceKey]; s != nil {
		if cancel := s.calls[in.CallID]; cancel != nil {
			cancel()
		} else if len(s.cancelled) >= 64 {
			s.stop()
		} else {
			// The two RPC handlers can be scheduled in either order.
			s.cancelled[in.CallID] = struct{}{}
		}
	}
}

func validKey(k proto.MCPSourceKey) bool {
	return sourceID.MatchString(k.SourceID) && k.Generation != "" && len(k.Generation) <= 64
}

func validDeadline(ms int64) bool { return ms > 0 && ms <= 300_000 }

func deadline(ctx context.Context, ms int64) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
}
