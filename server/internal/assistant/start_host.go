package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Agent starts can name the native Antigravity runtime or a terminal host.
func checkStartHostName(host string) error {
	if host == "" || host == proto.HostAgy || host == proto.EngineHerdr {
		return nil
	}
	return fmt.Errorf("host %q is not where an Agent can start: name agy (the node's Antigravity ACP driver) or herdr (the "+
		"computer's terminal), or leave it out", host)
}

// checkHostLauncher refuses a start that names the companion for a launcher that does not start the Antigravity CLI:
// the companion runs nothing else. An agent the hub could not tell ("") is the node's to judge.
func checkHostLauncher(params map[string]any, fit startAgent) error {
	if host, _ := params["host"].(string); host != proto.HostAgy || fit.agent == "" || fit.agent == "agy" {
		return nil
	}
	launcher, _ := params["launcher"].(string)
	return fmt.Errorf("host agy (the node's Antigravity ACP driver) runs only the Antigravity CLI, and launcher %s runs %s: "+
		"leave host out or pick an agy launcher", launcher, kindName(fit.agent))
}

// selectNativeHost keeps every Persona-managed Antigravity start on its node driver.
func (s *Service) selectNativeHost(ctx context.Context, m Device, fit startAgent, params map[string]any) {
	if fit.agent != "agy" {
		return
	}
	switch compat.Source(fit.source) {
	case "agy":
		params["host"] = proto.HostAgy
	case "persona":
		list, _ := s.launchersHere(ctx, m.ID)
		for _, launcher := range list {
			if launcher.AgentType == "agy" && launcher.Source == "agy" {
				params["host"] = proto.HostAgy
				break
			}
		}
	}
}

// agentLaunchers are what the owner has Agents start on: Model configuration › Agents and the tiers of the profile in use
// (nil: none is in use, and nothing is set apart).
type agentLaunchers struct {
	binding ModelBinding
	profile *ModelProfile
}

func (s *Service) agentLaunchers(ctx context.Context) (agentLaunchers, error) {
	p, active, err := s.activeModelProfile(ctx)
	if err == nil && p == nil && active != "" {
		err = fmt.Errorf("active model profile %q is missing", active)
	}
	if err != nil {
		return agentLaunchers{}, err
	}
	b, err := s.resolveModel(ctx, "agent.new")
	return agentLaunchers{binding: b, profile: p}, err
}

// admit checks the launchers an Agent can select from the owner's configuration.
func (a agentLaunchers) admit(launcher string) error {
	if a.profile == nil || a.configured(launcher) {
		return nil
	}
	return a.refusal(launcher)
}

func (a agentLaunchers) configured(launcher string) bool {
	return a.binding.Provider == launcherProvider(launcher) ||
		a.profile != nil && slices.ContainsFunc(slices.Collect(maps.Values(a.profile.Tiers)), func(t ModelTier) bool { return t.Launcher == launcher })
}

// refusal names what the Agent may use instead, so that the next call is right.
func (a agentLaunchers) refusal(launcher string) error {
	return fmt.Errorf("%w%s", notAnAgentsLauncher(launcher), a.choices())
}

func notAnAgentsLauncher(launcher string) error {
	return fmt.Errorf("launcher %q is not the Agents' launcher or one of an active tier; choose an active tier", launcher)
}

// choices is " (…)": the active tiers, those of one launcher and model together, then the Agents' launcher; "" when
// there is neither.
func (a agentLaunchers) choices() string {
	tiers := map[string][]string{} // launcher/model: the tiers that run it
	if a.profile != nil {
		for name, t := range a.profile.Tiers {
			target := strings.TrimSuffix(t.Launcher+"/"+t.Model, "/")
			tiers[target] = append(tiers[target], strconv.Quote(name))
		}
	}
	var out []string
	for target, names := range tiers {
		slices.Sort(names)
		out = append(out, "tier "+strings.Join(names, ", ")+": "+target)
	}
	slices.Sort(out)
	if name, ok := strings.CutPrefix(a.binding.Provider, "launcher."); ok {
		out = append(out, "the Agents' launcher: "+strings.TrimSuffix(name+"/"+a.binding.Model, "/"))
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, "; ") + ")"
}

func (s *Service) preparePeerLaunch(ctx context.Context, m Device, run agents.Run, named agents.Named, params map[string]any) error {
	own, err := s.agentLaunchers(ctx)
	if err != nil {
		return err
	}
	if launcher, model, split := strings.Cut(run.Model, "/"); split && named.Model && !named.Launcher &&
		s.launcherSomewhere(ctx, m.ID, launcher) {
		catalog, _ := s.askLauncherModels(ctx, m.ID, run.Launcher, false)
		if !models.ListedModel(catalog.Models, run.Model, false) {
			run.Launcher, run.Model, named.Launcher = launcher, model, true
		}
	}
	admit := func() error {
		if named.ByMain && named.Launcher {
			cwd, _ := params["cwd"].(string)
			return s.settings(ctx).LaunchPolicy.Admit(launchpolicy.Dispatch{Machine: m.ID, Home: m.Home, Cwd: cwd,
				Launcher: run.Launcher, Tags: launchpolicy.TaskTags("worker", false, "", "")})
		}
		return own.admit(run.Launcher)
	}
	provider, defaults := launcherProvider(run.Launcher), own.binding
	if h, unavailable := s.launcherUnusableFor(ctx, m.ID, run.Launcher, run.Model); unavailable {
		return fmt.Errorf("launcher %q is unavailable on this computer %s", run.Launcher, launcherResetNote(h))
	}
	params["launcher"] = run.Launcher
	_, fit, err := s.fitLauncher(ctx, m, startPick{launcher: run.Launcher}, params)
	if err != nil {
		return err
	}
	if defaults.Provider == provider {
		run.Model = cmp.Or(run.Model, defaults.Model)
	}
	l, _ := s.managedNamed(ctx, run.Launcher)
	run.Model = cmp.Or(run.Model, l.Model)
	run.Apply(params)
	fillPurposeContext(params, defaults)
	if err := s.resolveLaunchSelection(ctx, m.ID, models.SelectionRequest{
		Launcher: run.Launcher, Model: run.Model, Effort: run.Effort, ExplicitModel: named.Model,
		ExplicitLauncher: named.Launcher, RequireDefault: true, AdmitLauncher: admit, DefaultChoices: own.choices(),
	}, params); err != nil {
		return err
	}
	params["launch"] = (ModelPurpose{ID: "agent.new", Kind: "launcher"}).launch()
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	binding := ModelBinding{Provider: provider, Model: model, Effort: effort}
	if defaults.Provider == provider {
		binding.PermissionMode = defaults.PermissionMode
	}
	if err := s.finishModel(ctx, "agent.new", params, binding); err != nil {
		return err
	}
	s.selectNativeHost(ctx, m, fit, params)
	if err := checkStartSpeed(params, fit, ""); err != nil {
		return err
	}
	return s.wireStartSpeed(ctx, m.ID, params)
}

func fillPurposeContext(params map[string]any, binding ModelBinding) {
	if contextpolicy.Empty(binding.ContextPolicy) || params["context_tier"] != nil {
		return
	}
	if launcher, ok := strings.CutPrefix(binding.Provider, "launcher."); ok {
		params["context_tier"] = ModelTier{Launcher: launcher, Model: binding.Model, ContextPolicy: binding.ContextPolicy}
	}
}

func (s *Service) validateSelection(ctx context.Context, machine string, req models.SelectionRequest) (string, error) {
	selection, err := s.resolveSelection(ctx, machine, req)
	return selection.Model, err
}

func (s *Service) resolveSelection(ctx context.Context, machine string, req models.SelectionRequest) (models.Selection, error) {
	if err := s.launcherScopeErr(ctx, machine, req.Launcher); err != nil {
		return models.Selection{}, err
	}
	if req.Model != "" {
		req.Remembered = s.isCustomModel(ctx, machine, req.Launcher, req.Model)
	}
	return models.ValidateSelection(ctx, req, func(ctx context.Context, reprobe bool) (proto.LauncherModels, error) {
		catalog, err := s.readLauncherCatalog(ctx, machine, req.Launcher, false, reprobe)
		if catalog.CatalogFingerprint == "" {
			catalog.Agent = cmp.Or(s.launcherCLISeen(ctx, machine, req.Launcher), catalog.Agent)
		}
		return catalog, err
	})
}

func managedStartSessionID(agent string) string {
	switch agent {
	case "agy":
		return "agy-" + newStartSessionID()
	case "claude":
		return newStartSessionID()
	default:
		return ""
	}
}

// resolveLaunchSelection fills the wire binding once placement and model selection are known.
func (s *Service) resolveLaunchSelection(ctx context.Context, machine string, req models.SelectionRequest, params map[string]any) error {
	raw, err := json.Marshal(params["context_policy"])
	if err != nil {
		return contextpolicy.Refuse(contextpolicy.OutOfRange)
	}
	policy, err := contextpolicy.Decode(raw)
	if err != nil {
		return err
	}
	tier, _ := params["context_tier"].(ModelTier)
	delete(params, "context_tier")
	delete(params, "context_policy")
	delete(params, "context_binding")
	selected, err := s.selectLaunchContext(ctx, machine, req, policy, tier)
	if err != nil {
		return err
	}
	if selected.Model != "" {
		params["model"] = selected.Model
	}
	if binding := selected.ContextBinding; binding != nil {
		params["context_binding"] = binding
		if !contextpolicy.Empty(&binding.Policy) {
			params["context_policy"] = binding.Policy
		}
		params["effort"] = binding.Effort
	}
	return nil
}

func (s *Service) selectLaunchContext(ctx context.Context, machine string, req models.SelectionRequest, policy *proto.ContextPolicy, tier ModelTier) (models.Selection, error) {
	managed, _ := s.managedNamed(ctx, req.Launcher)
	if tier.Launcher != req.Launcher {
		tier = ModelTier{}
	}
	req.ContextPeer = s.nodeContextPolicy(machine)
	if nodes, _ := s.physicalDevices().(nodeAnnouncer); req.ContextPeer && nodes.NodeAnnounced(machine, nodeproto.LegacyLaunchContext) {
		req.LegacyContext = contextpolicy.LegacyContext(managed.ManagedLauncher)
	}
	req.ReadContext = req.ContextPeer || !contextpolicy.Empty(policy) || !contextpolicy.Empty(tier.ContextPolicy) ||
		!contextpolicy.Empty(managed.ContextPolicy) || len(managed.ModelContextPolicies) != 0
	if !req.ReadContext {
		return s.resolveSelection(ctx, machine, req)
	}
	req.ContextLayers = func(row proto.AgentModel) []contextpolicy.Layer {
		var tierPolicy *proto.ContextPolicy
		if tier.Model == "" || contextModelMatches(row, tier.Model, req.Model) {
			tierPolicy = tier.ContextPolicy
		}
		var byModel *proto.ContextPolicy
		for _, id := range append([]string{req.Model, row.ID, row.Resolved}, row.Aliases...) {
			if configured, ok := managed.ModelContextPolicies[id]; id != "" && ok {
				byModel = &configured
				break
			}
		}
		return []contextpolicy.Layer{
			{Policy: policy, Source: contextpolicy.Override}, {Policy: tierPolicy, Source: contextpolicy.TierDefault},
			{Policy: byModel, Source: contextpolicy.LauncherModelDefault}, {Policy: managed.ContextPolicy, Source: contextpolicy.LauncherDefault},
		}
	}
	return s.resolveSelection(ctx, machine, req)
}

func (s *Service) startTakesContext(ctx context.Context, machine, launcher string, params map[string]any) bool {
	managed, _ := s.managedNamed(ctx, launcher)
	return s.nodeContextPolicy(machine) || params["context_policy"] != nil || params["context_tier"] != nil ||
		!contextpolicy.Empty(managed.ContextPolicy) || len(managed.ModelContextPolicies) != 0
}

func (s *Service) nodeContextPolicy(machine string) bool {
	nodes, _ := s.physicalDevices().(nodeAnnouncer)
	return nodes != nil && nodes.NodeAnnounced(machine, nodeproto.ContextPolicy)
}

func contextModelMatches(row proto.AgentModel, candidate, selected string) bool {
	return candidate == selected || contextpolicy.MatchesModel(row, candidate) || proto.SameLauncherModel(candidate, cmp.Or(row.Resolved, row.ID, selected))
}
