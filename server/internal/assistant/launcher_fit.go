package assistant

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- a new Agent's launcher on the computer it starts on (#2640) ----
//
// Model configuration › Agents (agent.new) is the one launcher purpose with no computer, and a model profile's tiers
// have none either: their launcher may be a ~/.zshrc function or a wrapper script only some computers have. Every new
// Agent (a task, startAgent, New Agent in the apps, a message resuming an Agent started outside Persona) is held to
// what its computer can run before the start goes out, rather than the terminal answering "command not found"

// startPick is what a start's caller named itself, before a tier and Model configuration › Agents fill in the rest.
// ultracode is the tri-state the caller gave (nil: it said nothing, false: it explicitly asked for it off). permission
// is a task's permission mode as it stood before the launcher that runs set it (launchPick only; pickOf leaves it "").
type startPick struct {
	launcher, effort, model, speed, tier, permission string
	ultracode                                        *bool
}

// explicitLauncher says whether the start's launcher is a choice the caller made that fitLauncher must refuse rather
// than quietly replace: the caller named the launcher itself, or an explicit tier resolved to it. A tier a
// start-defaults policy selected for this start counts too (#12032). A launcher only the agent.new default gave has
// neither field and still gives way to one the computer has.
func (p startPick) explicitLauncher() bool { return p.launcher != "" || p.tier != "" }

// launchPick is what task t holds of its launch now, as pickOf reads it from a start's params, with its ultracode.
func (t *PlanTask) launchPick() startPick {
	return startPick{launcher: strings.TrimSpace(t.Launcher), effort: strings.TrimSpace(t.Effort),
		model: strings.TrimSpace(t.Model), speed: strings.TrimSpace(t.Speed), tier: strings.TrimSpace(t.Tier), permission: strings.TrimSpace(t.Permission),
		ultracode: copyBool(t.Ultracode)}
}

// startFill is what a start-defaults policy filled in on one start try: a preset (which then decided the launcher,
// model, effort, tier, and with the agent it runs the permission mode its launcher sets), the policy's effort, its
// ultracode. A rule that fits but fills nothing leaves it empty, and the start is the one without the feature.
type startFill struct{ preset, effort, ultracode bool }

func (f startFill) any() bool { return f.preset || f.effort || f.ultracode }

// startNamed is what a start try put in place of the launch resolved for its task, which the task names from then on
// (storedLaunch): launcher, the launcher (its tier goes with it) the computer has for a default it lacks (#2661) or an
// engine runs in place of the one asked (#8140); noModel, that launcher runs its own default model, not the one asked;
// effort, the effort an engine ran in place of the one asked (#8140).
type startNamed struct{ launcher, noModel, effort bool }

// storedLaunch is the launch task t keeps in its plan: the task's own launcher, model, effort, speed and tier
// (callerPick), not what this try resolved for it from a tier, Model configuration › Agents or a start-defaults
// policy. Those are for that one start (the Agent's session shows what it runs with, a failed start's error args its
// launcher): kept with the task, the card's Retry or a queued start, which read the
// task back from the store, would take them for the task's own choice and stay on them after the default or the
// tier's model changed (#12618). What this try put in place of the resolved launch (startNamed) is kept, as the card
// shows it, unless a policy's preset (or, for the effort, the policy's effort) decided it. The permission mode is the
// one this try settled, except one a policy's preset brought.
func (t PlanTask) storedLaunch() startPick {
	kept := t.launchPick()
	if t.callerPick == nil {
		return kept
	}
	own := *t.callerPick
	ran := kept
	kept.launcher, kept.model, kept.effort, kept.speed, kept.tier = own.launcher, own.model, own.effort, own.speed, own.tier
	if named := t.startNamed; !t.startFilled.preset {
		if named.launcher {
			kept.launcher, kept.tier = ran.launcher, ""
		}
		if named.noModel {
			kept.model = ""
		}
		if named.effort && !t.startFilled.effort {
			kept.effort = ran.effort
		}
	}
	if t.startFilled.preset {
		kept.permission = own.permission
	}
	if t.startFilled.ultracode {
		kept.ultracode = copyBool(own.ultracode)
	}
	return kept
}

// copyBool is a copy of an optional switch, so the copy and the original never change together.
func copyBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

// pickOf is the caller's own pick in a start's params.
func pickOf(params map[string]any) startPick {
	l, _ := params["launcher"].(string)
	e, _ := params["effort"].(string)
	m, _ := params["model"].(string)
	t, _ := params["tier"].(string)
	v, _ := params["speed"].(string)
	pm, _ := params["permission_mode"].(string)
	u, _ := params["ultracode"].(*bool)
	return startPick{launcher: strings.TrimSpace(l), effort: strings.TrimSpace(e),
		model: strings.TrimSpace(m), speed: strings.TrimSpace(v), tier: strings.TrimSpace(t), permission: strings.TrimSpace(pm), ultracode: u}
}

// resolveStart fills params (a session.start's, with the caller's own launcher, model, effort and tier, if any) with
// what the new Agent runs on: the tier, then Model configuration › Agents. It answers the caller's own pick, for
// fitLauncher.
func (s *Service) resolveStart(ctx context.Context, params map[string]any) (startPick, error) {
	own := pickOf(params)
	if err := s.applyStartTier(ctx, params); err != nil {
		return own, err
	}
	return own, s.applyModel(ctx, "agent.new", params)
}

// startAgent is what a start's launcher runs on the computer it starts on (fitLauncher): the CLI (claude, codex, a
// runtime's own such as paseo; "" when nothing says), and whether that agent asks for approval unless its runtime's
// switch is on, which a start in bypassPermissions turns on (proto.Launcher.AutoAccept: Paseo's Auto Accept).
type startAgent struct {
	agent           string
	source          string // the selected launcher's provenance, retained through fitting and health detours
	autoAccept      bool
	permissionModes proto.PermissionModeSet
	harness         *proto.HarnessCapabilities
}

// startAgentOf is what launcher l runs.
func startAgentOf(l proto.Launcher) startAgent {
	return startAgent{agent: l.AgentType, source: l.Source, autoAccept: l.AutoAccept, permissionModes: l.PermissionModes, harness: l.Harness}
}

func (a startAgent) supportsPermissionMode(mode string) bool {
	if a.source == "persona" { // its settings take each of the modes, and one that its CLI has no word for asks
		return permissionModeSupported(a.agent, 0, mode)
	}
	if a.harness != nil && len(a.harness.SupportedPermissionModes) != 0 {
		return mode == "" || slices.Contains(a.harness.SupportedPermissionModes, mode)
	}
	return permissionModeSupported(a.agent, a.permissionModes, mode)
}

// fitNewLauncher applies a new Agent's defaults using the launcher actually available on its destination.
// Resumes call fitLauncher directly and keep their existing execution settings.
func (s *Service) fitNewLauncher(ctx context.Context, m Device, own startPick, params map[string]any) (string, startAgent, error) {
	note, agent, err := s.fitLauncher(ctx, m, own, params)
	if err == nil {
		if mode, _ := params["permission_mode"].(string); mode == "" {
			mode = proto.ModeBypass
			if agent.harness != nil {
				mode = cmp.Or(agent.harness.DefaultPermissionMode, mode)
			}
			if agent.supportsPermissionMode(mode) {
				params["permission_mode"] = mode
			}
		}
	}
	return note, agent, err
}

// allowAll: the Agents Persona itself starts on the launcher (startAgent, a planned task, a read-only one too) run with
// Allow all, bypassPermissions: Claude Code's, and, by the owner's decision (#8141), those whose approval is a switch
// Allow all turns on (Paseo's providers with Auto Accept: Grok and its other ACP providers, OpenCode), which otherwise
// ask for every tool and leave a card the assistant never answers, and the Antigravity CLI (agy), whose worker would
// otherwise stop at its own approval prompt in the pane (--dangerously-skip-permissions, node/workagent.go). Codex keeps
// its sandbox, on Paseo as in a terminal: its tasks take the settled mode (tasks_permission.go). A start a person makes
// (New Agent) keeps the mode they chose.
func (a startAgent) allowAll() bool { return a.agent == "claude" || a.agent == "agy" || a.autoAccept }

// allowAllOver: a task's mode gives way to Allow all, always on Claude Code and an Auto Accept provider (their planned
// tasks run in it), only when it has none on agy, whose start runs in the mode it names (node/workagent.go).
func (a startAgent) allowAllOver(mode string) bool {
	return a.allowAll() && (a.agent != "agy" || mode == "")
}

// fitLauncher holds params' launcher (resolveStart's) to what computer m can start. One the caller named, or an
// explicit tier resolved to, that m does not have is refused, naming the ones it has: both are caller choices the
// start must not quietly replace (#12032). One a default gave (only the agent.new binding or a profile) gives way to
// one m has (launcherInstead), with that launcher's own default model and the caller's effort; note says so in the
// user's language, for the task's why and the tool's answer. A list that can't be read (m offline, a timeout) counts
// as having it, as mainChatFit does: nothing is refused or replaced on a guess. What the launcher runs comes from the
// same list, so a caller changing permissions by it does not have to ask for it again.
func (s *Service) fitLauncher(ctx context.Context, m Device, own startPick, params map[string]any) (note string, agent startAgent, err error) {
	name, _ := params["launcher"].(string)
	if proto.IsExternalLauncher(name) {
		return "", startAgent{}, i18n.Err("external-adapter.purpose_unsupported")
	}
	// The node runs a Persona-managed launcher through personad launch, so its shell list need not name it, and is not
	// asked. A default out of m's scope gives way like any other m does not have; a named one is refused where the start is
	// sent, which says why (launcherScopeErr).
	if l, ok := s.managedNamed(ctx, name); ok && (own.explicitLauncher() || s.launcherScopeErr(ctx, m.ID, name) == nil) {
		return "", startAgentOf(likeItsCLI(l.Launcher(), s.lastSeenList(ctx, m.ID))), nil
	}
	here := withUnhidden(ctx, name) // a hidden default still runs (#4659)
	list, known := s.launchersHere(here, m.ID)
	if !known {
		list = s.lastSeenLaunchers(here, m.ID)
	}
	l, listed := launcherNamed(list, cmp.Or(name, "claude"))
	switch {
	case !known && !listed && (name == "" || name == "claude"):
		return "", startAgent{agent: "claude"}, nil
	case !known, listed && name != "":
		return "", startAgentOf(l), nil
	}
	if own.explicitLauncher() {
		return "", startAgent{}, i18n.Err("assistant-tasks.launcher_not_on_machine", i18n.Args{
			"machine": firstNonEmpty(m.Name, m.ID), "launcher": name, "launchers": strings.Join(launcherNamesOn(m, list), ", "),
		})
	}
	to := launcherInstead(m, list)
	if to == "" {
		return "", startAgent{}, i18n.Err("assistant-tasks.launcher_not_on_machine", i18n.Args{
			"machine": firstNonEmpty(m.Name, m.ID), "launcher": name, "launchers": strings.Join(launcherNamesOn(m, list), ", "),
		})
	}
	for _, k := range []string{"model", "effort", "model_fingerprint", "speed", "permission_mode"} {
		delete(params, k)
	}
	params["launcher"] = to
	if own.effort != "" {
		params["effort"] = own.effort
	}
	if own.speed != "" {
		params["speed"] = own.speed
	}
	if own.permission != "" {
		params["permission_mode"] = own.permission
	}
	if err := s.applyModel(ctx, "agent.new", params); err != nil {
		return "", startAgent{}, err
	}
	s.logf("start on %s: launcher %s is not there, using %s", m.ID, name, to)
	note = i18n.T(s.lang(ctx), "assistant-tasks.launcher_swapped", i18n.Args{
		"launcher": name, "machine": firstNonEmpty(m.Name, m.ID), "to": to,
	})
	current, _ := params["launcher"].(string)
	l, _ = launcherNamed(list, current)
	return note, startAgentOf(l), nil
}

// nameTaskLauncher reads what conversation sid named for task t on computer m: a model written "<launcher>/<model>" names
// both, and "<launcher>/" the launcher with its own model. It was sent whole to the default launcher's CLI as a model's
// name. Main names any launcher, for the owner; another conversation keeps to those the owner has Agents start on. The
// whole is a model id where the launcher that would run it lists it so, or no computer has a launcher of the first part.
func (s *Service) nameTaskLauncher(ctx context.Context, sid string, m Device, t *PlanTask) error {
	name, model, both := strings.Cut(t.Model, "/")
	if !both || t.Launcher != "" || !s.launcherSomewhere(ctx, m.ID, name) {
		return nil
	}
	runs := *t
	if err := s.applyTaskTier(ctx, &runs); err != nil {
		return err
	}
	if s.launcherModelSet(ctx, m.ID, s.startLauncher(ctx, runs.Launcher))[t.Model] {
		return nil
	}
	if !s.isMain(ctx, sid) { // only the owner's Agents launcher and tiers, with a profile in use or without
		own, err := s.agentLaunchers(ctx)
		if err == nil && !own.has(name, "") {
			err = notAnAgentsLauncher(name)
		}
		if err != nil {
			return err
		}
	}
	if err := s.launcherScopeErr(ctx, m.ID, name); err != nil {
		return err
	}
	t.Launcher, t.NamedLauncher, t.Model = name, name, model
	return nil
}

// launcherSomewhere: name is a launcher: a CLI's own or one kept in Persona, one that machine lists now, or one that some
// other computer was last seen with. A direct API provider that no Agent starts on (finishModel) is none.
func (s *Service) launcherSomewhere(ctx context.Context, machine, name string) bool {
	if l, ok := s.managedNamed(ctx, name); ok && l.Kind == "api" && !messagesAPI(l.API) {
		return false
	}
	if s.namedCLI(ctx, machine, name) != "" {
		return true
	}
	here, _ := s.launchersHere(withUnhidden(ctx, name), machine)
	if _, ok := launcherNamed(here, name); ok {
		return true
	}
	return slices.ContainsFunc(s.zshrcLaunchers(ctx, false), func(z zshrcLaunchers) bool {
		_, ok := launcherNamed(z.Launchers, name)
		return ok
	})
}

// taskModelRefusal refuses the model a caller named for a task when launcher, which runs the task on machine, would be sent
// a name it cannot run: one that a catalog-only launcher does not list, or, where the launcher was not named with it, one
// that only other launchers of the computer list. A model that no list has passes: a CLI runs more ids than it lists.
func (s *Service) taskModelRefusal(ctx context.Context, machine, launcher, model string, named bool) error {
	if model == "" || s.launcherHasModel(ctx, machine, launcher, model) {
		return nil
	}
	if l, _ := s.managedNamed(ctx, launcher); l.CatalogOnly {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments, catalogRefusal(l, model))
	}
	own, err := s.agentLaunchers(ctx)
	if err != nil || named || own.has(launcher, model) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, _ := s.launchersHere(ctx, machine)
	var with []string
	for _, l := range list {
		if l.Name != launcher && s.launcherModelSet(ctx, machine, l.Name) != nil && s.launcherHasModel(ctx, machine, l.Name, model) {
			with = append(with, l.Name)
		}
	}
	if with == nil {
		return nil
	}
	return proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf(`launcher %q runs this task and does not list model %q; on %s these do: %s. Give model as "<launcher>/%s" to say which one runs it`,
		launcher, model, machine, strings.Join(with, ", "), model))
}

// launchersHere is what machine can start, as pickerLaunchers lists it: its own launchers but the hidden ones, the
// managed ones and those hub.json names for it (a wrapper the node may not list, configuredLauncher). known false when
// its list can't be read, or the answer names none of its own: a node that read its shell lists plain claude at least
// (node mergeLaunchers), so such an answer is no list. The hub-added built-in is not evidence of a readable list.
func (s *Service) launchersHere(ctx context.Context, machine string) (list []proto.Launcher, known bool) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := s.machineLaunchers(cctx, machine)
	if err != nil || !slices.ContainsFunc(list, func(l proto.Launcher) bool {
		return l.Source != "persona" && l.Source != "builtin"
	}) {
		return nil, false
	}
	return s.pickerLaunchersFrom(ctx, machine, list), true
}

// launcherInstead is the launcher a default m does not have gives way to: plain claude when m has Claude Code (its
// node said a version, or its list names claude), else the first in its list that starts an agent with a prompt, else
// "" when the machine has no startable launcher.
func launcherInstead(m Device, list []proto.Launcher) string {
	if m.ClaudeVersion != "" || slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == "claude" }) {
		return "claude"
	}
	if i := slices.IndexFunc(list, func(l proto.Launcher) bool {
		return startableLauncher(l) || (l.Name != "" && !proto.IsExternalLauncher(l.Name) && l.Source != proto.ExternalLauncherSource &&
			l.AgentType == "agy")
	}); i >= 0 {
		return list[i].Name
	}
	return ""
}

// startableLauncher: l starts an agent with a prompt: one of the machine's own, or a managed one (healthLaunchers).
func startableLauncher(l proto.Launcher) bool {
	return l.Name != "" && !proto.IsExternalLauncher(l.Name) && l.Source != proto.ExternalLauncherSource &&
		(l.Source == "" || machineSource(l.Source) || compat.Source(l.Source) == "persona")
}

// launcherNamesOn are the names a refusal lists: plain claude first when m has Claude Code, then its list's.
func launcherNamesOn(m Device, list []proto.Launcher) []string {
	var names []string
	if m.ClaudeVersion != "" {
		names = append(names, "claude")
	}
	for _, l := range list {
		if l.Name != "" && !slices.Contains(names, l.Name) {
			names = append(names, l.Name)
		}
	}
	return names
}

// kindName is how a refusal names a kind of agent: the harness's name, or the kind itself for one Persona has no name
// for.
func kindName(kind string) string {
	switch kind {
	case "claude", "codex", "agy":
		return harnessName(kind)
	}
	return kind
}
