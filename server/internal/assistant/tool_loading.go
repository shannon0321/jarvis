package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// Persona declares up front what the conversation's kind lists (assistant/sessioncap), under the owner's tool policy
// (assistant/bricks), and leaves the rest behind persona_call, unless assistant.load_all_tools is on; a guest declares
// its whole grant. Antigravity takes declarations in rank order within its byte budget. Setting changes wake the MCP
// tool watch.
func (s *Service) withToolLoading(ctx context.Context, registry toolreg.Registry, tools []proto.Tool, policy sessioncap.Policy, kind sessioncap.Kind) []proto.Tool {
	settings, _ := s.settingsLastGood(ctx) // the loading settings are the owner's saved ones: nothing to resolve
	all := kind == sessioncap.KindGuest || settings.LoadAllTools != nil && *settings.LoadAllTools
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	ranks, chosen := policy.Ranks(kind, names, registry.Tags)
	return toolreg.MarkLoading(tools, toolreg.Loading{Ranks: ranks, Chosen: chosen, All: all})
}

// ownerPolicy is the owner's tool policy in force and its revision (0: none). A stored one that cannot be applied
// keeps the last that could. With none known since the start, such a one leaves only the floor, and a store that cannot
// be read is the caller's error: nothing runs unrestricted meanwhile.
func (s *Service) ownerPolicy(ctx context.Context) (*sessioncap.ToolPolicy, int64, error) {
	body, digest, revision, err := s.toolPolicy.InForce(ctx)
	policy, trouble := s.policies.Use(digest, body, err)
	if trouble != nil {
		s.logf("tool_policy: %v", trouble)
	}
	switch {
	case s.policies.Good():
		return policy, revision, nil
	case errors.Is(err, bricks.ErrUnread):
		return nil, 0, err
	}
	return sessioncap.Shut(), revision, nil
}

// newWiring is Settings › Wiring (assistant/wiring) over what this manager holds.
func (s *Service) newWiring() *wiring.Domain {
	return wiring.New(wiring.Dependencies{Clock: scheduleClock{}, Catalog: toolPolicyCompiler{s}, Rules: wiringRules{s},
		Inbox: wiringInbox{s}, Fleet: wiringFleet{s}, Store: s.wiringStore, CardLive: s.wiringCardLive,
		Trace: s.wiringTrace, Changed: s.mcpChanges.notify, HooksChanged: s.hookRules.Moved,
		// The Inbox's retry, once this manager has it.
		InboxRetry: slices.Contains(assistantwire.InboxRoutes, assistantwire.InboxRunRetryRoute),
		Logf:       func(format string, args ...any) { s.logf(format, args...) }})
}

// wiringCardLive says whether a candidate's card can still be answered, as the domain that raised it sees it: the
// tool policy and the stored hooks hold theirs, an MCP source's is the card while it waits.
func (s *Service) wiringCardLive(kind, card string) bool {
	switch kind {
	case managerstore.BrickPolicy:
		return s.toolPolicy.CardLive(card)
	case managerstore.BrickHook:
		return s.hookRules.CardLive(card)
	}
	_, ok := s.pendingIx(card)
	return ok
}

// wiringStore is the wiring's view of the manager's database, nil without one.
func (s *Service) wiringStore() wiring.Store {
	if st, ok := wiringstore.Of(s.store()); ok {
		return st
	}
	return nil
}

// newToolPolicy is persona_settings' tool_policy, its cards raised like any other of the manager's.
func (s *Service) newToolPolicy() *bricks.Domain {
	return bricks.New(bricks.Dependencies{Store: storeOf[bricks.Store](s), Policy: toolPolicyCompiler{s},
		Main: s.fromMainConversation, Approve: s.waitPreparedCard,
		Wait: func(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
			return s.waitCard(ctx, s.ownCard(ctx, ix), nil, cardOfHub)
		},
		Changed: s.mcpChanges.notify, Standing: s.standingTexts, Language: s.lang, Home: identity.HomeDir(), Now: time.Now,
		Random: func() string { return randomHex(12) }, Logf: func(format string, args ...any) { s.logf(format, args...) }})
}

// toolPolicyCompiler reads the owner's tool policy for assistant/bricks: sessioncap's compiler over the catalogs
// discovery lists.
type toolPolicyCompiler struct{ s *Service }

func (c toolPolicyCompiler) Check(raw json.RawMessage) (string, error) {
	p, err := sessioncap.ParseToolPolicy(raw)
	if err != nil {
		return "", err
	}
	// Extension tools come and go; their tags are these.
	shapes := newToolRegistry([]proto.Tool{{Name: "extension"}}, []proto.Tool{{Name: "assistant_extension"}}, nil, nil)
	if err := p.CheckTags(func(tag string) bool { return tag == "mcp" || shapes.Tagged(tag) }); err != nil {
		return "", err
	}
	return string(p.Canonical()), nil
}

func (c toolPolicyCompiler) Current(ctx context.Context) string {
	p, _, _ := c.s.ownerPolicy(ctx)
	if p == nil {
		return ""
	}
	return string(p.Canonical())
}

// Views are each kind's catalog as discovery lists it, the knowledge store counted as mounted, no session's own
// narrowing (dispatch guard, a2a, work computer).
func (c toolPolicyCompiler) Views(ctx context.Context, body string) ([]bricks.View, error) {
	var policy *sessioncap.ToolPolicy
	if body != "" {
		p, err := sessioncap.ParseToolPolicy([]byte(body))
		if err != nil {
			return nil, err
		}
		policy = &p
	}
	views := make([]bricks.View, 0, len(sessioncap.Kinds))
	for _, kind := range sessioncap.Kinds {
		views = append(views, c.view(ctx, kind, policy.For(kind)))
	}
	if policy != nil {
		for _, id := range policy.DerivedIDs() {
			role := policy.Derived(string(id))
			view := c.view(ctx, role.Extends, role)
			view.Role, view.Base, view.Title = string(id), string(role.Extends), role.Title()
			views = append(views, view)
		}
	}
	return views, nil
}

// compiled is what a new conversation of a kind lists under owner: its registry, its role's built-in profile, that with
// the owner's policy over it, the session and the declarations.
type compiled struct {
	registry        toolreg.Registry
	builtin, policy sessioncap.Policy
	session         toolreg.Session
	tools           []proto.Tool
}

// compile is that catalog as discovery lists it, with the owner's MCP sources, on a computer for work or not, and no
// session's own narrowing (dispatch guard, a2a).
func (c toolPolicyCompiler) compile(ctx context.Context, kind sessioncap.Kind, owner *sessioncap.KindPolicy, sources []mcpsources.Tool, work, knowledge bool) compiled {
	role := kind.Role()
	var shared, own []proto.Tool
	if !work && (role != sessioncap.Supervisor || owner != nil && len(owner.Allow) > 0) {
		shared, own = c.s.extensionCatalog(ctx, role == sessioncap.Main || role == sessioncap.Assistant || role == sessioncap.Guest)
	}
	builtin := sessioncap.Builtin(role, nil).ForKind(kind)
	// An owner view covers every configured computer. Resolve each source's
	// placement before projecting its declarations into that view.
	pins := owner.RemoteSources()
	configured := make([]mcpsources.Tool, 0, len(sources))
	for _, tool := range sources {
		if pin := pins[tool.Source]; pin != "" && !slices.Contains(tool.AllowedMachines, pin) {
			continue
		}
		if tool.AllowedMachines != nil && len(tool.AllowedMachines) == 0 {
			continue
		}
		tool.AllowedMachines = nil
		configured = append(configured, tool)
	}
	out := compiled{registry: newToolRegistry(shared, own, nil, nil, c.s.mcpSourceProvider(configured, builtin)), builtin: builtin}
	if role == sessioncap.Guest {
		out.builtin = sessioncap.Builtin(role, out.registry.Names()) // a guest may be granted any of them
	}
	out.policy = out.builtin.Under(owner)
	out.session = toolreg.Session{Policy: out.policy, Knowledge: knowledge, WorkNode: work}
	out.tools = c.s.withToolLoading(ctx, out.registry, out.registry.Catalog(out.session, nil), out.policy, kind)
	return out
}

// antigravity is which declarations of tools Antigravity takes up front within its byte budget.
func antigravity(kind sessioncap.Kind, tools []proto.Tool) []string {
	assistant := kind.Role() == sessioncap.Main || kind.Role() == sessioncap.Assistant
	return mcpserver.Declared(proto.MCPToolsSnapshot{Tools: tools, Assistant: &assistant}, true)
}

func (c toolPolicyCompiler) view(ctx context.Context, kind sessioncap.Kind, owner *sessioncap.KindPolicy) bricks.View {
	sources, err := c.s.mcpSources.Catalog(ctx)
	if err != nil {
		return bricks.View{Role: string(kind)}
	}
	return c.viewWithSources(ctx, kind, owner, sources, false)
}

func (c toolPolicyCompiler) viewWithSources(ctx context.Context, kind sessioncap.Kind, owner *sessioncap.KindPolicy, sources []mcpsources.Tool, work bool) bricks.View {
	k := c.compile(ctx, kind, owner, sources, work, true) // the knowledge store counted as mounted
	view := bricks.View{Role: string(kind)}
	if work {
		view.Role = "work_node"
	}
	agy := antigravity(kind, k.tools)
	var deferred []string
	weigh := func(name, description string, schema json.RawMessage) {
		wire, _ := json.Marshal(map[string]any{"name": name, "description": description, "input_schema": schema})
		view.EagerBytes += len(wire)
		view.AgyBytes += toolpriority.AgyDeclaredSize(name, description, schema)
	}
	for _, t := range k.tools {
		view.Tools = append(view.Tools, bricks.Tool{Name: t.Name, Eager: !t.DeferLoading, Asks: k.policy.Asks(t.Name, k.registry.Tags(t.Name))})
		if t.DeferLoading {
			deferred = append(deferred, t.Name)
			continue
		}
		if !slices.Contains(agy, t.Name) {
			view.Overflow = append(view.Overflow, t.Name)
		}
		weigh(t.Name, t.Description, t.InputSchema)
	}
	if len(deferred) > 0 {
		gateway := mcpserver.PersonaCallDeclaration(deferred)
		weigh(gateway.Name, gateway.Description, gateway.InputSchema)
	}
	return view
}

func (s *Service) mcpSourceEffects(ctx context.Context, before, after []mcpsources.Tool, candidates []mcpsources.Candidate) (mcpsources.RoleChanges, error) {
	policy, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return mcpsources.RoleChanges{}, err
	}
	if proposed, ok := proposedPolicy(ctx); ok {
		policy = proposed
	}
	sourceOf := make(map[string]string, len(after))
	for _, tool := range after {
		sourceOf[tool.Name] = tool.Source
	}
	roles := mcpsources.RoleChanges{Added: map[string][]string{}, OnDiscovery: map[string][]string{}}
	c := toolPolicyCompiler{s}
	var effects []bricks.RoleDiff
	compare := func(name string, kind sessioncap.Kind, owner *sessioncap.KindPolicy, work bool) {
		was, next := c.viewWithSources(ctx, kind, owner, before, work), c.viewWithSources(ctx, kind, owner, after, work)
		if !work {
			next.Role = name
		}
		if diff := bricks.CompareViews(was, next); diff != nil {
			if owner != nil && owner.Extends != "" {
				diff.Base, diff.Title = string(owner.Extends), owner.Title()
			}
			effects = append(effects, *diff)
			for _, tool := range diff.Added {
				if id, ok := sourceOf[tool]; ok && !slices.Contains(roles.Added[id], next.Role) {
					roles.Added[id] = append(roles.Added[id], next.Role)
				}
			}
		}
		for _, candidate := range candidates {
			if (!work || candidate.WorkComputers) && mcpSourceMayDisclose(kind, owner, candidate.ID, work) {
				roles.OnDiscovery[candidate.ID] = append(roles.OnDiscovery[candidate.ID], next.Role)
			}
		}
	}
	for _, kind := range sessioncap.Kinds {
		compare(string(kind), kind, policy.For(kind), false)
	}
	compare(string(sessioncap.KindWorker), sessioncap.KindWorker, policy.For(sessioncap.KindWorker), true)
	if policy != nil {
		for _, id := range policy.DerivedIDs() {
			role := policy.Derived(string(id))
			compare(string(id), role.Extends, role, false)
		}
	}
	if len(effects) != 0 {
		roles.Diff, err = json.Marshal(effects)
	}
	return roles, err
}

// proposedPolicy is the tool policy a lego_bundle under way would make.
func proposedPolicy(ctx context.Context) (*sessioncap.ToolPolicy, bool) {
	sink, ok := bricks.SourceSinkFrom(ctx)
	if !ok || sink.Policy == "" {
		return nil, false
	}
	p, err := sessioncap.ParseToolPolicy([]byte(sink.Policy))
	return &p, err == nil
}

// namedRoles puts the owner's derived roles' names where a card has none for them: mcp_sources words its roles by the
// catalog of built-in ones, which shows an unknown role's key.
func (s *Service) namedRoles(ctx context.Context, policy *sessioncap.ToolPolicy, text string) string {
	if policy == nil {
		return text
	}
	l, ids := s.lang(ctx), policy.DerivedIDs()
	slices.SortStableFunc(ids, func(a, b sessioncap.Kind) int { return cmp.Compare(len(b), len(a)) }) // the longest key first
	var pairs []string
	for _, id := range ids {
		role := policy.Derived(string(id))
		pairs = append(pairs, "assistant-tool_policy.role_"+string(id), i18n.T(l, "assistant-tool_policy.role_derived",
			i18n.Args{"name": cmp.Or(role.Title(), string(id)), "base": i18n.T(l, "assistant-tool_policy.role_"+string(role.Extends))}))
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// A pending source has no verified tool names yet. Show explicit grants that could apply once it is discovered.
func mcpSourceMayDisclose(kind sessioncap.Kind, owner *sessioncap.KindPolicy, id string, work bool) bool {
	if owner == nil {
		return false
	}
	source := "source:" + id
	for _, selector := range owner.Allow {
		name := selector
		if selected, _, ok := sessioncap.SourceSelectorID(selector); ok && selected == id {
			name = "" // only a source-wide selector can match before a specific tool name is known
		} else if !strings.HasPrefix(selector, id+"_") {
			continue
		}
		policy := sessioncap.Builtin(kind.Role(), []string{name}).Under(owner)
		if _, _, allowed := policy.Select(name, []string{"mcp", source, "tag:mcp", "tag:write"}, work); allowed {
			return true
		}
	}
	return false
}

// Kind is a kind's catalog for Settings › Wiring, as view compiles it, with where each tool comes from, what the
// owner's policy decides about it and what no policy takes away.
func (c toolPolicyCompiler) Kind(ctx context.Context, name string) (wiring.KindCatalog, error) {
	s, kind := c.s, sessioncap.Kind(name)
	role := kind.Role()
	owner, revision, err := s.ownerPolicy(ctx)
	if err != nil {
		return wiring.KindCatalog{}, err
	}
	out := wiring.KindCatalog{Role: string(role), PolicyRevision: revision}
	if body, _, _, err := s.toolPolicy.InForce(ctx); err != nil && body == "" {
		out.ConfigError = err.Error() // the stored policy is not what is in force
	}
	if role == sessioncap.Main || role == sessioncap.Assistant { // the launcher new conversations start with
		name, configured := s.configuredAssistantLauncher(ctx)
		if !configured {
			saved, _ := s.settingsLastGood(ctx)
			name = cmp.Or(saved.Launcher, s.hello(ctx).Assistant.Launcher, "claude")
		}
		out.Launcher, out.BudgetApplies = name, s.declaresWithinBudget(ctx, name)
	}
	brokered, err := s.mcpSources.Catalog(ctx) // the owner's MCP sources, as approved
	if err != nil {
		s.logf("wiring: mcp sources: %v", err)
	}
	k := c.compile(ctx, kind, owner.For(kind), brokered, false, s.knowledge.Mounted())
	names := make([]string, len(k.tools))
	for i, t := range k.tools {
		names[i] = t.Name
	}
	_, chosen := k.policy.Ranks(kind, names, k.registry.Tags)
	sources := s.extensionWiring(ctx)
	sourceOf := func(name string) (id string, asks bool) {
		if _, own := k.registry.Builtin(name); own {
			return wiring.PersonaSource, false
		}
		for _, t := range brokered {
			if t.Name == name {
				return t.Source, false
			}
		}
		for _, src := range sources {
			if slices.Contains(src.Tools, name) {
				return src.ID, slices.Contains(src.Confirm, name)
			}
		}
		id, _, _ = strings.Cut(name, "_")
		return id, false
	}
	// The floor is what stays even where the policy shuts everything.
	shut := k.builtin.Under(sessioncap.Shut().For(kind))
	agy := antigravity(kind, k.tools)
	var deferred []string
	for _, t := range k.tools {
		source, confirms := sourceOf(t.Name)
		tags := k.registry.Tags(t.Name)
		_, chose := chosen[t.Name]
		_, _, before := k.builtin.Select(t.Name, tags, false)
		_, _, kept := shut.Select(t.Name, tags, false)
		tool := wiring.Tool{Name: t.Name, Source: source, Eager: !t.DeferLoading, Asks: confirms || k.policy.Asks(t.Name, tags),
			Floor: kept, Override: chose || !before || k.policy.Owner().Approval(t.Name, tags) != "",
			Bytes: toolpriority.AgyDeclaredSize(t.Name, t.Description, t.InputSchema)}
		out.Tools = append(out.Tools, tool)
		if t.DeferLoading {
			deferred = append(deferred, t.Name)
			continue
		}
		out.EagerBytes += tool.Bytes
		if !slices.Contains(agy, t.Name) {
			out.Overflow = append(out.Overflow, t.Name)
		}
	}
	if len(deferred) > 0 {
		gateway := mcpserver.PersonaCallDeclaration(deferred)
		out.EagerBytes += toolpriority.AgyDeclaredSize(gateway.Name, gateway.Description, gateway.InputSchema)
	}
	for _, name := range k.registry.DisabledNames(k.session) {
		source, _ := sourceOf(name)
		out.Tools = append(out.Tools, wiring.Tool{Name: name, Source: source, Off: true, Override: true})
	}
	for _, src := range sources {
		out.Sources = append(out.Sources, wiringSource(src, s.fleetMachine))
	}
	return out, nil
}

// declaresWithinBudget: launcher name runs Antigravity, which takes only its byte budget up front.
func (s *Service) declaresWithinBudget(ctx context.Context, name string) bool {
	if m, ok := s.managedNamed(ctx, name); ok {
		return m.AgentType() == proto.HostAgy
	}
	e, ok := harnesspolicy.EngineOf(name)
	return ok && e.ID == proto.HostAgy
}

// wiringSource is a source as Settings › Wiring shows it: what the manager holds of it, nothing asked.
func wiringSource(src extwire.WiringSource, machine func(string) (fleetMachine, bool)) wiring.Source {
	out := wiring.Source{ID: src.ID, Name: src.Name, RunOn: "manager", Origin: "builtin", Coverage: "observed",
		Disabled: !src.Enabled}
	if src.Extension != "" {
		out.Origin = "extension:" + src.Extension
	}
	switch src.Kind {
	case extwire.WiringNativeMCP: // the assistant's Claude runs it: nothing here sees it
		out.Transport, out.RunOn, out.Health, out.Coverage = "stdio", "computers", "unobserved", "unobserved"
		return out
	case extwire.WiringComputer, extwire.WiringBrowser:
		out.Transport, out.RunOn, out.Health, out.Coverage = "extension", "computers", "unobserved", "unobserved"
		if !src.Enabled {
			out.Health, out.Coverage = "disabled", "observed"
			return out
		}
		for _, id := range src.Machines {
			if _, ok := machine(id); ok {
				out.Health, out.Coverage = "ready", "observed"
			}
		}
		return out
	}
	out.Transport = "connector"
	switch {
	case !src.Enabled, src.State == connector.StateDisabled, src.State == connector.StateNotConfigured:
		out.Health, out.Disabled = "disabled", true
	case src.State == connector.StateOK:
		out.Health = "ready"
	case src.State == connector.StateNotSignedIn, src.State == connector.StateNoPermission:
		out.Health = "unauthenticated"
	case src.State == connector.StateRateLimited:
		out.Health = "limited"
	case src.State == connector.StateError:
		out.Health = "error"
	default:
		out.Health, out.Coverage = "unobserved", "unobserved"
	}
	if !src.LastSync.IsZero() {
		at := src.LastSync.UTC()
		out.LastObservedAt = &at
	}
	return out
}

// everyTool is every tool there is now, live extensions' included.
func (c toolPolicyCompiler) everyTool(ctx context.Context) toolreg.Registry {
	shared, own := c.s.extensionCatalog(ctx, true)
	registry, err := c.s.sourceToolRegistry(ctx, shared, own, sessioncap.Builtin(sessioncap.Main, nil))
	if err != nil {
		return newToolRegistry(shared, own, nil, nil)
	}
	return registry
}

func (c toolPolicyCompiler) Known(ctx context.Context) func(string) bool {
	names := map[string]bool{}
	for _, name := range c.everyTool(ctx).Names() {
		names[name] = true
	}
	return func(name string) bool { return names[name] }
}

func (c toolPolicyCompiler) Later(before, after string, known func(string) bool) ([]bricks.Selector, error) {
	was, err := sessioncap.ParseToolPolicy([]byte(before))
	if err != nil {
		return nil, err
	}
	is, err := sessioncap.ParseToolPolicy([]byte(after))
	if err != nil {
		return nil, err
	}
	return policySelectors(sessioncap.Later(was, is, known)), nil
}

func (c toolPolicyCompiler) Notes(after string, known func(string) bool) (floor, unknown []bricks.Selector, err error) {
	p, err := sessioncap.ParseToolPolicy([]byte(after))
	if err != nil {
		return nil, nil, err
	}
	immune, missing := p.Notes(known)
	return policySelectors(immune), policySelectors(missing), nil
}

func policySelectors(in []sessioncap.Selected) []bricks.Selector {
	out := make([]bricks.Selector, len(in))
	for i, s := range in {
		out[i] = bricks.Selector{Role: string(s.Kind), List: s.List, Selector: s.Selector}
	}
	return out
}

// supervisorInstructionTools selects capabilities for a new supervisor, before it has a session.
func (s *Service) supervisorInstructionTools(ctx context.Context, work bool) (canPlan, hasMachineExec bool) {
	owner, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return false, false
	}
	policy := sessioncap.Builtin(sessioncap.Supervisor, nil).Under(owner.For(sessioncap.KindSupervisor))
	return supervisorToolsFor(policy, work)
}

func supervisorToolsFor(policy toolreg.Policy, work bool) (canPlan, hasMachineExec bool) {
	registry := newToolRegistry(nil, nil, nil, nil)
	_, _, canPlan = policy.Select("task_plan", registry.Tags("task_plan"), work)
	_, _, hasMachineExec = policy.Select("machine_exec", registry.Tags("machine_exec"), work)
	return canPlan, hasMachineExec
}

// supervisorSessionInstructionTools uses the same resolved session policy as tool discovery.
func (s *Service) supervisorSessionInstructionTools(ctx context.Context, machine, session string) (canPlan, hasMachineExec bool) {
	meta, err := s.toolSession(ctx, machine, session, false, false)
	if err != nil || meta.Call.Role != string(sessioncap.Supervisor) {
		return false, false
	}
	canPlan, hasMachineExec = supervisorToolsFor(meta.Session.Policy, meta.Session.WorkNode)
	return canPlan && !s.guard.DeniedForDiscovery(ctx, machine, session)["task_plan"] && s.dispatchToolGuard(ctx, machine, session, "task_plan") == nil, hasMachineExec
}

// standingTexts are the rules and instructions a conversation of kind is given, by which a tool taken away may be named.
func (s *Service) standingTexts(ctx context.Context, kind string) []bricks.Text {
	if sessioncap.Kind(kind) == sessioncap.KindGuest {
		return nil
	}
	var out []bricks.Text
	add := func(source, body string) {
		if body != "" {
			out = append(out, bricks.Text{Source: source, Body: body})
		}
	}
	for _, rule := range s.knowledge.RulesOnly(ctx, sessioncap.Kind(kind) == sessioncap.KindMain || sessioncap.Kind(kind) == sessioncap.KindSupervisor).Rules {
		add(rule.Page, rule.Text)
	}
	switch sessioncap.Kind(kind) {
	case sessioncap.KindSupervisor:
		canPlan, _ := s.supervisorInstructionTools(ctx, false)
		add("supervisor instructions", prompts.RenderTaskLeader(prompts.TaskLeader{Language: s.lang(ctx).Name(), CanPlan: canPlan}))
	case sessioncap.KindWorker:
		add("worker instructions", prompts.RenderTaskWorker())
	default:
		canPlan, _ := s.supervisorInstructionTools(ctx, false)
		add("Persona instructions", prompts.RenderAssistantRules(prompts.AssistantRules{LarkCLI: true, SupervisorsCanPlan: canPlan}))
		add("About me", s.notes(ctx))
	}
	return out
}

// loadAllTools: every Persona tool loads up front (assistant.load_all_tools, off by default).
func (s *Service) loadAllTools(ctx context.Context) bool {
	v := s.settings(ctx).LoadAllTools
	return v != nil && *v
}

func (s *Service) setLoadAllTools(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	change, err := s.setBoolSetting(ctx, v, s.loadAllTools, "assistant.load_all_tools is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_load_all_tools", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.LoadAllTools }, prompts.RenderLoadAllToolsSaved())
	if err != nil || change.apply == nil {
		return change, err
	}
	apply := change.apply
	change.apply = func(ctx context.Context) (string, error) {
		out, err := apply(ctx)
		if err == nil {
			// Saved first, so every watch this wakes lists its tools with the new setting.
			s.mcpChanges.notify()
		}
		return out, err
	}
	return change, nil
}

// WiringSourcePort reads the extension manager's current tool and inbox sources.
type WiringSourcePort interface {
	WiringSources(context.Context) ([]extwire.WiringSource, bool)
}

// WiringMachineSources reads the extensions' stored machine switches for Wiring.
func (c toolPolicyCompiler) WiringMachineSources() map[string]assistantwire.MCPSourceMachines {
	var computer, browser assistantwire.MCPSourceMachines
	for id, controls := range c.s.machineControls() {
		if controls.ComputerUse != "" {
			computer.Machines = append(computer.Machines, id)
		}
		if controls.Browser {
			browser.Machines = append(browser.Machines, id)
		}
	}
	computer.MachineScope, browser.MachineScope = assistantwire.MCPSourceAll, assistantwire.MCPSourceAll
	return map[string]assistantwire.MCPSourceMachines{"cua": computer, "ego": browser}
}

func (s *Service) extensionWiring(ctx context.Context) []extwire.WiringSource {
	if s.wiringSources == nil {
		return nil
	}
	sources, _ := s.wiringSources.WiringSources(ctx)
	return sources
}
