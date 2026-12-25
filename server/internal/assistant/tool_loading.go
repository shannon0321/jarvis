package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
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
	settings := s.settings(ctx)
	all := kind == sessioncap.KindGuest || settings.LoadAllTools != nil && *settings.LoadAllTools
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	ranks, chosen := policy.Ranks(kind, names, registry.Tags)
	return toolreg.MarkLoading(registry, tools, toolreg.Loading{
		Ranks:  ranks,
		Chosen: chosen,
		All:    all,
		// The work guide is the assistant's: a scheduled run's patrol tools never wait for it.
		WorkGuide: !all && settings.workGuideOn() && (kind == sessioncap.KindMain || kind == sessioncap.KindAssistant),
	})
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
	return views, nil
}

func (c toolPolicyCompiler) view(ctx context.Context, kind sessioncap.Kind, owner *sessioncap.KindPolicy) bricks.View {
	sources, err := c.s.mcpSources.Catalog(ctx)
	if err != nil {
		return bricks.View{Role: string(kind)}
	}
	return c.viewWithSources(ctx, kind, owner, sources, false)
}

func (c toolPolicyCompiler) viewWithSources(ctx context.Context, kind sessioncap.Kind, owner *sessioncap.KindPolicy, sources []mcpsources.Tool, work bool) bricks.View {
	role := kind.Role()
	assistant := role == sessioncap.Main || role == sessioncap.Assistant
	var shared, own []proto.Tool
	if !work && (role != sessioncap.Supervisor || owner != nil && len(owner.Allow) > 0) {
		shared, own = c.s.extensionCatalog(ctx, assistant || role == sessioncap.Guest)
	}
	policy := sessioncap.Builtin(role, nil)
	registry := newToolRegistry(shared, own, nil, nil, c.s.mcpSourceProvider(sources, policy))
	if role == sessioncap.Guest {
		policy = sessioncap.Builtin(role, registry.Names()) // a guest may be granted any of them
	}
	policy = policy.Under(owner)
	tools := c.s.withToolLoading(ctx, registry, registry.Catalog(toolreg.Session{Policy: policy, Knowledge: true, WorkNode: work}, nil), policy, kind)
	view := bricks.View{Role: string(kind)}
	if work {
		view.Role = "work_node"
	}
	agy := mcpserver.Declared(proto.MCPToolsSnapshot{Tools: tools, Assistant: &assistant}, true)
	deferred := false
	weigh := func(name, description string, schema json.RawMessage) {
		wire, _ := json.Marshal(map[string]any{"name": name, "description": description, "input_schema": schema})
		view.EagerBytes += len(wire)
		view.AgyBytes += toolpriority.AgyDeclaredSize(name, description, schema)
	}
	for _, t := range tools {
		view.Tools = append(view.Tools, bricks.Tool{Name: t.Name, Eager: !t.DeferLoading, Asks: policy.Asks(t.Name, registry.Tags(t.Name))})
		if t.DeferLoading {
			deferred = true
			continue
		}
		if !slices.Contains(agy, t.Name) {
			view.Overflow = append(view.Overflow, t.Name)
		}
		weigh(t.Name, t.Description, t.InputSchema)
	}
	if deferred {
		gateway := prompts.Tool(prompts.PersonaCall)
		weigh(prompts.PersonaCall, gateway.Description, gateway.InputSchema)
	}
	return view
}

func (s *Service) mcpSourceEffects(ctx context.Context, before, after []mcpsources.Tool, candidates []mcpsources.Candidate) (mcpsources.RoleChanges, error) {
	policy, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return mcpsources.RoleChanges{}, err
	}
	sourceOf := make(map[string]string, len(after))
	for _, tool := range after {
		sourceOf[tool.Name] = tool.Source
	}
	roles := mcpsources.RoleChanges{Added: map[string][]string{}, OnDiscovery: map[string][]string{}}
	c := toolPolicyCompiler{s}
	var effects []bricks.RoleDiff
	compare := func(kind sessioncap.Kind, work bool) {
		owner := policy.For(kind)
		next := c.viewWithSources(ctx, kind, owner, after, work)
		if diff := bricks.CompareViews(c.viewWithSources(ctx, kind, owner, before, work), next); diff != nil {
			effects = append(effects, *diff)
			for _, name := range diff.Added {
				if id, ok := sourceOf[name]; ok && !slices.Contains(roles.Added[id], next.Role) {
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
		compare(kind, false)
	}
	compare(sessioncap.KindWorker, true)
	if len(effects) != 0 {
		roles.Diff, err = json.Marshal(effects)
	}
	return roles, err
}

// A pending source has no verified tool names yet. Show explicit grants that could apply once it is discovered.
func mcpSourceMayDisclose(kind sessioncap.Kind, owner *sessioncap.KindPolicy, id string, work bool) bool {
	if owner == nil {
		return false
	}
	source := "source:" + id
	for _, selector := range owner.Allow {
		name := selector
		if selector == source {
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
	for _, rule := range s.knowledge.RulesOnly(ctx, knowledge.Place{}).Rules {
		add(rule.Page, rule.Text)
	}
	switch sessioncap.Kind(kind) {
	case sessioncap.KindSupervisor:
		add("supervisor instructions", prompts.RenderTaskLeader(s.lang(ctx).Name()))
	case sessioncap.KindWorker:
		add("worker instructions", prompts.RenderTaskWorker())
	default:
		add("Persona instructions", prompts.RenderAssistantRules(prompts.AssistantRules{WorkGuide: true, LarkCLI: true}))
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
