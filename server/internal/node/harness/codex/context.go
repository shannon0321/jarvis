package codex

import (
	"cmp"
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ThreadContextConfig returns the overrides for a single start or resume RPC.
func ThreadContextConfig(binding *proto.LaunchBinding, effort string) (map[string]any, error) {
	launch, err := harness.AppServerContext().Bind(binding)
	if err != nil {
		return nil, err
	}
	config := launch.Thread
	if binding != nil && binding.Policy.AutoCompactTokens != nil {
		config["model_auto_compact_token_limit_scope"] = contextpolicy.BasisTotal
	}
	if effort != "" && effort != "auto" {
		if config == nil {
			config = make(map[string]any)
		}
		config["model_reasoning_effort"] = effort
	}
	return config, nil
}

// ThreadContextSource reads thread context using the app-server identity returned by initialize.
type ThreadContextSource struct {
	Home      string `json:"codexHome"`
	UserAgent string `json:"userAgent"`
}

func (s ThreadContextSource) version() string {
	client, _, _ := strings.Cut(s.UserAgent, " ")
	_, version, _ := strings.Cut(client, "/")
	return version
}

func (s ThreadContextSource) models(path string) map[string]modelcatalog.CodexCachedModel {
	version := s.version()
	if version == "" || s.Home == "" {
		return nil
	}
	explicitCatalog := path != ""
	if !explicitCatalog {
		path = filepath.Join(s.Home, "models_cache.json")
	}
	var nativeVersion string
	if explicitCatalog {
		nativeVersion = version
	}
	models, catalogVersion := modelcatalog.ReadCodexContextModels(path, nativeVersion)
	if catalogVersion != version {
		return nil
	}
	return models
}

type contextConfig struct {
	Window  *int   `json:"model_context_window"`
	Compact *int   `json:"model_auto_compact_token_limit"`
	Scope   string `json:"model_auto_compact_token_limit_scope"`
	Catalog string `json:"model_catalog_json"`
}

// ThreadContext pins the effective config layers and native catalog to this
// thread, independently of any other thread on the same app-server.
type ThreadContext struct {
	config  *contextConfig
	models  map[string]modelcatalog.CodexCachedModel
	version string
}

func (s ThreadContextSource) ReadThreadContext(ctx context.Context, call func(context.Context, string, any, any) error, cwd string, overrides map[string]any) ThreadContext {
	if s.Home == "" || s.version() == "" {
		return ThreadContext{}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var response struct{ Config *contextConfig }
	if err := call(ctx, "config/read", map[string]any{"cwd": cwd}, &response); err != nil || response.Config == nil {
		return ThreadContext{}
	}
	cfg := response.Config
	hooks := harness.AppServerContext()
	if window, ok := overrides[hooks.ThreadWindow].(int); ok {
		cfg.Window = &window
	}
	if compact, ok := overrides[hooks.ThreadCompact].(int); ok {
		cfg.Compact = &compact
	}
	if scope, ok := overrides["model_auto_compact_token_limit_scope"].(string); ok {
		cfg.Scope = scope
	}
	return ThreadContext{config: cfg, models: s.models(cfg.Catalog), version: s.version()}
}

func (t ThreadContext) window(id string, capability *proto.ModelContextCapability) int {
	meta := t.models[id]
	if t.config != nil && t.config.Window != nil && *t.config.Window > 0 {
		window := *t.config.Window
		if meta.MaxContextWindow > 0 {
			window = min(window, meta.MaxContextWindow)
		} else if meta.ModelID() == "" && capability != nil && capability.Window != nil {
			window = min(window, capability.Window.Max)
		}
		return window
	}
	if capability != nil {
		return capability.DefaultWindowTokens
	}
	return cmp.Or(meta.ContextWindow, meta.MaxContextWindow)
}

func (t ThreadContext) catalogCapability(id string) *proto.ModelContextCapability {
	capability := t.models[id].ContextCapability(t.version)
	if capability != nil {
		capability.DefaultWindowTokens = t.window(id, capability)
	}
	return capability
}

// Start opens a thread with its configured window. Only a matching usage event confirms the usable share and trigger.
func (t ThreadContext) Start(row *proto.Session, thread string, binding *proto.LaunchBinding) {
	harness.StartContext(row, thread, binding)
	harness.DeclareContextWindow(row, t.window(row.Model, nil))
}

// applyModel changes the window when the server accepts the model, never while a pick is pending.
func (s *companionSession) applyModel(model string) {
	if model == "" || model == s.row.Model {
		return
	}
	s.row.Model = model
	s.refreshTiers()
	harness.SwitchContextModel(&s.row, false)
	harness.DeclareContextWindow(&s.row, s.contextConfig.window(model, nil))
}

// ContextSample joins the native counter and usable window with the settings
// actually admitted for this thread. The trigger is known only when the
// observed window agrees with the native model math in the same scope.
func ContextSample(row proto.Session, reading proto.ContextTelemetry, thread ThreadContext) proto.NativeObservation {
	o := proto.NativeObservation{NativeModel: row.Model, Basis: contextpolicy.BasisTotal, UsedTokens: reading.UsedTokens,
		UsableWindowTokens: reading.ContextWindow, Evidence: "thread/tokenUsage/updated"}
	meta := thread.models[row.Model]
	capability := meta.ContextCapability(thread.version)
	if b := contextpolicy.Binding(row); capability == nil && b != nil && b.Capability != nil &&
		b.Capability.Version == thread.version && proto.SameLauncherModel(row.Model, b.Model) {
		capability = b.Capability
	}
	if thread.config == nil || capability == nil || capability.Evidence == "" ||
		capability.UsablePercent <= 0 || reading.ContextWindow <= 0 {
		return o
	}
	window := int64(thread.window(row.Model, capability))
	if window <= 0 || window*int64(capability.UsablePercent)/100 != reading.ContextWindow {
		return o
	}
	o.SelectedWindowTokens = window
	if capability.AutoCompactPercent > 0 && (thread.config.Scope == "" || thread.config.Scope == contextpolicy.BasisTotal) {
		limit := window * int64(capability.AutoCompactPercent) / 100
		if v := thread.config.Compact; v != nil {
			limit = min(limit, int64(*v))
		} else if meta.AutoCompactTokens > 0 {
			limit = min(limit, int64(meta.AutoCompactTokens))
		}
		if limit > 0 {
			o.AutoCompactAtTokens, o.AutoCompactEnabled = limit, new(true)
		}
	}
	return o
}

// ContextEvents orders the native thread's usage and deduplicates the two
// app-server encodings of a compaction. It belongs under the thread lock.
type ContextEvents struct {
	total              int64
	boundaryTurn, item string
	afterBoundary      bool
	threadBoundary     bool
	idleRequested      bool
	idleTurn           string
}

// RequestIdleCompaction records the request before sending thread/compact/start.
func (e *ContextEvents) RequestIdleCompaction() {
	e.idleRequested, e.idleTurn = true, ""
}

func (e *ContextEvents) CancelIdleCompaction() {
	e.idleRequested, e.idleTurn = false, ""
}

// BindIdleCompactionTurn takes the turn from turn/started or the start of the
// compaction item. Completion frames alone cannot claim the request.
func (e *ContextEvents) BindIdleCompactionTurn(turn, last string) {
	if e.idleRequested && e.idleTurn == "" && turn != last {
		e.idleTurn = turn
	}
}

// CompleteTurn retires a pending request even when its turn never compacted.
func (e *ContextEvents) CompleteTurn(active, turn string) bool {
	if e.idleRequested && turn != cmp.Or(active, e.idleTurn) {
		return false
	}
	e.CancelIdleCompaction()
	return true
}

func (e *ContextEvents) Accept(active, last, turn string, total int64) bool {
	if turn == "" || turn != cmp.Or(active, e.idleTurn, last) ||
		total < e.total || e.afterBoundary && total == e.total {
		return false
	}
	e.total = total
	e.afterBoundary = false
	return true
}

func (e *ContextEvents) Boundary(active, turn, item string) bool {
	active = cmp.Or(active, e.idleTurn)
	turn = cmp.Or(turn, active)
	if active == "" || turn != active {
		return false
	}
	if e.boundaryTurn == turn {
		switch {
		case turn == e.idleTurn:
			return false // one native compaction per manual turn
		case item != "" && item == e.item:
			return false
		case item == "" && e.item != "" && !e.threadBoundary:
			e.threadBoundary = true
			return false
		case e.afterBoundary && item == "":
			return false
		case item != "" && e.threadBoundary && e.item == "":
			e.item = item
			return false
		}
	}
	e.boundaryTurn, e.item, e.afterBoundary = turn, item, true
	e.threadBoundary = item == ""
	return true
}

func (s *companionSession) noteContextBoundary(turn, item string) bool {
	if !s.contextEvents.Boundary(s.turn, turn, item) {
		return false
	}
	harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), proto.NativeObservation{
		CompactBoundary: &proto.ContextBoundary{Source: "thread.compacted"}})
	s.row.Compaction = nil
	s.row.ContextTokens = 0
	if s.row.Facets != nil {
		facets := *s.row.Facets
		facets.Context, facets.ContextTelemetry = nil, nil
		s.row.Facets = &facets
	}
	return true
}
