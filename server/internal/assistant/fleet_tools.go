package assistant

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/artifactwatch"
	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/dispatchguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooldocs"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/builtinmcp"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/knowledgemcp"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

func (s *Service) toolRegistry(shared, assistantOnly []proto.Tool) toolreg.Registry {
	return newToolRegistry(shared, assistantOnly, s.bindTool, s.invokeExtension)
}

func newToolRegistry(shared, assistantOnly []proto.Tool, bind func(toolreg.ToolManifest) toolreg.Handler, invoke toolreg.Handler, dynamic ...toolreg.ToolProvider) toolreg.Registry {
	return toolreg.New(slices.Concat(
		toolreg.BuiltinProviders(bind), dynamic, []toolreg.ToolProvider{
			toolreg.Extensions(shared, "extension:shared", invoke),
			toolreg.Extensions(assistantOnly, "extension:assistant", invoke),
		},
	)...)
}

func (s *Service) newMCPSources() *mcpsources.Domain {
	return mcpsources.New(s.bundleSinks(mcpsources.Dependencies{
		Store: storeOf[mcpsources.Store](s), Runner: mcpsources.SandboxRunner{},
		NodeCall: s.nodeCall, Work: s.isWorkMachine, Trust: s.machineTrust,
		Canonical: func(id string) string {
			if nodes := s.physicalDevices(); nodes != nil {
				return nodes.Canonical(id)
			}
			return id
		},
		Announced: func(id, capability string) bool {
			nodes, ok := s.physicalDevices().(nodeAnnouncer)
			return ok && nodes.NodeAnnounced(id, capability)
		},
		Main: s.fromMainConversation, Prepare: s.waitPreparedCard, Approve: s.confirmMCPSource,
		StillDirect: s.stillDirectSettings, OwnerTurn: s.mcpOnboardingOwner, Onboard: s.mcpOnboardingPolicy, MachineName: s.machineName,
		Planning: func(ctx context.Context) bool {
			sink, _ := bricks.SourceSinkFrom(ctx)
			return sink.Planning
		},
		Seal: s.sealKey, Open: s.openKey, Resolve: s.resolveMCPSourceSecret,
		Connector: func(id string) bool {
			ids, ok := s.ext.(interface{ ConnectorID(string) bool })
			return ok && ids.ConnectorID(id)
		},
		CardLive: func(id string) bool { _, ok := s.pendingIx(id); return ok }, Effects: s.mcpSourceEffects,
		Changed: s.mcpChanges.notify, Language: s.lang, Home: identity.HomeDir(), Now: time.Now,
		Random: func() string { return randomHex(12) },
	}))
}

func (s *Service) mcpOnboardingOwner(ctx context.Context, call ToolCall) bool {
	latest, err := s.causal.ForToolCall(ctx, s.canonical(call.MachineID), call.SessionID)
	cause := causality.Join(causality.FromContext(ctx), latest)
	return err == nil && cause.Trust == hookwire.TrustOwner && cause.DispatchGen == 0 &&
		s.ownerTurn(withToolCaller(ctx, call.MachineID, call.SessionID), call.SessionID)
}

func (s *Service) mcpOnboardingPolicy(ctx context.Context, ids []string) (bool, error) {
	live, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return false, err
	}
	policy := live
	if proposed, ok := proposedPolicy(ctx); ok {
		policy = proposed
	}
	namesSource := func(selector string) bool {
		source, _, qualified := sessioncap.SourceSelectorID(selector)
		return slices.ContainsFunc(ids, func(id string) bool {
			return qualified && source == id || strings.HasPrefix(selector, id+"_")
		})
	}
	skipsAsk := func(selector string) bool {
		return selector == "tag:mcp" || selector == "tag:write" || namesSource(selector)
	}
	if policy != nil {
		for kind, role := range policy.Roles {
			// Every role can supply an exception, including a base inherited by a new derived role.
			if slices.ContainsFunc(role.AllowExec, skipsAsk) || kind != sessioncap.KindMain &&
				(role.Extends == "" || live.For(kind) != nil) && slices.ContainsFunc(role.Allow, namesSource) {
				return false, nil
			}
		}
	}
	sink, bundled := bricks.SourceSinkFrom(ctx)
	return !bundled || sink.Onboard != nil && sink.Onboard(ids), nil
}

// bundleSinks lets a lego_bundle take the MCP sources' writes and card under its context's sink (bundleSourcePort).
// The card also names the owner's derived roles, which mcp_sources' catalog of role names cannot.
func (s *Service) bundleSinks(deps mcpsources.Dependencies) mcpsources.Dependencies {
	store, prepare := deps.Store, deps.Prepare
	deps.Store = func() mcpsources.Store {
		if st := store(); st != nil {
			return sinkSources{st}
		}
		return nil
	}
	deps.Prepare = func(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
		policy, _, _ := s.ownerPolicy(ctx)
		if proposed, ok := proposedPolicy(ctx); ok {
			policy = proposed
		}
		ix.Summary = s.namedRoles(ctx, policy, ix.Summary)
		if sink, ok := bricks.SourceSinkFrom(ctx); ok && sink.Card != nil {
			return approvalops.Outcome{}, sink.Card(ctx, ix, op)
		}
		return prepare(ctx, ix, op)
	}
	return deps
}

// sinkSources is the MCP sources' store as a lego_bundle sees it: a change made under its sink goes to the sink.
type sinkSources struct{ mcpsources.Store }

func (st sinkSources) StageExtensionSources(ctx context.Context, changes []managerstore.SourceChange, card string) error {
	if sink, ok := bricks.SourceSinkFrom(ctx); ok && sink.Stage != nil {
		return sink.Stage(ctx, changes)
	}
	return st.Store.StageExtensionSources(ctx, changes, card)
}

func (st sinkSources) SaveExtensionSources(ctx context.Context, changes []managerstore.SourceChange, card string) error {
	if sink, ok := bricks.SourceSinkFrom(ctx); ok && sink.Commit != nil {
		return sink.Commit(ctx, changes, card)
	}
	return st.Store.SaveExtensionSources(ctx, changes, card)
}

// bundleSourcePort drives the source planner with the bundle's context, including its card and write sink.
type bundleSourcePort struct{ s *Service }

func (p bundleSourcePort) DryRun(ctx context.Context, call ToolCall, action string, value json.RawMessage) (json.RawMessage, error) {
	return p.s.mcpSources.BundleChange(ctx, call, action, value, true)
}

func (p bundleSourcePort) Run(ctx context.Context, call ToolCall, action string, value json.RawMessage) (json.RawMessage, error) {
	return p.s.mcpSources.BundleChange(ctx, call, action, value, false)
}

func (p bundleSourcePort) Active(ctx context.Context) ([]string, error) {
	st, ok := p.s.store().(mcpsources.Store)
	if !ok {
		return nil, nil
	}
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickSource)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, b := range rows {
		if b.Approved() {
			ids = append(ids, b.ID)
		}
	}
	return ids, nil
}

// newLegoBundle is persona_settings' lego_bundle over the policy, the hooks and the MCP sources' port.
func (s *Service) newLegoBundle() *bricks.Bundle {
	return bricks.NewBundle(bricks.BundleDependencies{Store: storeOf[bricks.BundleStore](s), Policy: s.toolPolicy, Hooks: s.hookRules,
		Sources: bundleSourcePort{s}, SourceSelectorID: sessioncap.SourceSelectorID, Main: s.fromMainConversation,
		Approve: s.waitPreparedCard, Language: s.lang, Now: time.Now,
		Random: func() string { return randomHex(12) }, Logf: func(format string, args ...any) { s.logf(format, args...) }})
}

func (c toolPolicyCompiler) ReloadMCPSource(ctx context.Context, id string) (assistantwire.MCPSourceReloadResult, error) {
	return c.ReloadMCPSourceOn(ctx, id, "")
}

func (c toolPolicyCompiler) ReloadMCPSourceOn(ctx context.Context, id, machine string) (assistantwire.MCPSourceReloadResult, error) {
	out, err := c.s.mcpSources.ReloadConfigured(ctx, id, machine)
	if errors.Is(err, mcpsources.ErrReloadInactive) {
		return out, wiring.ErrNotFound
	}
	return out, err
}

func (c toolPolicyCompiler) SetMCPSourceMachine(ctx context.Context, id, machine string, enabled bool) ([]string, error) {
	if id != builtinmcp.Android {
		return nil, wiring.ErrNotFound
	}
	if enabled {
		if m, ok := c.s.fleetMachine(machine); !ok || m.ID != machine {
			return nil, wiring.ErrNotFound
		}
	}
	return c.s.mcpSources.SetBuiltinMachine(ctx, id, machine, enabled)
}

func (c toolPolicyCompiler) AndroidStatuses(ctx context.Context, machine string) ([]string, map[string]proto.AndroidStatus, error) {
	var devices []Device
	if fleet := c.s.physicalDevices(); fleet != nil {
		for _, d := range fleet.List() {
			devices = append(devices, Device{ID: d.ID, Online: d.Online, Reachable: d.Reachable})
		}
	}
	return c.s.mcpSources.AndroidStatuses(ctx, devices, machine)
}

func (c toolPolicyCompiler) PreviewMCPImport(ctx context.Context, value json.RawMessage) (json.RawMessage, error) {
	return c.s.mcpSources.PreviewImport(ctx, value)
}

func (c toolPolicyCompiler) PreviewLegoBundle(ctx context.Context, value json.RawMessage) (assistantwire.ValidationReport, json.RawMessage, error) {
	var report assistantwire.ValidationReport
	args, err := json.Marshal(struct {
		Action string          `json:"action"`
		DryRun bool            `json:"dry_run"`
		Value  json.RawMessage `json:"value"`
	}{Action: "set", DryRun: true, Value: value})
	if err != nil {
		return report, nil, wiring.ErrInvalid
	}
	result := c.s.legoBundle.Tool(ctx, ToolCall{}, args)
	if result.IsError || len(result.Content) != 1 {
		return report, nil, wiring.ErrUnavailable
	}
	receipt, ok := strings.CutPrefix(result.Content[0].Text, "receipt: ")
	if !ok || json.Unmarshal([]byte(receipt), &report) != nil || report.Key != bricks.BundleKey {
		return report, nil, wiring.ErrUnavailable
	}
	if !report.Valid {
		return report, nil, nil
	}
	return assistantwire.NewValidationReport(report.Key, nil), json.RawMessage(receipt), nil
}

func (s *Service) resolveMCPSourceSecret(ctx context.Context, ref, id string) (string, error) {
	resolver, ok := s.ext.(interface {
		ResolveSecret(context.Context, string, wire.SecretPurpose, string) (string, error)
	})
	if !ok {
		return "", noSecretProvider(ref)
	}
	return resolver.ResolveSecret(ctx, ref, wire.SecretPurpose{Kind: "mcp_source", ID: id}, "settings")
}

func (s *Service) confirmMCPSource(ctx context.Context, call mcpsources.Call) error {
	if s.hasCausalApproval(ctx, call.Machine, call.Session, call.Name, call.Arguments) {
		return nil
	}
	now := time.Now().UTC()
	ix := proto.Interaction{ID: "ix_" + randomHex(12), MachineID: call.Machine, SessionID: call.Session,
		Kind: proto.IxPermission, ToolName: call.Name, ToolInput: call.Arguments, CreatedAt: now,
		ExpiresAt: now.Add(15 * time.Minute),
		Summary:   i18n.T(s.lang(ctx), "assistant-tool_policy.ask", i18n.Args{"tool": call.Name})}
	if call.TargetMachine != "" {
		ix.Summary += "\n" + i18n.T(s.lang(ctx), "assistant-mcp_sources.card_machine", i18n.Args{"machine": s.machineName(call.TargetMachine)})
	}
	if !call.Once {
		ix.AlwaysKeys = []string{call.ApprovalKey}
	}
	ix.AlwaysScope = proto.AlwaysSaved
	ix = s.projectNodeCard(ctx, ix, true)
	if _, ok := s.alwaysAllowed(ctx, ix); ok {
		return nil
	}
	ix.ToolTitle = toolTitle(s.lang(ctx), ix.ToolName)
	asked := time.Now()
	r, err := s.waitCard(ctx, ix, nil, cardOfManager)
	outcome := assistantwire.WiringOutcomeAllowed
	if err != nil || !r.UserAllowed() {
		outcome = assistantwire.WiringOutcomeDenied
	}
	s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainTool, SourceID: call.Name, Event: "PreToolCall",
		Plane: string(hookwire.Manager), Stage: "source", Session: call.Session, Outcome: outcome, DurationMS: time.Since(asked).Milliseconds()})
	if err != nil {
		return err
	}
	if !r.UserAllowed() {
		return i18n.Err("assistant-mcp_sources.declined")
	}
	return nil
}

func (s *Service) sourceToolRegistry(ctx context.Context, shared, own []proto.Tool, policy sessioncap.Policy) (toolreg.Registry, error) {
	list, err := s.mcpSources.Catalog(ctx)
	if err != nil {
		return toolreg.Registry{}, err
	}
	return newToolRegistry(shared, own, s.bindTool, s.invokeExtension, s.mcpSourceProvider(list, policy)), nil
}

func (s *Service) mcpSourceProvider(list []mcpsources.Tool, policy sessioncap.Policy) toolreg.ToolProvider {
	tools := make([]proto.Tool, 0, len(list))
	manifests := make([]toolreg.ToolManifest, 0, len(list))
	targets := make(map[string]mcpsources.Tool, len(list))
	asks := make(map[string]bool, len(list))
	for _, t := range list {
		tools = append(tools, t.Tool)
		targets[t.Name] = t
		m := toolreg.ToolManifest{Name: t.Name, Domain: "mcp",
			CapabilitiesTag: []string{"mcp", "source:" + t.Source}, AllowWorkNode: t.WorkComputers, MutatesExternal: !t.ReadOnly,
			SourceID: t.Source, AllowedMachines: t.AllowedMachines}
		if t.Builtin {
			m.CapabilitiesTag = append(m.CapabilitiesTag, "source_builtin")
		}
		manifests = append(manifests, m)
		asks[t.Name] = policy.Asks(t.Name, m.Labels())
	}
	return toolreg.Dynamic(manifests, tools, func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
		request := mcpsources.Call{Machine: call.MachineID, TargetMachine: call.TargetMachine,
			Session: call.SessionID, Role: call.Role, Arguments: args}
		return s.mcpSources.Invoke(ctx, targets[name], request, asks[name])
	})
}

func (s *Service) extensionCatalog(ctx context.Context, assistant bool) (shared, assistantOnly []proto.Tool) {
	if s.ext != nil {
		return s.ext.AgentTools(i18n.With(ctx, s.lang(ctx)), assistant)
	}
	return nil, nil
}

func (s *Service) mcpTools(ctx context.Context, assistant bool) []proto.Tool {
	role := sessioncap.Worker
	if assistant {
		role = sessioncap.Assistant
	}
	return s.toolRegistry(s.extensionCatalog(ctx, assistant)).Catalog(
		toolreg.Session{Policy: sessioncap.Builtin(role, nil), Knowledge: s.knowledge.Mounted()}, withoutA2A)
}

func (s *Service) toolSession(ctx context.Context, machine, session string, assistant, guestHint bool) (toolreg.ModelSession, error) {
	allowed, guest, err := s.guestOf(ctx, machine, session)
	if err != nil {
		return toolreg.ModelSession{}, err
	}
	role, work := sessioncap.Worker, s.isWorkMachine(machine)
	main := false
	if assistant && !work {
		main = s.fromMainConversation(ctx, ToolCall{MachineID: machine, SessionID: session})
	}
	switch {
	case guest:
		role = sessioncap.Guest
	case guestHint:
		role = ""
	case main:
		// A stale to-do link cannot turn the configured Main into a task leader.
		role = sessioncap.Main
	case s.isLeaderSession(machine, session) || supervision.PreparedCatalog(ctx):
		role = sessioncap.Supervisor
	case assistant && !work:
		role = sessioncap.Assistant
	}
	// A session born with one of the owner's derived roles acts under it; a guest's grant and Main never give way to one.
	var born string
	if !guest && !guestHint && !main {
		if born, err = s.roles.Of(ctx, s.canonical(machine), session); err != nil {
			return toolreg.ModelSession{}, err
		}
	}
	policy, _, unread := s.ownerPolicy(ctx)
	derived := policy.Derived(born)
	if derived != nil && derived.Extends == sessioncap.KindGuest && role == sessioncap.Worker {
		role = sessioncap.Guest
	}
	var contributions func() []json.RawMessage
	if source, ok := s.ext.(interface {
		RoleProfiles(context.Context) []json.RawMessage
	}); ok {
		contributions = func() []json.RawMessage { return source.RoleProfiles(ctx) }
	}
	canonicalMachine := s.canonical(machine)
	access, err := sessioncap.LoadToolAccess(identity.HomeDir(), sessioncap.Session{Machine: canonicalMachine, ID: session},
		role, allowed, assistant, work, contributions)
	if skipped := access.Skipped(); skipped != nil {
		s.logf("roles: left out: %v", skipped)
	}
	var inboxRef string
	if role != "" {
		kind := s.conversationKind(ctx, machine, session, role)
		access.Policy = access.Policy.ForKind(kind)
		switch {
		case role == sessioncap.Worker && sessioncap.InboxRole(born):
			inboxRef = "session:" + canonicalMachine + "/" + session
			access.Policy = access.Policy.Under(policy.For(kind)).InboxWorker(born == "inbox:read_only")
		case born == "":
			if policy != nil {
				access.Policy = access.Policy.Under(policy.For(kind.Policy()))
			}
		case derived != nil && derived.Extends == kind:
			access.Policy = access.Policy.Under(derived)
		default: // the role is gone, or is no longer a variation of what this session is
			access.Policy = access.Policy.Under(sessioncap.Gone())
		}
	}
	err = errors.Join(err, unread)
	return toolreg.ModelSession{
		Session: toolreg.Session{Policy: access.Policy, MachineID: canonicalMachine, RemoteSources: access.Policy.Owner().RemoteSources(),
			Knowledge: s.knowledge.Mounted(), WorkNode: work, ExtensionTags: access.ExtensionTags},
		Call:   toolreg.CallContext{MachineID: machine, SessionID: session, Role: string(role), Assistant: access.Assistant, InboxRef: inboxRef},
		Custom: access.Custom(),
	}, err
}

// conversationKind is what the disclosure table and the owner's tool policy key a conversation of role by.
func (s *Service) conversationKind(ctx context.Context, machine, session string, role sessioncap.Role) sessioncap.Kind {
	if role != sessioncap.Assistant {
		return sessioncap.Kind(role)
	}
	if _, chat := s.roomAgent.RoomOf(session); chat {
		return sessioncap.KindRoom
	}
	if s.dispatchConversationClass(ctx, machine, session) == dispatchClassScheduled {
		return sessioncap.KindScheduled
	}
	return sessioncap.KindAssistant
}

// Discovery with a cursor must distinguish a denied/empty list from a failed
// state read. Otherwise the failed list is cached until an unrelated link changes.
func (s *Service) sessionMCPToolsChecked(ctx context.Context, machine, session string, assistant, guestHint bool) ([]proto.Tool, bool, error) {
	if s.recordedInbox(ctx, machine, session) || s.sessionDeleted(ctx, machine, session) {
		return []proto.Tool{}, false, nil
	}
	if session != "" {
		if err := s.ensureTodosLoaded(ctx); err != nil {
			return nil, false, err
		}
	}
	if session != "" && !guestHint && !assistant && !s.isWorkMachine(machine) && !s.isLeaderSession(machine, session) {
		var err error
		ctx, err = supervision.WithPreparedCatalog(ctx, s.todoDB(), s.canonical(machine), session)
		if err != nil {
			return nil, false, err
		}
	}
	meta, err := s.toolSession(ctx, machine, session, assistant && s.assistantDiscovery(ctx, machine, session), guestHint)
	if err != nil {
		return nil, false, err
	}
	return s.sessionMCPToolsForMeta(ctx, meta)
}

func (s *Service) sessionMCPToolsForMeta(ctx context.Context, meta toolreg.ModelSession) ([]proto.Tool, bool, error) {
	machine, session := meta.Call.MachineID, meta.Call.SessionID
	var shared, own []proto.Tool
	role := sessioncap.Role(meta.Call.Role)
	policy := meta.Session.Policy.(sessioncap.Policy)
	if !meta.Session.WorkNode && role != "" && (role != sessioncap.Supervisor || policy.Widens()) {
		shared, own = s.extensionCatalog(ctx, meta.Call.Assistant)
	}
	if role == sessioncap.Supervisor && !supervision.PreparedCatalog(ctx) {
		if _, _, active := s.leaderTask(ctx, machine, session); !active {
			return nil, false, nil
		}
	}
	ranked := meta.Call.Assistant && role != sessioncap.Guest
	a2a := role == sessioncap.Main || role == sessioncap.Assistant || role == sessioncap.Worker && !meta.Session.WorkNode && s.agents.Discoverable(ctx, agents.Ref{Machine: s.canonical(machine), Session: session})
	var denied map[string]bool
	if (ranked || role == sessioncap.Supervisor || policy.Widens()) && (machine != "" || session != "") {
		denied = s.guard.DeniedForDiscovery(ctx, machine, session)
	}
	registry, err := s.sourceToolRegistry(ctx, shared, own, policy)
	if err != nil {
		return nil, false, err
	}
	tools := registry.Catalog(meta.Session, func(m toolreg.ToolManifest) bool {
		return !denied[m.Name] && (m.Domain != "a2a" || a2a)
	})
	if capture := dispatchguard.CaptureFrom(ctx); capture != nil {
		capture.Disabled = registry.DisabledNames(meta.Session)
	}
	return s.withToolLoading(ctx, registry, tools, policy, s.conversationKind(ctx, machine, session, role)), ranked, nil
}

func withoutA2A(m toolreg.ToolManifest) bool { return m.Domain != "a2a" }

// The existing node entry supplies the untrusted guest hint separately from mcpCall.
func (s *Service) guestRefuses(ctx context.Context, machine, session, name string, guestHint bool) (proto.ToolResult, bool) {
	_, guest, err := s.guestOf(ctx, machine, session)
	if err != nil {
		s.logf("mcp call %s: %v", name, err)
		return proto.TextResult("tool unavailable for the moment: "+name, true), true
	}
	if !guest && guestHint {
		return proto.TextResult(toolreg.Unknown(name).Error(), true), true
	}
	return proto.ToolResult{}, false
}

// mcpCall runs one: a connector's, Cua's or ego's at the hub (it says whether it is one of them), else the
// assistant's own (for its conversations).
func (s *Service) mcpCall(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) proto.ToolResult {
	res := s.mcpCallRun(ctx, machine, session, name, args, assistant)
	s.recordToolCall(ctx, tooluse.Call{Tool: compat.Tool(name), Runtime: tooluse.WorkerRuntime, Args: args}, res, assistant)
	return res
}

func (s *Service) mcpCallRun(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) proto.ToolResult {
	if s.recordedInbox(ctx, machine, session) || s.sessionDeleted(ctx, machine, session) {
		return proto.TextResult(i18n.T(i18n.En, "rpc-errors.retired_inbox"), true)
	}
	if session != "" {
		if err := s.ensureTodosLoaded(ctx); err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
	}
	meta, err := s.toolSession(ctx, machine, session, assistant, false)
	if err != nil {
		s.logf("mcp call %s: %v", name, err)
		return proto.TextResult("tool unavailable for the moment: "+name, true)
	}
	policy := meta.Session.Policy.(sessioncap.Policy)
	ctx = readview.WithAccess(ctx, policy.ReadAccess())
	role := sessioncap.Role(meta.Call.Role)
	if assistant && role != sessioncap.Supervisor && !meta.Session.WorkNode && !s.assistantCaller(ctx, machine, session) {
		return proto.TextResult(i18n.T(i18n.En, "assistant-privacy.assistant_denied"), true)
	}
	var shared, assistantOnly []proto.Tool
	if meta.Custom && len(meta.Session.ExtensionTags) > 0 {
		shared, assistantOnly = s.extensionCatalog(ctx, meta.Call.Assistant)
		meta.Session.ExtensionTags = nil // custom tag rules use each live declaration's tags
	} else if policy.Owner() != nil && !meta.Session.WorkNode && role != "" {
		// The owner's tool policy selects a tool by its own labels: a refusal says so, and a grant reaches a role that
		// has no extension tools.
		shared, assistantOnly = s.extensionCatalog(ctx, meta.Call.Assistant)
	}
	registry, err := s.sourceToolRegistry(ctx, shared, assistantOnly, policy)
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	if meta.Session.WorkNode && role == sessioncap.Worker {
		if _, allowed := registry.Resolve(meta.Session, name); !allowed {
			if registry.OwnerDisabled(meta.Session, name) {
				return proto.TextResult(toolreg.Disabled(name).Error(), true)
			}
			return proto.TextResult(i18n.T(i18n.En, "assistant-privacy.tool_denied"), true)
		}
	}
	var own toolreg.Handler
	switch {
	case meta.Call.Assistant:
		own = s.invokeAssistant
	case role != sessioncap.Supervisor:
		own = s.granted(registry, meta) // an assistant tool the owner's tool policy gave an Agent
	}
	entry, offered := registry.Resolve(meta.Session, name)
	cause, err := s.causal.ForToolCall(ctx, s.canonical(meta.Call.MachineID), meta.Call.SessionID)
	if err != nil {
		return proto.TextResult(i18n.T(i18n.En, "assistant-causality.state_unavailable"), true)
	}
	cause = causality.Join(causality.FromContext(ctx), cause)
	ctx = causality.WithContext(ctx, cause)
	// Service.Tool and granted run the assistant's tools: they weigh the assistant's ceilings and then the owner's tool
	// policy, so that the owner is never asked about a call that is refused anyway.
	weighed := own != nil && slices.Contains(entry.CapabilitiesTag, "assistant")
	scopedPlan := role == sessioncap.Supervisor && compat.Tool(name) == "task_plan"
	if offered && weighed {
		if err := s.assistantCeilings(ctx, ToolCall{Name: compat.Tool(name), MachineID: meta.Call.MachineID, SessionID: meta.Call.SessionID}); err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
	} else if offered && scopedPlan {
		if err := s.guard.Refusal(ctx, meta.Call.MachineID, meta.Call.SessionID, "task_plan"); err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
	}
	// The hooks judge a call that can run before any card asks about it, so a card shows what would run.
	hooked, judged := s.judgedCall(ctx, registry, meta, name, args)
	hooked.Causal = cause
	var verdict hookengine.Verdict
	if judged {
		if verdict, err = s.lifecycleHooks.BeforeTool(ctx, hooked, s.askHook(meta, hooked.Name)); err != nil {
			return proto.TextResult(err.Error(), true)
		}
		if !bytes.Equal(verdict.Args, args) {
			args = verdict.Args
			ctx = devicewire.WithSourcePermission(ctx, proto.SourcePermission{}) // it vouched for other arguments
		}
	}
	call := ToolCall{Name: name, MachineID: meta.Call.MachineID, SessionID: meta.Call.SessionID, Arguments: args}
	target, _ := meta.Session.Target(entry.ToolManifest)
	fence := causalToolFence{class: compat.Tool(name), mutates: !offered || entry.MutatesExternal, target: target}
	// The approved specialist may file only versions delivered to it. Its view enforces
	// this after hook rewrites, without granting authority over other Inbox items.
	if meta.Call.InboxRef != "" && offered && entry.Domain == "inbox" {
		fence.mutates = false
	}
	if !offered || entry.Domain == "extension" || entry.Domain == "mcp" || scopedPlan {
		fence.class = ""
	}
	if !offered {
		_, callable, disabled := s.unlistedToolTags(registry, meta.Session, name)
		if disabled {
			fence.unavailable = toolreg.Disabled(name)
		} else if !callable {
			fence.unavailable = registry.Refusal(meta.Session, name)
		}
	}
	// The assistant handlers and the broker apply their own ordinary policy.
	ctx, err = s.authorizeTool(ctx, registry, meta, call, fence, !weighed && entry.Domain != "mcp")
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	started := time.Now()
	result, err := registry.Invoke(ctx, meta.Session, meta.Call, name, args, s.invokeExtension, own)
	s.traceMessage(meta, compat.Tool(name), err != nil || result.IsError, time.Since(started))
	if judged {
		return s.lifecycleHooks.AfterTool(ctx, hooked, verdict, toolreg.Result(result, err))
	}
	return toolreg.Result(result, err)
}

type causalToolCheck struct{ Machine, Session, Name, Arguments string }
type causalToolCheckKey struct{}

type causalToolFence struct {
	class       string
	mutates     bool
	target      string
	unavailable error
}

func (s *Service) hasCausalApproval(ctx context.Context, machine, session, name string, args json.RawMessage) bool {
	approved, ok := ctx.Value(causalToolCheckKey{}).(causalToolCheck)
	return ok && approved == (causalToolCheck{s.canonical(machine), session, compat.Tool(name), string(args)})
}

func (s *Service) authorizeTool(ctx context.Context, registry toolreg.Registry, meta toolreg.ModelSession, call ToolCall, fence causalToolFence, applyPolicy bool) (context.Context, error) {
	ctx, err := s.authorizeCausalTool(ctx, call, fence)
	if err != nil || !applyPolicy {
		return ctx, err
	}
	asked, err := s.policyGate(ctx, registry, meta, call)
	if err != nil || !asked {
		return ctx, err
	}
	return s.authorizeCausalTool(ctx, call, fence)
}

func (s *Service) authorizeCausalTool(ctx context.Context, call ToolCall, fence causalToolFence) (context.Context, error) {
	checked := causalToolCheck{s.canonical(call.MachineID), call.SessionID, compat.Tool(call.Name), string(call.Arguments)}
	latest, err := s.causal.ForToolCall(ctx, checked.Machine, checked.Session)
	if err != nil {
		return ctx, i18n.Err("assistant-causality.state_unavailable")
	}
	cause := causality.Join(causality.FromContext(ctx), latest)
	ctx = causality.WithContext(ctx, cause)
	if fence.class == "persona_settings" {
		var a struct {
			Key, Action string
			DryRun      bool `json:"dry_run"`
		}
		if json.Unmarshal(call.Arguments, &a) == nil && a.Key == mcpsources.Key && a.Action == "probe" &&
			(!s.fromMainConversation(ctx, call) || !s.mcpOnboardingOwner(ctx, call) || approvalops.Settings(ctx) == approvalops.OwnerOnly) {
			return ctx, errors.New("owner_turn_required")
		}
		// Preview the approval a real write would need, even after the fence allows the preview.
		if cause.Trust == hookwire.TrustExternalUntrusted && a.DryRun {
			ctx = approvalops.WithSettingsMode(ctx, approvalops.OwnerOnly)
		}
	}
	if cause.Trust != hookwire.TrustExternalUntrusted {
		return ctx, nil
	}
	if fence.unavailable != nil {
		return ctx, fence.unavailable
	}
	if fence.class != "persona_settings" && s.fullAccess(ctx, checked.Machine, checked.Session) {
		return ctx, nil
	}
	if approved, _ := ctx.Value(causalToolCheckKey{}).(causalToolCheck); approved == checked {
		return ctx, nil
	}
	if fence.class == "a2a_send" {
		var target agents.Ref
		if json.Unmarshal(call.Arguments, &target) == nil && assistantwire.IsPeerAddress(target.Session) {
			fence.class, fence.mutates = "", true
		}
	}
	switch s.roomAgent.Rights(call.SessionID, cause, fence.class, call.Arguments) { // a colleague's words are behind it
	case roomagent.Pass:
		return ctx, nil
	case roomagent.AskOwner:
		fence.class, fence.mutates = "", true
	}
	args := i18n.Args{"tool": call.Name}
	refuse := func(reason string) error { return i18n.Err("assistant-causality."+reason, args) }
	switch causality.Fence(cause, fence.class, call.Arguments, fence.mutates, checked.Session != "" && s.elicitationReachable()) {
	case hookwire.Deny:
		return ctx, refuse("owner_offline")
	case hookwire.AskOwner:
		if fence.class == "persona_settings" && s.asksOwnerItself(call.Arguments) {
			return approvalops.WithSettingsMode(ctx, approvalops.OwnerOnly), nil // one card, its handler's (waitPreparedCard)
		}
		// AskOwner routes straight to the owner and disables the Main and
		// Always shortcuts. The card is single-use and stays on owner clients.
		input := json.RawMessage(redact.Strict(string(call.Arguments), redactedMark))
		if !json.Valid(input) {
			input, _ = json.Marshal(string(input))
		}
		askCtx := ctx
		summary := i18n.T(s.lang(ctx), "assistant-causality.approval", args)
		if fence.target != "" {
			summary += "\n" + i18n.T(s.lang(ctx), "assistant-mcp_sources.card_machine", i18n.Args{"machine": s.machineName(fence.target)})
		}
		if fence.class == "persona_settings" {
			input, summary = settingsFenceCard(call.Arguments, input, summary)
			askCtx = approvalops.WithSettingsMode(ctx, approvalops.OwnerOnly)
		}
		r, err := s.askHub(askCtx, proto.Interaction{MachineID: call.MachineID, SessionID: call.SessionID,
			Kind: proto.IxPermission, ToolName: call.Name, ToolInput: input, Private: true, HookRoute: string(hookwire.AskOwner),
			Summary: summary})
		switch {
		case errors.Is(err, errLiveOwnerGrant):
			return ctx, err
		case err != nil:
			s.logf("causality: ask the owner about %s: %v", call.Name, err)
			return ctx, refuse("owner_offline")
		case r.UserDenied():
			return ctx, refuse("owner_denied")
		case !r.UserAllowed():
			return ctx, refuse("owner_timeout")
		}
		return context.WithValue(ctx, causalToolCheckKey{}, checked), nil
	}
	return ctx, nil
}

// asksOwnerItself reports a persona_settings write that would be asked for on its handler's own owner card too, which
// says what changes: the tool policy, hooks, MCP sources, a lego_bundle of those, managed launchers and a model
// binding's bypassPermissions.
// Those handlers take that card for every change they make on untrusted turns, so the fence leaves the
// approval to it instead of asking twice. A write added to one of them must take its card on such a call too.
func (s *Service) asksOwnerItself(args json.RawMessage) bool {
	var a struct {
		Action, Key string
		Value       json.RawMessage
		DryRun      bool `json:"dry_run"`
	}
	if json.Unmarshal(args, &a) != nil || a.DryRun { // a dry run raises no card of its own
		return false
	}
	if a.Key == "" && a.Action == "revert" { // the token names the owner, as the settings dispatch reads it
		return s.toolPolicy.Owns(a.Value) || s.hookRules.Owns(a.Value) || s.mcpSources.Owns(a.Value) || s.legoBundle.Owns(a.Value)
	}
	switch a.Key {
	case bricks.Key, bricks.HooksKey, mcpsources.Key:
		return slices.Contains([]string{"set", "add", "remove", "revert", "import"}, a.Action)
	case bricks.BundleKey:
		return a.Action == "set" || a.Action == "revert"
	case "launchers": // sync and restore have no card; an import without an alias only lists
		var v struct{ Alias string }
		return a.Action == "add" || a.Action == "set" || a.Action == "remove" ||
			a.Action == "import" && json.Unmarshal(a.Value, &v) == nil && strings.TrimSpace(v.Alias) != ""
	}
	var v struct {
		PermissionMode string `json:"permission_mode"`
	}
	return a.Action == "set" && json.Unmarshal(a.Value, &v) == nil && v.PermissionMode == proto.ModeBypass &&
		slices.ContainsFunc(modelPurposes, func(p ModelPurpose) bool { return a.Key == "models."+p.ID })
}

// settingsFenceCard is what the fence's own card shows for a settings write without a card of its own: after the
// question, the action and the setting by name, then the new value with secrets masked (a revert's is the value its
// token restores). input is the redacted arguments, where the name "key" reads as a secret's and is put back.
func settingsFenceCard(args, input json.RawMessage, question string) (json.RawMessage, string) {
	var a struct {
		Action, Key, ID string
		Value           json.RawMessage
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &a) != nil || json.Unmarshal(input, &fields) != nil {
		return input, question
	}
	if a.Action == "revert" {
		if key, value, err := settings.RevertOf(a.Value); err == nil {
			a.Key, a.Value = key, value
		}
	}
	name := redact.Text(a.Key, redactedMark)
	change := strings.Join(strings.Fields(a.Action+" "+name+" "+redact.Text(a.ID, redactedMark)), " ")
	if value := string(a.Value); value != "" && value != "null" {
		var text string
		if json.Unmarshal(a.Value, &text) == nil {
			value = text
		}
		change += "\n" + redact.Strict(value, redactedMark)
	}
	if fields["key"] != nil {
		fields["key"], _ = json.Marshal(name)
		input, _ = json.Marshal(fields)
	}
	return input, question + "\n\n" + change
}

func (s *Service) invokeExtension(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	if s.ext != nil {
		if s.ext.ConnectorTool(name) {
			ctx = connector.WithCallContext(ctx, s.connectorCallContext(ctx, call.SessionID))
		}
		if res, handled := s.ext.CallTool(ctx, call.MachineID, call.SessionID, name, args, call.Assistant); handled {
			return res, nil
		}
	}
	return proto.ToolResult{}, toolreg.ErrNotOffered
}

func (s *Service) invokeAssistant(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	return s.Tool(ctx, ToolCall{Name: name, Arguments: args, MachineID: call.MachineID, SessionID: call.SessionID}), nil
}

// granted runs an assistant tool the owner's tool policy gave a conversation that is not the assistant's, under the
// ceilings every assistant call passes and then the policy.
func (s *Service) granted(registry toolreg.Registry, meta toolreg.ModelSession) toolreg.Handler {
	return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
		own := ToolCall{Name: name, MachineID: call.MachineID, SessionID: call.SessionID, Arguments: args}
		if err := s.assistantCeilings(ctx, own); err != nil {
			return proto.ToolResult{}, err
		}
		entry, ok := registry.Builtin(name)
		if !ok {
			return proto.ToolResult{}, toolreg.Unknown(name)
		}
		fence := causalToolFence{class: compat.Tool(name), mutates: entry.MutatesExternal}
		ctx, err := s.authorizeTool(ctx, registry, meta, own, fence, true)
		if err != nil {
			return proto.ToolResult{}, err
		}
		return entry.Invoke(s.callerContext(ctx, own), call, args)
	}
}

// unlistedToolTags resolves a connector tool that is callable by name only.
func (s *Service) unlistedToolTags(registry toolreg.Registry, session toolreg.Session, name string) ([]string, bool, bool) {
	if s.ext == nil || !s.ext.ConnectorTool(name) {
		return nil, false, false
	}
	return registry.Unlisted(session, name)
}

// policyGate reports whether the ordinary policy approval path ran.
func (s *Service) policyGate(ctx context.Context, registry toolreg.Registry, meta toolreg.ModelSession, call ToolCall) (bool, error) {
	policy := meta.Session.Policy.(sessioncap.Policy)
	name := call.Name
	tags := registry.Tags(name)
	if _, allowed := registry.Resolve(meta.Session, name); !allowed {
		var callable, disabled bool
		tags, callable, disabled = s.unlistedToolTags(registry, meta.Session, name)
		if disabled {
			s.tracePolicy(ctx, meta, name, assistantwire.WiringOutcomeDenied, 0)
			return false, toolreg.Disabled(name)
		}
		if !callable {
			return false, nil
		}
	}
	if !policy.Asks(name, tags) || s.hasCausalApproval(ctx, call.MachineID, call.SessionID, name, call.Arguments) {
		return false, nil
	}
	started := time.Now()
	err := s.toolPolicy.Confirm(ctx, call, name, call.Arguments)
	outcome := assistantwire.WiringOutcomeAllowed
	if err != nil {
		outcome = assistantwire.WiringOutcomeDenied
	}
	s.tracePolicy(ctx, meta, name, outcome, time.Since(started))
	return true, err
}

// traceMessage records what became of a message to another Agent: the tool's name, never its words.
func (s *Service) traceMessage(meta toolreg.ModelSession, name string, failed bool, took time.Duration) {
	if name != "a2a_send" && name != "a2a_create" {
		return
	}
	outcome := assistantwire.WiringOutcomeSent
	if failed {
		outcome = assistantwire.WiringOutcomeFailed
	}
	s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainA2A, SourceID: name, Event: "AgentMessage",
		Plane: string(hookwire.Manager), Stage: "send", Session: meta.Call.SessionID, Outcome: outcome, DurationMS: took.Milliseconds()})
}

// tracePolicy records what became of a call the owner's tool policy held: the tool's name, never its arguments.
func (s *Service) tracePolicy(ctx context.Context, meta toolreg.ModelSession, name, outcome string, took time.Duration) {
	_, _, revision, _ := s.toolPolicy.InForce(ctx)
	s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainTool, SourceID: name, Event: "PreToolCall",
		Plane: string(hookwire.Manager), PolicyRevision: revision, Stage: "policy", Session: meta.Call.SessionID, Outcome: outcome,
		DurationMS: took.Milliseconds()})
}

func (s *Service) bindTool(m toolreg.ToolManifest) toolreg.Handler {
	switch m.Domain {
	case "tooldocs":
		return s.toolInfoTool
	case "knowledge":
		return s.knowledgeTool
	case "secrets":
		return func(ctx context.Context, call toolreg.CallContext, _ string, args json.RawMessage) (proto.ToolResult, error) {
			return s.toolSecretStore(ctx, call.MachineID, call.SessionID, args), nil
		}
	case "conditions":
		return s.conditionTool
	case "inbox":
		return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
			return s.inboxView().ForAgent(call.InboxRef).Tool(ctx, name, args)
		}
	case "decisions":
		return s.decisionTool
	case "rooms":
		return s.roomTool
	case "rollover":
		return s.rolloverTool
	case "a2a":
		return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
			ctx = s.roomAgentScope(ctx, call.SessionID)
			return s.agents.Tool(ctx, agents.Ref{Machine: s.canonical(call.MachineID), Session: call.SessionID}, name, args), nil
		}
	case "supervision":
		return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
			return s.agentTool(ctx, call.MachineID, call.SessionID, name, args), nil
		}
	case "settings":
		return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
			return s.toolPersonaSettings(ctx, ToolCall{Name: name, MachineID: call.MachineID, SessionID: call.SessionID, Arguments: args}, args), nil
		}
	}
	handler := assistantHandlers[m.Name]
	return func(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
		machine, self := call.MachineID, call.SessionID
		if call.Role == string(sessioncap.Supervisor) {
			if name == "task_review" {
				return s.leaderTaskReview(ctx, machine, self, args), nil
			}
			return s.leaderScopedTool(ctx, machine, self, name, args), nil
		}
		ctx = s.withTurn(ctx, self)
		if name == "todo_get" {
			return s.toolTodoGetResult(ctx, machine, self, args, true)
		}
		return handler(s, ctx, machine, self, args)
	}
}

// roomTool answers a conversation's tools of the chats shared with colleagues (assistant/rooms/roomagent).
func (s *Service) roomTool(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	text, err := s.roomAgent.Tool(ctx, call.SessionID, name, args)
	return proto.TextResult(text, false), err
}

// knowledgeTool answers a session's knowledge tools: only the main conversation writes the owner's rules,
// reads and knowledge debt are tracked per session, and disputes on standing rule pages route up via supervision.
func (s *Service) knowledgeTool(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	identity := call.MachineID + "\x00" + call.SessionID
	server := s.knowledge.Session(identity)
	if call.Role == string(sessioncap.Main) {
		server = s.knowledge.Owner(identity)
	}
	v, callErr := server.Call(ctx, name, args)
	text, failed := knowledgemcp.FormatResult(v, callErr)
	canonMachine := s.canonical(call.MachineID)
	switch name {
	case "knowledge_read":
		if doc, ok := v.(engine.Document); ok && !failed {
			s.knowledge.NoteRead(ctx, canonMachine, call.SessionID, doc.Ref, doc.NeedsUpdate)
		}
	case "knowledge_search":
		if res, ok := v.(engine.Results); ok && !failed && res.TopHit == nil {
			s.knowledge.NoteEmptySearch(canonMachine, call.SessionID)
		}
	case "knowledge_patch":
		if change, ok := v.(engine.ChangeResult); ok && change.Commit != "" {
			s.knowledge.NoteFixed(canonMachine, call.SessionID, change.Ref)
			if change.DisputedRule != nil && call.Role != string(sessioncap.Main) {
				s.reportRuleDispute(ctx, call, *change.DisputedRule)
			}
		}
	case "knowledge_create":
		if change, ok := v.(engine.ChangeResult); ok && change.Commit != "" {
			s.knowledge.NoteCreated(canonMachine, call.SessionID)
		}
	}
	return proto.TextResult(text, failed), nil
}

// reportRuleDispute escalates a dispute recorded on a standing rule page through supervision -> Main.
func (s *Service) reportRuleDispute(ctx context.Context, call toolreg.CallContext, d engine.RuleDispute) {
	if call.SessionID == "" {
		return
	}
	payload := map[string]any{
		"kind":     upReportQuestion,
		"text":     fmt.Sprintf("Rule disputed (%s): %q — %s. Only the owner may change a standing rule; escalate to Main for the owner's decision.", d.Page, d.Rule, d.Note),
		"evidence": []string{d.Page},
	}
	if s.isLeaderSession(call.MachineID, call.SessionID) {
		if seat, _, ok := s.leaderTask(ctx, call.MachineID, call.SessionID); ok {
			payload["todo_id"] = seat.ID
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if _, err := s.reportToSupervisor(ctx, call.MachineID, call.SessionID, raw, time.Now()); err != nil && !errors.Is(err, errNoSupervisor) {
		s.logf("knowledge: route rule dispute on %s: %v", d.Page, err)
	}
}

// ownerRecords are the owner's answers to cards, which a rule's quote may name, and their About me.
type ownerRecords struct{ s *Service }

func (o ownerRecords) Card(ctx context.Context, id string) (string, bool, error) {
	d, err := o.s.decisions.Get(ctx, id)
	if err != nil {
		return "", false, err
	}
	answer, answered := decisions.OwnerAnswer(d)
	return answer, answered, nil
}

func (o ownerRecords) AboutMe(ctx context.Context) string { return o.s.notes(ctx) }

// ruleLines are the main conversation's lines about changes of the owner's rules, in its feed.
type ruleLines struct{ s *Service }

func (l ruleLines) Add(ctx context.Context, change engine.RuleChange) error {
	_, err := l.s.appendFeed(ctx, l.s.settings(ctx).Main, feedRule, "", change)
	return err
}

func (l ruleLines) AddMemory(ctx context.Context, change engine.MemoryChange) error {
	_, err := l.s.appendFeed(ctx, l.s.settings(ctx).Main, feedMemory, "", change)
	return err
}

func (l ruleLines) Line(ctx context.Context, id string) (engine.RuleChange, bool, error) {
	var change engine.RuleChange
	it, err := l.s.feedItem(ctx, id)
	if err != nil || it == nil || it.Kind != feedRule || it.Ref != "" {
		return change, false, cmp.Or(err, errors.New("there is no such rule change"))
	}
	if err := json.Unmarshal(it.Body, &change); err != nil {
		return change, false, err
	}
	undone, err := l.s.feedByRef(ctx, id, []string{feedRule}, 1)
	return change, len(undone) > 0, err
}

func (l ruleLines) AddUndo(ctx context.Context, id string, change engine.RuleChange) error {
	it, err := l.s.feedItem(ctx, id)
	if err != nil || it == nil {
		return cmp.Or(err, errors.New("there is no such rule change"))
	}
	change.Action, change.Pages = "undone", nil
	_, err = l.s.appendFeed(ctx, it.Conversation, feedRule, id, change)
	return err
}

// knowledgeMemory keeps the knowledge store's reads, what sessions were told of the rules and the owner's typed words.
type knowledgeMemory struct{ s *Service }

type knowledgeMemoryStore interface {
	PutKnowledgeRead(ctx context.Context, machine, session, page string, at time.Time) error
	KnowledgeReadsWithToldSince(ctx context.Context, since time.Time) ([]managerstore.KnowledgeReadWithTold, error)
	KnowledgeReadsBySession(ctx context.Context, machine, session string) ([]string, error)
	KnowledgeTold(ctx context.Context, session string) ([]byte, error)
	PutKnowledgeTold(ctx context.Context, session string, told []byte, at time.Time) error
	PutOwnerWords(ctx context.Context, words string, at time.Time) error
	OwnerWordsSince(ctx context.Context, since time.Time) ([]string, error)
}

func (k knowledgeMemory) PutKnowledgeRead(ctx context.Context, machine, session, page string, at time.Time) error {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.PutKnowledgeRead(ctx, machine, session, page, at)
	}
	return nil
}

func (k knowledgeMemory) KnowledgeReadsWithToldSince(ctx context.Context, since time.Time) ([]knowledge.ReadRecord, error) {
	st, ok := k.s.store().(knowledgeMemoryStore)
	if !ok {
		return nil, nil
	}
	rows, err := st.KnowledgeReadsWithToldSince(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]knowledge.ReadRecord, len(rows))
	for i, r := range rows {
		out[i] = knowledge.ReadRecord{MachineID: r.MachineID, SessionID: r.SessionID, Page: r.Page, ReadAt: r.ReadAt, Told: r.Told}
	}
	return out, nil
}

func (k knowledgeMemory) KnowledgeReadsBySession(ctx context.Context, machine, session string) ([]string, error) {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.KnowledgeReadsBySession(ctx, machine, session)
	}
	return nil, nil
}

func (k knowledgeMemory) KnowledgeTold(ctx context.Context, session string) ([]byte, error) {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.KnowledgeTold(ctx, session)
	}
	return nil, nil
}

func (k knowledgeMemory) PutKnowledgeTold(ctx context.Context, session string, told []byte, at time.Time) error {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.PutKnowledgeTold(ctx, session, told, at)
	}
	return nil
}

func (k knowledgeMemory) PutOwnerWords(ctx context.Context, words string, at time.Time) error {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.PutOwnerWords(ctx, words, at)
	}
	return nil
}

func (k knowledgeMemory) OwnerWordsSince(ctx context.Context, since time.Time) ([]string, error) {
	if st, ok := k.s.store().(knowledgeMemoryStore); ok {
		return st.OwnerWordsSince(ctx, since)
	}
	return nil, nil
}

func (s *Service) toolDocsStore() *tooldocs.Store {
	if s.toolDocs != nil {
		return s.toolDocs
	}
	return tooldocs.New(tooldocs.Options{LocalDir: filepath.Join(identity.HomeDir(), "tool_docs")})
}

func (s *Service) toolInfoTool(ctx context.Context, call toolreg.CallContext, _ string, args json.RawMessage) (proto.ToolResult, error) {
	var req tooldocs.Request
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return proto.TextResult("tool_info: "+err.Error()+`; pass {"name": "<tool>"} and optional {"topic": "<topic>"}`, true), nil
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return proto.TextResult(`tool_info: unexpected trailing input; pass {"name": "<tool>"} and optional {"topic": "<topic>"}`, true), nil
	}
	name := strings.TrimSpace(req.Name)
	if name != "" {
		if bare, ok := compat.PersonaTool(name); ok {
			name = bare
		} else {
			name = compat.MCPCallToolName(name)
		}
		req.Name = name
	}
	meta, err := s.toolSession(ctx, call.MachineID, call.SessionID, call.Assistant, false)
	if err != nil {
		return proto.TextResult(i18n.English(err), true), nil
	}
	lookupCtx, capture := dispatchguard.WithCapture(ctx)
	tools, _, err := s.sessionMCPToolsForMeta(lookupCtx, meta)
	if err != nil {
		return proto.TextResult(i18n.English(err), true), nil
	}
	var deferred []string
	for _, t := range tools {
		if t.DeferLoading {
			deferred = append(deferred, t.Name)
		}
	}
	if len(deferred) > 0 {
		tools = append(slices.Clone(tools), mcpserver.PersonaCallDeclaration(deferred))
	}
	text, isErr := s.toolDocsStore().Lookup(tooldocs.Catalog{Tools: tools, Disabled: capture.Disabled}, req)
	return proto.TextResult(text, isErr), nil
}

func (s *Service) isOwnTool(_ context.Context, name string) bool {
	return name == prompts.ToolInfo || slices.Contains(prompts.KnowledgeTools, name) || slices.Contains(toolNames, name) || assistantwire.IsConditionTool(name) || name == rollover.ToolName
}

// assistantLark is what the assistant's machine gets for its skills' commands (proto.AssistantLark): lark-cli's
// settings and rules, and the plugins' command gates (the hub's, app.call hub). The credentials go to the assistant's
// machine only (its process runs them): another personal machine gets otherMachineLark, a work machine nothing.
func (s *Service) assistantLark(ctx context.Context, machine string) (proto.AssistantLark, error) {
	if s.isWorkMachine(machine) || s.ext == nil {
		return proto.AssistantLark{}, nil
	}
	cfg, err := s.ext.AssistantLark(ctx)
	if err != nil || s.sameMachine(machine, s.settings(ctx).MachineID) {
		return cfg, err
	}
	return otherMachineLark(cfg), nil
}

// otherMachineLark is what another personal machine's gate gets for the assistant conversations the manager starts
// there (a Lark /agent placed on it, #5479): the rules and lark-cli's name, so its lark-cli calls go by lark-cli's own
// risk levels instead of all being confirmed. Not the command gates (their credentials) nor the extensions' MCP
// servers, and not the profile, which names one in the manager computer's lark-cli: that machine uses its lark-cli's
// default profile, and an absolute bin is looked up there by its base name.
func otherMachineLark(cfg proto.AssistantLark) proto.AssistantLark {
	out := proto.AssistantLark{Rules: cfg.Rules}
	if cfg.CLI != nil {
		out.CLI = &proto.LarkCLI{Bin: cfg.CLI.Bin}
		if out.CLI.Bin != "" {
			out.CLI.Bin = filepath.Base(out.CLI.Bin)
		}
	}
	return out
}

// assistantSummary is the text a gated command's card shows, as its plugin names what the ids are; false: none.
func (s *Service) assistantSummary(ctx context.Context, tool, summary string) (string, bool) {
	if tool == "" {
		return summary, false
	}
	if s.ext == nil {
		return summary, false
	}
	return s.ext.AssistantSummary(ctx, tool, summary)
}

type conditionHost struct{ s *Service }

func (s *Service) conditionTool(ctx context.Context, caller toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	if caller.SessionID == "" || caller.Role == string(sessioncap.Guest) {
		return proto.ToolResult{}, errors.New("this session cannot manage conditions or leases")
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return proto.ToolResult{}, err
	}
	h := conditionHost{s}
	owner := h.owner(caller.MachineID, caller.SessionID)
	out, err := s.conditions.Tool(ctx, owner, name, args, conditions.AuthorizeOn(h, owner, caller.Assistant), func() string { return s.hello(ctx).PublicURL }, s.id)
	if err != nil {
		return proto.ToolResult{}, err
	}
	raw, err := json.Marshal(out)
	return proto.TextResult(string(raw), false), err
}

func (h conditionHost) owner(machine, session string) conditions.Ref {
	ref := conditions.Ref{Machine: h.s.canonical(machine), Session: session}
	if t, ok := h.s.openTodoOfAgent(ref.Machine, session); ok {
		ref.Todo, ref.Round = t.ID, conditionRound(t, ref)
	}
	return ref
}

func conditionRound(t Todo, ref conditions.Ref) string {
	for _, a := range t.Agents {
		if a.MachineID == ref.Machine && a.SessionID == ref.Session && a.Active() {
			return conditions.Round(a.LinkedAt, t.ReopenedAt)
		}
	}
	return ""
}

func (h conditionHost) Canonical(machine string) string { return h.s.canonical(machine) }
func (h conditionHost) Trusted(ctx context.Context, machine string) bool {
	return agentMachines{h.s}.Trusted(ctx, machine)
}
func (h conditionHost) Announced(machine, capability string) bool {
	nodes, ok := h.s.physicalDevices().(nodeAnnouncer)
	return ok && nodes.NodeAnnounced(machine, capability)
}

func (h conditionHost) Probe(ctx context.Context, owner conditions.Ref, p conditions.Probe) (proto.ConditionSample, error) {
	if p.Kind != "event" {
		var sample proto.ConditionSample
		err := h.s.call(ctx, p.Machine, proto.MethodConditionProbe, p.ConditionProbe, &sample)
		return sample, err
	}
	status := "missing"
	if p.Subject == "todo_id" {
		t, ok, err := h.s.todo(ctx, p.ID)
		if err != nil {
			return proto.ConditionSample{}, err
		}
		if ok {
			status = "open"
			if t.Supervision != nil {
				status = t.Supervision.ControlPhaseFor(t)
			}
			if t.DoneAt != nil {
				status = "done"
			}
		}
	} else {
		// Older watches stored a qualified id verbatim and defaulted machine to the caller's.
		if strings.Contains(p.ID, "/") {
			if p.Machine == owner.Machine {
				p.Machine = ""
			}
			if err := conditions.AuthorizeOn(h, owner, h.s.assistantCaller(ctx, owner.Machine, owner.Session))(ctx, &p); err != nil {
				return proto.ConditionSample{}, err
			}
		}
		row, ok, err := h.s.sessionNow(ctx, p.Machine, p.ID)
		if err != nil {
			return proto.ConditionSample{}, err
		}
		if ok {
			return conditions.SessionSample(row, p.Target), nil
		}
		if h.s.computerState(p.Machine).state == standingComputerOffline {
			return proto.ConditionSample{}, errUnlisted
		}
		if h.s.sessionDeleted(ctx, p.Machine, p.ID) {
			return proto.ConditionSample{State: "deleted", Matched: p.Target == "finished" || p.Target == "ended" || p.Target == "deleted"}, nil
		}
	}
	return proto.ConditionSample{State: status, Matched: status == p.Target}, nil
}

func (h conditionHost) Alive(ctx context.Context, ref conditions.Ref) bool {
	if h.s.sessionDeleted(ctx, ref.Machine, ref.Session) || h.s.reporterStopped(ctx, ref.Session) {
		return false
	}
	if row, ok := h.s.nodeSession(ref.Machine, ref.Session); ok && (row.Archived || row.TurnErrorKind == proto.TurnErrorStopped) {
		return false
	}
	if ref.Todo == "" {
		return true
	}
	t, ok, err := h.s.todo(ctx, ref.Todo)
	return err != nil || ok && t.DoneAt == nil && conditionRound(t, ref) == ref.Round
}

func (h conditionHost) Refresh(ctx context.Context) { h.s.todosChanged(ctx) }

// GaveUp tells the owner of an Agent that still waits. One whose to-do is supervised is its supervisor's: that has gone on for days.
func (h conditionHost) GaveUp(ctx context.Context, w conditions.Watch) {
	if t, ok := h.s.todoNow(w.Owner.Todo); ok && t.Supervision != nil {
		return
	}
	l := h.s.lang(ctx)
	h.s.push(ctx, Notification{Subtitle: h.s.machineName(w.Owner.Machine), DeviceID: w.Owner.Machine, SessionID: w.Owner.Session,
		Title: i18n.T(l, "assistant-tasks.wake_given_up"), Body: i18n.T(l, "assistant-tasks.wake_given_up_body"), Attention: assistantwire.AttentionFYI})
}

// Failed: ref's latest turn ended in an error no automatic retry takes up (a usage limit waits for its reset), and when.
func (h conditionHost) Failed(_ context.Context, ref conditions.Ref) (time.Time, bool) {
	row, ok := h.s.nodeSession(ref.Machine, ref.Session)
	failed := ok && row.TurnError != "" && !working(row) && !turnErrorTransient(row) && row.TurnErrorKind != proto.TurnErrorUsageLimit
	return supervision.WorkerOccurrenceAt(row), failed
}

// Observed tells the conversation that dispatched an accepted to-do of a change to a link it delivered (artifactwatch).
// The watch ends once the link is merged or closed, or the to-do is gone.
func (h conditionHost) Observed(ctx context.Context, w conditions.Watch, sample proto.ConditionSample) (bool, error) {
	if err := h.s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	t, found := h.s.todoNow(w.Owner.Todo)
	u, ok := artifactwatch.Observe(w.Label, sample)
	if found && ok {
		h.s.signal(superviseSignal{Todo: t.ID, Kind: sigDeliveryUpdate, To: h.s.conversationAbove(ctx, t), Key: u.Key, Detail: u.Detail})
	}
	return !found || u.Terminal, nil
}

func (h conditionHost) WakeReady(ctx context.Context, ref conditions.Ref, early bool) (bool, error) {
	if h.s.rollover.HandingOver(ref.Session) {
		return false, conditions.ErrTargetBusy
	}
	// A session list can concern any computer. Avoid a remote lookup for an unchanged busy target.
	if early {
		if row, ok := h.s.nodeSession(ref.Machine, ref.Session); ok && working(row) {
			return false, conditions.ErrTargetBusy
		}
	}
	row, ok, err := h.s.sessionNow(ctx, ref.Machine, ref.Session)
	if err != nil {
		return false, err
	}
	if !ok || row.Archived || !h.Alive(ctx, ref) {
		return false, nil
	}
	if working(row) {
		return false, conditions.ErrTargetBusy
	}
	if t, ok := h.s.todoNow(ref.Todo); ok && t.Supervision != nil && t.Supervision.ControlPhaseFor(t) == supervision.WaitingHuman {
		return false, conditions.ErrTargetBusy
	}
	return true, nil
}

func (h conditionHost) Wake(ctx context.Context, w conditions.Watch) error {
	ref := w.Owner
	err := h.s.sendOnce(ctx, ref.Machine, sendParamsWithInputID(ref.Session, conditions.WakeMessage(w), cmp.Or(w.WakeID, w.ID)))
	if errors.Is(err, errLogicalPending) {
		return conditions.ErrTargetBusy
	}
	if refusedWith(err, proto.CodeAgentStopped) || refusedWith(err, assistantwire.CodeSendInDoubt) {
		// It ended, or it may have the wake already: no later try goes through. Its to-do is supervised on from here.
		h.s.logf("conditions: wake for %s not sent: %v", w.ID, err)
		return nil
	}
	return err
}

func (s *Service) withConditions(ctx context.Context, t Todo) Todo {
	if s.conditions != nil && t.DoneAt == nil {
		t.Conditions = s.conditions.Task(ctx, t.ID)
	}
	return t
}
