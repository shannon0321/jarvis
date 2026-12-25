// Package mcpclient implements the client side of MCP tool discovery and invocation.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

const (
	protocolVersion = "2025-11-25"
	controlTimeout  = time.Second
)

var (
	// ErrAmbiguousOutcome means the call may have run without a confirmed outcome.
	// Callers must never automatically replay it.
	ErrAmbiguousOutcome = errors.New("MCP tool call outcome is ambiguous")
	ErrLimit            = errors.New("MCP size limit exceeded")
	ErrProtocol         = errors.New("invalid MCP protocol message")
	ErrNoTools          = errors.New("MCP server did not negotiate the tools capability")
	ErrClosed           = errors.New("MCP client is closed")
)

// Client owns one upstream session. Initialize it once before using the tools.
type Client struct {
	transport     transport
	oldestVersion string
	sequence      atomic.Uint64
	started       atomic.Bool
	ready         atomic.Bool
	session       atomic.Pointer[session]
}

type session struct {
	id, version string
	tools       bool
}

type transport interface {
	exchange(context.Context, session, request, func(Progress)) (response, error)
	notify(context.Context, session, any) error
	closed() bool
	close(session) error
}

type request struct {
	frame  []byte
	id     uint64
	method string
}

type response struct {
	message   message
	sessionID string
}

// Implementation identifies one MCP peer.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ServerInfo reports the negotiated version and tools capability.
type ServerInfo struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Implementation  Implementation `json:"serverInfo"`
	Capabilities    struct {
		Tools *ToolCapability `json:"tools"`
	} `json:"capabilities"`
}

// ToolCapability reports whether the server can emit catalog change notifications.
type ToolCapability struct {
	ListChanged bool `json:"listChanged"`
}

// Initialize performs capability negotiation and sends notifications/initialized.
func (c *Client) Initialize(ctx context.Context, clientInfo Implementation) (ServerInfo, error) {
	if err := ctx.Err(); err != nil {
		return ServerInfo{}, err
	}
	if !c.started.CompareAndSwap(false, true) {
		return ServerInfo{}, errors.New("MCP initialization already attempted")
	}
	params := struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    struct{}       `json:"capabilities"`
		ClientInfo      Implementation `json:"clientInfo"`
	}{ProtocolVersion: protocolVersion, ClientInfo: clientInfo}

	reply, err := c.request(ctx, session{}, "initialize", params, nil)
	if err != nil {
		return ServerInfo{}, err
	}
	var info ServerInfo
	if err := decodeObject(reply.message.Result, &info); err != nil {
		return ServerInfo{}, err
	}
	if !c.supportsVersion(info.ProtocolVersion) {
		return ServerInfo{}, fmt.Errorf("%w: unsupported MCP version", ErrProtocol)
	}
	s := session{id: reply.sessionID, version: info.ProtocolVersion, tools: info.Capabilities.Tools != nil}
	c.session.Store(&s)
	if err := c.transport.notify(ctx, s, rpcMethod{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		return ServerInfo{}, err
	}
	c.ready.Store(true)
	return info, nil
}

func (c *Client) supportsVersion(version string) bool {
	switch version {
	case protocolVersion, "2025-06-18", "2025-03-26", "2024-11-05":
		return version >= c.oldestVersion
	default:
		return false
	}
}

func (c *Client) toolSession() (session, error) {
	if !c.ready.Load() {
		return session{}, errors.New("MCP client is not initialized")
	}
	s := *c.session.Load()
	if !s.tools {
		return session{}, ErrNoTools
	}
	return s, nil
}

// Closed reports whether the transport can no longer accept requests.
func (c *Client) Closed() bool { return c.transport.closed() }

// Close releases the transport and its upstream session.
func (c *Client) Close() error {
	if s := c.session.Load(); s != nil {
		return c.transport.close(*s)
	}
	return c.transport.close(session{})
}

func (c *Client) request(ctx context.Context, s session, method string, params any, progress func(Progress)) (response, error) {
	return c.call(ctx, s, c.sequence.Add(1), method, params, progress)
}

func (c *Client) call(ctx context.Context, s session, id uint64, method string, params any, progress func(Progress)) (response, error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	frame, err := encode(rpcMethod{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return response{}, err
	}
	reply, err := c.transport.exchange(ctx, s, request{frame: frame, id: id, method: method}, progress)
	if err == nil && reply.message.Error != nil {
		err = reply.message.Error
	}
	return reply, err
}

func uncertain(req request, err error) error {
	if req.method == "tools/call" {
		return errors.Join(ErrAmbiguousOutcome, err)
	}
	return err
}
