// Package mcpbroker owns the sandboxed stdio and loopback HTTP sessions requested by the Manager
// on one authenticated Node connection.
package mcpbroker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type Runner interface {
	Start(context.Context, proto.MCPSourceLaunch) (io.ReadWriteCloser, error)
}

type Domain struct {
	runner   Runner
	http     *http.Transport
	builtins map[string]builtin
	mu       sync.Mutex
	sources  map[proto.MCPSourceKey]*source
	closed   bool
}

type builtin struct {
	start func(context.Context) (io.ReadWriteCloser, error)
	idle  time.Duration
}

type Option func(*Domain)

// WithBuiltin registers a fixed native launcher for a manager-owned source.
func WithBuiltin(name string, idle time.Duration, start func(context.Context) (io.ReadWriteCloser, error)) Option {
	return func(d *Domain) { d.builtins[name] = builtin{start: start, idle: idle} }
}

func New(runner Runner, options ...Option) *Domain {
	// Check the resolved address before connecting. This transport has no proxy.
	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if host != "127.0.0.1" && host != "::1" {
			return errors.New("Node MCP connection must use a loopback address")
		}
		return nil
	}}
	transport := &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second}
	d := &Domain{runner: runner, http: transport, sources: map[proto.MCPSourceKey]*source{}, builtins: map[string]builtin{}}
	for _, option := range options {
		option(d)
	}
	return d
}

type source struct {
	ctx         context.Context
	cancel      context.CancelFunc
	ready, done chan struct{}
	client      *mcpclient.Client
	err         error

	// The broker mutex protects use counts, the idle timer, and call cancellation.
	users     int
	delay     time.Duration
	idle      *time.Timer
	builtin   bool
	calls     map[string]context.CancelFunc
	cancelled map[string]struct{}
}

func (d *Domain) open(ctx context.Context, in proto.MCPSourceDiscoverRequest) (*source, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sources[in.MCPSourceKey]
	if d.closed || ctx.Err() != nil || s != nil && s.ctx.Err() != nil {
		return nil, closed()
	}
	if s == nil {
		if in.Launch == nil {
			return nil, closed()
		}
		if len(d.sources) >= 64 {
			return nil, brokerError("mcp_source_busy")
		}
		lifetime, cancel := context.WithCancel(context.Background())
		delay := time.Duration(in.IdleTimeoutMS) * time.Millisecond
		native := in.Launch.Builtin != ""
		if native {
			delay = d.builtins[in.Launch.Builtin].idle
		}
		s = &source{ctx: lifetime, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}),
			delay: delay, builtin: native, calls: map[string]context.CancelFunc{}, cancelled: map[string]struct{}{}}
		d.sources[in.MCPSourceKey] = s
		go d.own(in, s)
	}
	s.use()
	return s, nil
}

func (d *Domain) own(in proto.MCPSourceDiscoverRequest, s *source) {
	defer func() {
		d.mu.Lock()
		delete(d.sources, in.MCPSourceKey)
		close(s.done)
		d.mu.Unlock()
	}()
	ctx, cancel := deadline(s.ctx, in.DeadlineMS)
	defer cancel()
	launch := *in.Launch
	launch.ID = in.SourceID
	s.client, s.err = d.connect(ctx, launch)
	in.Launch = nil
	if s.err == nil {
		defer s.client.Close()
		if _, err := s.client.Initialize(ctx, mcpclient.Implementation{Name: "persona", Version: "1"}); err != nil {
			s.err = discoveryError("mcp_source_handshake_failed", err)
		}
	}
	close(s.ready)
	cancel()
	if s.err == nil {
		<-s.ctx.Done()
	}
}

func (d *Domain) connect(ctx context.Context, launch proto.MCPSourceLaunch) (*mcpclient.Client, error) {
	if launch.URL != "" {
		return mcpclient.NewHTTP(launch.URL, launch.Headers, d.http)
	}
	var conn io.ReadWriteCloser
	var err error
	if launch.Builtin != "" {
		conn, err = d.builtins[launch.Builtin].start(ctx)
	} else {
		conn, err = d.runner.Start(ctx, launch)
	}
	if errors.Is(err, mcpscript.ErrModified) {
		return nil, brokerError(nodeproto.CodeMCPSourceModified)
	}
	if err != nil {
		return nil, brokerError("mcp_source_start_failed")
	}
	return mcpclient.NewStdio(conn), nil
}

func (s *source) use() {
	s.users++
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
}

func (d *Domain) release(s *source) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s.users--
	if s.users == 0 && s.ctx.Err() == nil {
		if s.builtin {
			select {
			case <-s.ready:
			default:
				s.cancel()
				return
			}
		}
		var timer *time.Timer
		timer = time.AfterFunc(s.delay, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if s.idle == timer {
				s.cancel()
			}
		})
		s.idle = timer
	}
}

func (s *source) wait(ctx context.Context) error {
	select {
	case <-s.ready:
		return s.err
	case <-s.ctx.Done():
		return closed()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Domain) stop(key proto.MCPSourceKey) {
	d.mu.Lock()
	s := d.sources[key]
	if s != nil {
		s.stop()
	}
	d.mu.Unlock()
	if s != nil {
		<-s.done
	}
}

func (s *source) stop() {
	if s.idle != nil {
		s.idle.Stop()
	}
	s.cancel()
}

// Drain is called after the resident has paused RPC admission.
func (d *Domain) Drain() { d.reap(false) }

// Close permanently ends the broker at the end of its connection.
func (d *Domain) Close() { d.reap(true) }

func (d *Domain) reap(closeBroker bool) {
	d.mu.Lock()
	d.closed = d.closed || closeBroker
	all := make([]*source, 0, len(d.sources))
	for _, s := range d.sources {
		s.stop()
		all = append(all, s)
	}
	d.mu.Unlock()
	for _, s := range all {
		<-s.done
	}
	d.http.CloseIdleConnections()
}

func closed() error { return brokerError(nodeproto.CodeMCPSourceClosed) }

func brokerError(code string) error { return &rpc.Error{Code: code, Message: code} }

func discoveryError(code string, err error) error {
	kind, _ := json.Marshal(mcpclient.DiscoveryFailure(err))
	return &rpc.Error{Code: code, Message: code, Data: kind}
}
