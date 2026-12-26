package assistant

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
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

// has: the owner has Agents start on launcher, with model when one is given.
func (a agentLaunchers) has(launcher, model string) bool {
	if a.binding.Provider == launcherProvider(launcher) && (model == "" || a.binding.Model == model) {
		return true
	}
	return a.profile != nil && slices.ContainsFunc(slices.Collect(maps.Values(a.profile.Tiers)), func(t ModelTier) bool {
		return t.Launcher == launcher && (model == "" || t.Model == model)
	})
}

// admit refuses a launcher that the owner does not have Agents start on. Main may name any other for the owner: it is
// not asked then (agents.Named.Launcher, nameTaskLauncher).
func (a agentLaunchers) admit(launcher string) error {
	if a.profile == nil || a.has(launcher, "") {
		return nil
	}
	return a.refusal(launcher)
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

// retryList is "; <what> a, b" for a refusal: each value once and at most 12; "" when none is known.
func retryList(what string, values []string) string {
	var once []string
	for _, v := range values {
		if !slices.Contains(once, v) {
			once = append(once, v)
		}
	}
	if len(once) == 0 {
		return ""
	}
	if more := len(once) - 12; more > 0 {
		once = append(once[:12], fmt.Sprintf("and %d more", more))
	}
	return "; " + what + " " + strings.Join(once, ", ")
}

func (s *Service) preparePeerLaunch(ctx context.Context, m Device, run agents.Run, named agents.Named, params map[string]any) error {
	own, err := s.agentLaunchers(ctx)
	if err != nil {
		return err
	}
	if named.Launcher { // the owner's word opens a launcher to one start, not a computer to a launcher its scope refuses
		cwd, _ := params["cwd"].(string)
		err = s.settings(ctx).LaunchPolicy.Admit(launchpolicy.Dispatch{Machine: m.ID, Home: m.Home, Cwd: cwd,
			Launcher: run.Launcher, Tags: launchpolicy.TaskTags("worker", false, "", "")})
	} else {
		err = own.admit(run.Launcher)
	}
	if err != nil {
		return err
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
	if named.Effort && !s.acceptsEffort(ctx, m.ID, run.Launcher, run.Effort) {
		taken := slices.DeleteFunc(modelcatalog.Efforts(proto.EffortWords), func(e string) bool { return !s.acceptsEffort(ctx, m.ID, run.Launcher, e) })
		return fmt.Errorf("effort %q is not one that launcher %q takes%s", run.Effort, run.Launcher, retryList("it takes:", taken))
	}
	aliases, defaultModel := s.launcherModelResolution(ctx, m.ID, run.Launcher)
	if defaults.Provider == provider {
		run.Model = cmp.Or(run.Model, defaults.Model)
	}
	l, _ := s.managedNamed(ctx, run.Launcher) // one kept in Persona runs its own model, not its CLI's default
	run.Model = cmp.Or(run.Model, l.Model, defaultModel)
	model, offered := s.resolveLauncherModel(ctx, m.ID, run.Launcher, run.Model)
	if !offered {
		if l.CatalogOnly {
			return catalogRefusal(l, run.Model)
		}
		// A CLI's own list leaves out models it runs by their id. One the owner configured for this launcher is offered.
		if run.Model != l.Model && !own.has(run.Launcher, run.Model) {
			return fmt.Errorf("model %q is not available on launcher %q%s", run.Model, run.Launcher,
				retryList("it lists:", s.declaredLauncherModels(ctx, m.ID, run.Launcher)))
		}
		model = run.Model
	}
	if err := agents.CheckModel(model, aliases[model], named.Model); err != nil {
		if model == "" {
			return fmt.Errorf("%w%s%s", err, retryList("it lists:", s.declaredLauncherModels(ctx, m.ID, run.Launcher)), own.choices())
		}
		return err
	}
	run.Model = model
	run.Apply(params)
	params["launch"] = (ModelPurpose{ID: "agent.new", Kind: "launcher"}).launch()
	binding := ModelBinding{Provider: provider, Model: run.Model, Effort: run.Effort}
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
	return nil
}

// catalogRefusal: a catalog-only launcher takes its ids character for character, so they are named for the retry.
func catalogRefusal(l storedLauncher, model string) error {
	ids := make([]string, len(l.Models))
	for i, m := range l.Models {
		ids[i] = m.ID
	}
	return fmt.Errorf("model %q is not available on launcher %q; it accepts exactly one of: %s", model, l.Name, strings.Join(ids, ", "))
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
