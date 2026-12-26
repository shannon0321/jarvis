package mcpsources

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/extension/mcprun"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	maxConcurrent = 8
	failureLimit  = 5
	failureWindow = time.Minute
)

type Store interface {
	ExtensionBricks(context.Context, string) ([]db.ExtensionBrick, error)
	ExtensionBrick(context.Context, string, string) (db.ExtensionBrick, bool, error)
	StageExtensionSources(context.Context, []db.SourceChange, string) error
	SaveExtensionSources(context.Context, []db.SourceChange, string) error
	DiscardExtensionSources(context.Context, string) error
	PublishExtensionSourceCatalog(context.Context, string, int64, string) (bool, error)
	PauseExtensionBrick(context.Context, string, string, string, string, int64) (bool, error)
}

type Launch = proto.MCPSourceLaunch
type SandboxRunner = mcprun.Runner

// Runner opens stdio in a sandbox. Close stops and reaps the isolated process group.
type Runner interface {
	Start(context.Context, Launch) (io.ReadWriteCloser, error)
}

type Call struct {
	Machine, Session, Role string
	Name, ApprovalKey      string
	Arguments              json.RawMessage
	Progress               func(mcpclient.Progress)
}

type Dependencies struct {
	Store       func() Store
	Runner      Runner
	NodeCall    func(context.Context, string, string, any, any) error
	Announced   func(string, string) bool
	Canonical   func(string) string
	Work        func(string) bool
	Main        func(context.Context, assistantwire.ToolCall) bool
	OwnerTurn   func(context.Context, assistantwire.ToolCall) bool
	Onboard     func(context.Context, []string) (bool, error)
	Planning    func(context.Context) bool
	MachineName func(string) string
	Prepare     func(context.Context, proto.Interaction, approvalops.Operation) (approvalops.Outcome, error)
	Approve     func(context.Context, Call) error
	Resolve     func(ctx context.Context, ref, source string) (string, error)
	Seal        func(string) (string, error)
	Open        func(string) (string, error)
	Connector   func(string) bool
	CardLive    func(string) bool
	Effects     func(context.Context, []Tool, []Tool, []Candidate) (RoleChanges, error)
	Changed     func()
	Language    func(context.Context) i18n.Lang
	Now         func() time.Time
	Random      func() string
	Home        string
}

type Domain struct {
	deps    Dependencies
	http    *http.Transport
	mu      sync.Mutex
	sources map[string]*source
	closed  bool
}

func New(deps Dependencies) *Domain {
	transport := &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second}
	return &Domain{deps: deps, http: transport, sources: map[string]*source{}}
}

type Tool struct {
	proto.Tool
	Source, raw             string
	WorkComputers, ReadOnly bool
	revision                int64
}

func (d *Domain) Catalog(ctx context.Context) ([]Tool, error) {
	st := d.deps.Store()
	if st == nil {
		return nil, nil
	}
	rows, err := st.ExtensionBricks(ctx, db.BrickSource)
	if err != nil {
		return nil, err
	}
	return toolCatalog(rows)
}

func toolCatalog(rows []db.ExtensionBrick) ([]Tool, error) {
	var out []Tool
	for _, b := range rows {
		if !b.Approved() || b.ToolCatalog == "" {
			continue
		}
		def, err := sourceFrom(b)
		if err != nil {
			return nil, err
		}
		var listed []declaredTool
		if err := json.Unmarshal([]byte(b.ToolCatalog), &listed); err != nil {
			return nil, err
		}
		for _, t := range listed {
			out = append(out, Tool{Tool: t.Tool, Source: b.ID, raw: t.Raw, revision: b.Revision,
				WorkComputers: def.WorkComputers, ReadOnly: slices.Contains(def.ReadOnlyTools, t.Raw)})
		}
	}
	return out, nil
}

type connection struct {
	client  sourceClient
	redact  redactor
	catalog atomic.Pointer[[]declaredTool]
	refresh sync.Mutex
}

type sourceClient interface {
	ListTools(context.Context) ([]mcpclient.Tool, error)
	CallTool(context.Context, string, json.RawMessage, func(mcpclient.Progress)) (mcpclient.ToolResult, error)
	Closed() bool
	Close() error
}

func (d *Domain) connect(ctx context.Context, def definition, b db.ExtensionBrick) (*connection, error) {
	if def.MachineID != "" {
		if err := d.nodeTarget(def); err != nil {
			return nil, discoveryFault(ctx, err, newRedactor())
		}
	}
	for name := range def.Env {
		if !validEnv(name) {
			return nil, i18n.Err("assistant-mcp_sources.invalid")
		}
	}
	envRefs, headerRefs := def.references()
	envNames := secretNames(def.SecretEnv, envRefs)
	if slices.ContainsFunc(envNames, func(name string) bool { return !validEnv(name) }) {
		return nil, i18n.Err("assistant-mcp_sources.invalid")
	}
	secretEnv, err := d.grant(ctx, def.ID, envNames, b.SealedEnv)
	if err != nil {
		return nil, err
	}
	secretHeaders, err := d.grant(ctx, def.ID, secretNames(def.SecretHeaders, headerRefs), b.SealedHeaders)
	if err != nil {
		return nil, err
	}
	redact := newRedactor(secretEnv, secretHeaders)
	var client sourceClient
	var list []mcpclient.Tool
	var launch Launch
	if def.Transport != streamableHTTP {
		env := make(map[string]string, len(def.Env)+len(secretEnv))
		for k, v := range def.Env {
			env[k] = v
		}
		for k, v := range secretEnv {
			env[k] = v
		}
		launch = Launch{ID: def.ID, Command: def.Command, Env: env, AllowedHosts: def.AllowedHosts,
			Script: def.Script, ScriptSHA256: def.ScriptSHA256, Args: def.Args}
	} else {
		headers := make(http.Header)
		for k, v := range def.Headers {
			headers.Set(k, v)
		}
		for k, v := range secretHeaders {
			if strings.ContainsAny(v, "\r\n") {
				return nil, i18n.Err("assistant-mcp_sources.invalid")
			}
			headers.Set(k, v)
		}
		launch = Launch{ID: def.ID, URL: def.URL, Headers: headers}
	}
	switch {
	case def.MachineID != "":
		client, list, err = d.connectNode(ctx, def, launch)
	case def.Transport == streamableHTTP:
		httpClient, openErr := mcpclient.NewHTTP(launch.URL, launch.Headers, d.http)
		if openErr != nil {
			return nil, i18n.Err("assistant-mcp_sources.http")
		}
		client, list, err = initialize(ctx, httpClient)
	default:
		conn, startErr := d.deps.Runner.Start(ctx, launch)
		if errors.Is(startErr, mcpscript.ErrModified) {
			return nil, i18n.Err("assistant-mcp_sources.script_modified")
		}
		if startErr != nil {
			return nil, i18n.Err("assistant-mcp_sources.sandbox", i18n.Args{"reason": redact.text(startErr.Error())})
		}
		client, list, err = initialize(ctx, mcpclient.NewStdio(conn))
	}
	if err != nil {
		return nil, discoveryFault(ctx, err, redact)
	}
	tools, err := catalog(def.ID, list, redact)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	c := &connection{client: client, redact: redact}
	c.catalog.Store(&tools)
	return c, nil
}

func initialize(ctx context.Context, client *mcpclient.Client) (sourceClient, []mcpclient.Tool, error) {
	_, err := client.Initialize(ctx, mcpclient.Implementation{Name: "persona", Version: "1"})
	if err == nil {
		var tools []mcpclient.Tool
		tools, err = client.ListTools(ctx)
		if err == nil {
			return client, tools, nil
		}
	}
	_ = client.Close()
	return nil, nil, err
}

type source struct {
	mu       sync.Mutex
	revision int64
	retired  int64
	users    int
	conn     *connection
	opening  *attempt
	idle     *time.Timer
	failures []time.Time
	retryAt  time.Time
	pausing  bool
}

type attempt struct {
	done chan struct{}
	err  error
}

func (d *Domain) state(id string) *source {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	s := d.sources[id]
	if s == nil {
		s = &source{}
		d.sources[id] = s
	}
	return s
}

func (d *Domain) Invoke(ctx context.Context, t Tool, call Call, ask bool) (proto.ToolResult, error) {
	if err := validate(t.InputSchema, call.Arguments); err != nil {
		return proto.ToolResult{}, err
	}
	st := d.deps.Store()
	b, err := current(ctx, st, t)
	if err != nil {
		return proto.ToolResult{}, err
	}
	def, err := sourceFrom(b)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if def.MachineID != "" {
		if err := d.nodeTarget(def); err != nil {
			return proto.ToolResult{}, err
		}
	}
	if ask {
		call.Name, call.ApprovalKey = t.Name, "mcp:"+t.Source+":"+t.raw
		if err := d.deps.Approve(ctx, call); err != nil {
			return proto.ToolResult{}, err
		}
	}
	// The owner's answer belongs to this exact definition and argument object.
	if ask {
		b, err = current(ctx, st, t)
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	s := d.state(b.ID)
	if s == nil {
		return proto.ToolResult{}, mcpclient.ErrClosed
	}
	s.mu.Lock()
	if s.retired >= b.Revision {
		s.mu.Unlock()
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.stale_schema")
	}
	if s.users == maxConcurrent {
		s.mu.Unlock()
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.busy")
	}
	if s.revision != b.Revision {
		if s.revision > b.Revision || s.users != 0 || s.opening != nil {
			s.mu.Unlock()
			return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.busy")
		}
		s.revision, s.failures, s.retryAt, s.pausing = b.Revision, nil, time.Time{}, false
	}
	if s.idle != nil {
		s.idle.Stop()
	}
	s.users++
	s.mu.Unlock()
	defer s.release(time.Duration(def.IdleTimeoutSec) * time.Second)
	c, err := d.acquire(ctx, st, s, b, def)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if !contains(*c.catalog.Load(), t) {
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.stale_schema")
	}
	if _, err := current(ctx, st, t); err != nil {
		return proto.ToolResult{}, err
	}
	var progress func(mcpclient.Progress)
	if call.Progress != nil {
		progress = func(p mcpclient.Progress) {
			p.Message = c.redact.text(p.Message)
			call.Progress(p)
		}
	}
	response, err := c.client.CallTool(ctx, t.raw, call.Arguments, progress)
	if err == nil {
		s.mu.Lock()
		if s.conn == c {
			s.failures = nil
		}
		s.mu.Unlock()
		return c.redact.result(response)
	}
	var rpc *mcpclient.RPCError
	if errors.As(err, &rpc) {
		if rpc.Code == -32602 {
			d.refreshCatalog(ctx, st, b, c, t)
			return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.stale_schema")
		}
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.upstream_error")
	}
	if c.client.Closed() || (ctx.Err() == nil && !errors.Is(err, mcpclient.ErrLimit)) {
		s.mu.Lock()
		broken := false
		if s.conn == c {
			s.conn = nil
			broken = s.failed(d.deps.Now())
		}
		s.mu.Unlock()
		_ = c.client.Close()
		if broken {
			d.pause(ctx, st, s, b)
		}
	}
	if errors.Is(err, mcpclient.ErrAmbiguousOutcome) {
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.ambiguous")
	}
	return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.upstream_error")
}

func (d *Domain) refreshCatalog(ctx context.Context, st Store, b db.ExtensionBrick, c *connection, t Tool) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if !contains(*c.catalog.Load(), t) {
		return
	}
	list, err := c.client.ListTools(ctx)
	if err != nil {
		return
	}
	tools, err := catalog(b.ID, list, c.redact)
	if err != nil {
		return
	}
	changed, err := st.PublishExtensionSourceCatalog(ctx, b.ID, b.Revision, jsonString(tools))
	if err != nil {
		return
	}
	c.catalog.Store(&tools)
	if changed {
		d.deps.Changed()
	}
}

func current(ctx context.Context, st Store, t Tool) (db.ExtensionBrick, error) {
	b, _, err := st.ExtensionBrick(ctx, db.BrickSource, t.Source)
	if err != nil {
		return b, err
	}
	if !b.Approved() || b.Revision != t.revision || !declares(b.ToolCatalog, t) {
		return b, i18n.Err("assistant-mcp_sources.stale_schema")
	}
	if b.Paused {
		return b, i18n.Err("assistant-mcp_sources.paused")
	}
	return b, nil
}

func declares(catalog string, t Tool) bool {
	var listed []declaredTool
	return json.Unmarshal([]byte(catalog), &listed) == nil && contains(listed, t)
}

func contains(listed []declaredTool, t Tool) bool {
	return slices.ContainsFunc(listed, func(decl declaredTool) bool {
		return decl.Raw == t.raw && string(decl.InputSchema) == string(t.InputSchema)
	})
}

func (d *Domain) acquire(ctx context.Context, st Store, s *source, b db.ExtensionBrick, def definition) (*connection, error) {
	s.mu.Lock()
	if s.pausing || d.deps.Now().Before(s.retryAt) {
		s.mu.Unlock()
		return nil, i18n.Err("assistant-mcp_sources.paused")
	}
	if c := s.conn; c != nil {
		s.mu.Unlock()
		return c, nil
	}
	if s.opening == nil {
		a := &attempt{done: make(chan struct{})}
		s.opening = a
		go d.openSource(context.WithoutCancel(ctx), st, s, a, b, def)
	}
	a := s.opening
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		if a.err != nil {
			return nil, a.err
		}
		if s.conn == nil {
			return nil, i18n.Err("assistant-mcp_sources.upstream_error")
		}
		return s.conn, nil
	}
}

func (d *Domain) openSource(ctx context.Context, st Store, s *source, a *attempt, b db.ExtensionBrick, def definition) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	c, err := d.connect(ctx, def, b)
	if err == nil {
		var changed bool
		changed, err = st.PublishExtensionSourceCatalog(ctx, b.ID, b.Revision, jsonString(*c.catalog.Load()))
		if changed {
			d.deps.Changed()
		}
	}
	if err != nil && c != nil {
		_ = c.client.Close()
	}
	s.mu.Lock()
	retired := s.retired >= b.Revision
	broken := false
	if retired {
		a.err = i18n.Err("assistant-mcp_sources.stale_schema")
	} else if err == nil {
		s.conn = c
	} else {
		broken = s.failed(d.deps.Now())
		a.err = err
	}
	s.opening = nil
	if s.users == 0 {
		s.armIdle(time.Duration(def.IdleTimeoutSec) * time.Second)
	}
	s.mu.Unlock()
	if retired && err == nil {
		_ = c.client.Close()
	}
	if broken {
		d.pause(ctx, st, s, b)
	}
	close(a.done)
}

func (s *source) failed(now time.Time) bool {
	s.failures = slices.DeleteFunc(s.failures, func(t time.Time) bool { return now.Sub(t) >= failureWindow })
	s.failures = append(s.failures, now)
	s.retryAt = now.Add(time.Second << (len(s.failures) - 1))
	s.pausing = len(s.failures) == failureLimit
	return s.pausing
}

func (d *Domain) pause(ctx context.Context, st Store, s *source, b db.ExtensionBrick) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err := st.PauseExtensionBrick(ctx, db.BrickSource, b.ID, "breaker", i18n.T(i18n.En, "assistant-mcp_sources.breaker"), b.Revision)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revision == b.Revision {
		s.pausing = false
		if err != nil {
			s.failures = s.failures[1:]
		} else {
			s.failures, s.retryAt = nil, time.Time{}
		}
	}
}

func (s *source) release(idle time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users--
	if s.users == 0 {
		s.armIdle(idle)
	}
}

func (s *source) armIdle(delay time.Duration) {
	if s.conn == nil {
		return
	}
	c := s.conn
	if s.idle != nil {
		s.idle.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		keep := s.idle != timer || s.conn != c || s.users != 0
		if !keep {
			s.conn = nil
		}
		s.mu.Unlock()
		if !keep {
			_ = c.client.Close()
		}
	})
	s.idle = timer
}

func (d *Domain) retire(id string, revision int64) {
	s := d.state(id)
	if s != nil {
		s.retire(revision)
	}
}

func (s *source) retire(revision int64) {
	s.mu.Lock()
	s.retired = max(s.retired, revision)
	c := s.conn
	if s.revision > revision {
		c = nil
	} else if c != nil {
		s.conn = nil
		if s.idle != nil {
			s.idle.Stop()
		}
	}
	s.mu.Unlock()
	if c != nil {
		_ = c.client.Close()
	}
}

// Close retires the broker's live connections when the manager shuts down.
func (d *Domain) Close() {
	d.mu.Lock()
	d.closed = true
	sources := d.sources
	d.sources = nil
	d.mu.Unlock()
	for _, s := range sources {
		s.retire(math.MaxInt64)
	}
	d.http.CloseIdleConnections()
}
