package assistant

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	pickercatalog "github.com/shannon0321/jarvis/server/internal/assistant/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// launcherListing is a node's launchers.list: the launchers, and the shell and rc file they came from ("" from an
// older node).
type launcherListing struct {
	Source    string       `json:"source,omitempty"`
	Launchers launcherList `json:"launchers"`
	Shell     string       `json:"shell"`
	RCFile    string       `json:"rc_file"`
}

// listLaunchers asks one online machine for its list, giving it launcherSyncTimeout in total.
// Ordinary lists never load external sources; those use their own handshake-gated, source-scoped RPC.
func (s *Service) listLaunchers(ctx context.Context, d Device, refresh ...bool) (launcherListing, error) {
	if !d.Online {
		return launcherListing{}, apierr.ErrOffline
	}
	cctx, cancel := context.WithTimeout(ctx, launcherSyncTimeout)
	defer cancel()
	read := func(ctx context.Context, params map[string]any) (launcherListing, error) {
		var res launcherListing
		err := s.call(ctx, d.ID, DeviceLaunchersList, params, &res)
		return res, err
	}
	var res launcherListing
	var err error
	if len(refresh) > 0 && refresh[0] {
		// Retry starts a real scan. Reserve part of the same budget for the last node snapshot if the scan is slow
		// or fails. Execution recovery uses machineLaunchersOn and requires a successful scan.
		reserve := min(time.Second, launcherSyncTimeout/2)
		rctx, stop := context.WithTimeout(cctx, launcherSyncTimeout-reserve)
		res, err = read(rctx, map[string]any{"refresh": true})
		stop()
		if err != nil && cctx.Err() == nil {
			cached, cacheErr := read(cctx, map[string]any{"cache_only": true})
			if cacheErr == nil && len(cached.Launchers) > 0 {
				return cached, nil
			}
		}
	} else {
		res, err = read(cctx, map[string]any{})
	}
	if err != nil && cctx.Err() != nil && ctx.Err() == nil {
		err = context.DeadlineExceeded
	}
	return res, err
}

// configuredLauncher is machine's hub.json launcher name (machines[].launchers, in the hello): a wrapper the node may
// not list, the agent the user said it runs. The node runs a launcher it does not list only when it is vouched for
// like this (configured, node runnableLauncher).
func (s *Service) configuredLauncher(ctx context.Context, machine, name string) (proto.Launcher, bool) {
	if proto.IsExternalLauncher(name) {
		return proto.Launcher{}, false
	}
	for _, l := range s.hello(ctx).Models.Launchers[machine] {
		if l.Name == name {
			return l, true
		}
	}
	return proto.Launcher{}, false
}

// launcherParams are a node launcher method's params for name on machine: configured (and its agent_type) when
// hub.json names it there.
func (s *Service) launcherParams(ctx context.Context, machine, name string, params map[string]any) map[string]any {
	params["name"] = name
	if l, ok := s.configuredLauncher(ctx, machine, name); ok {
		params["configured"] = true
		if l.AgentType != "" {
			params["agent_type"] = l.AgentType
		}
	}
	return params
}

// machineSource: a launcher a machine defines itself, a ~/.zshrc function or alias ("zshrc") or a wrapper script on
// its PATH ("path", node/pathlaunchers.go); its page shows its text and what a probe found.
func machineSource(source string) bool { return source == "zshrc" || source == "path" }

// listedRCLauncher: Settings › Model providers lists l from a computer's list. A runtime's launcher without model
// configuration (node/runtimes.go) is not.
func listedRCLauncher(l proto.Launcher) bool {
	return !proto.IsExternalLauncher(l.Name) && l.Source != proto.ExternalLauncherSource &&
		(l.Source == "" || machineSource(l.Source) || l.AgentType == "agy")
}

// launcherViews is the whole list: managed first (newest last), then ~/.zshrc ones by name; hidden ones flagged.
func (s *Service) launcherViews(ctx context.Context) []LauncherView {
	return s.launcherViewsOf(ctx, s.zshrcLaunchers(ctx, false))
}

func (s *Service) launcherViewsOf(ctx context.Context, zshrc []zshrcLaunchers) []LauncherView {
	return s.launcherViewsFrom(ctx, zshrc, s.storedLaunchers(ctx))
}

func (s *Service) launcherViewsFrom(ctx context.Context, zshrc []zshrcLaunchers, stored []storedLauncher) []LauncherView {
	var out []LauncherView
	managed := map[string]bool{}
	for _, l := range stored {
		managed[l.Name] = true
		out = append(out, s.launcherView(l))
	}
	hidden := s.hiddenLaunchers(ctx)
	byName := map[string]*LauncherView{}
	unrestrictedModes := map[string]bool{}
	var names []string
	for _, m := range zshrc {
		for _, l := range m.Launchers {
			if managed[l.Name] || l.Name == "claude" || !listedRCLauncher(l) {
				continue
			}
			v := byName[l.Name]
			if v == nil {
				src := "zshrc"
				if l.Source != "" {
					src = l.Source
				}
				v = &LauncherView{Name: l.Name, Source: src, Agent: l.Agent, AgentType: l.AgentType, BaseURL: l.BaseURL, Model: l.Model, Hidden: slices.Contains(hidden, l.Name), PermissionModes: l.PermissionModes, builtinCompanion: l.BuiltinCompanion, modelRunMachines: []string{}}
				byName[l.Name] = v
				names = append(names, l.Name)
				if l.PermissionModes == 0 {
					unrestrictedModes[l.Name] = true
				}
			} else if l.PermissionModes == 0 {
				unrestrictedModes[l.Name] = true
				v.PermissionModes = 0
			} else if !unrestrictedModes[l.Name] {
				v.PermissionModes |= l.PermissionModes
			}
			v.Machines = append(v.Machines, m.MachineID)
			if l.BuiltinCompanion {
				v.builtinCompanion = true
			}
			if modelRunSourceSupported(l.Source, l.AgentType, l.BuiltinCompanion) && !slices.Contains(v.modelRunMachines, m.MachineID) {
				v.modelRunMachines = append(v.modelRunMachines, m.MachineID)
			}
			if rc := cmp.Or(m.Sync.RCFile, defaultRCFile); v.Source == "zshrc" && !slices.Contains(v.RCFiles, rc) {
				v.RCFiles = append(v.RCFiles, rc)
			}
			if m.Sync.State != "" && m.Sync.State != "ok" {
				v.Stale = append(v.Stale, m.MachineID) // the machine's last list: it is offline or did not answer now
			}
		}
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, *byName[n])
	}
	return out
}

// builtinClaude is the plain `claude` of every machine that has Claude Code (the default launcher, “Claude Code
// default” in Model Configuration; assistant.launcher "claude"): one view, its machines and their versions. ok false
// when no machine is known to have it, or a provider added in Persona took the name.
func (s *Service) builtinClaude(ctx context.Context, zshrc []zshrcLaunchers) (LauncherView, bool) {
	if slices.ContainsFunc(s.storedLaunchers(ctx), func(l storedLauncher) bool { return l.Name == "claude" }) {
		return LauncherView{}, false
	}
	// hidden like an rc-file launcher (#4384): out of the pickers, shown under Hidden to restore
	v := LauncherView{Name: "claude", Source: "builtin", AgentType: "claude", Versions: map[string]string{}, Hidden: slices.Contains(s.hiddenLaunchers(ctx), "claude")}
	for _, m := range zshrc {
		listed := slices.ContainsFunc(m.Launchers, func(l proto.Launcher) bool { return l.Name == "claude" })
		if m.ClaudeVersion == "" && !listed {
			continue
		}
		v.Machines = append(v.Machines, m.MachineID)
		if m.ClaudeVersion != "" {
			v.Versions[m.MachineID] = m.ClaudeVersion
		}
		if m.Sync.State != "" && m.Sync.State != "ok" {
			v.Stale = append(v.Stale, m.MachineID)
		}
	}
	return v, len(v.Machines) > 0
}

// launcherSyncList is every machine's sync state, in the machines' order (the ones asked).
func launcherSyncList(zshrc []zshrcLaunchers) []LauncherSync {
	out := []LauncherSync{}
	for _, m := range zshrc {
		if m.Sync.State != "" {
			out = append(out, m.Sync)
		}
	}
	return out
}

// machineLaunchers is what a machine can start (the pickers: new chat, the assistant's model): its own launchers
// (the node's list) but the hidden ones, its reported built-in claude, then the managed ones.
func (s *Service) machineLaunchers(ctx context.Context, machine string) ([]proto.Launcher, error) {
	list, _, err := s.machineLaunchersKnown(ctx, machine)
	return list, err
}

type launcherRefreshKey struct{}
type launcherReadCacheKey struct{}

// withLauncherRefresh asks the node to replace its ordinary one-minute shell-launcher snapshot. It is used only for
// bounded recovery of a specific Assistant launcher, not ordinary picker loads.
func withLauncherRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, launcherRefreshKey{}, true)
}

// machineLaunchersKnown is machineLaunchers, and whether the node sent a list: known distinguishes an explicit node
// list (including []) from a missing/null catalog on an older node.
func (s *Service) machineLaunchersKnown(ctx context.Context, machine string) (list []proto.Launcher, known bool, err error) {
	var res launcherListing
	params := map[string]any{}
	if refresh, _ := ctx.Value(launcherRefreshKey{}).(bool); refresh {
		params["refresh"] = true
	} else if cacheOnly, _ := ctx.Value(launcherReadCacheKey{}).(bool); cacheOnly {
		params["cache_only"] = true
	}
	if err := s.call(ctx, machine, DeviceLaunchersList, params, &res); err != nil {
		return nil, false, err
	}
	return s.machineLaunchersFrom(ctx, machine, res.Launchers, true), res.Launchers != nil, nil
}

// machineLaunchersFrom is machine's list from listed, its node's answer. ask: a provider's own-service rule may ask the
// node as the pickers do (usableOn); false goes by what it said before only (usableOnAsking), for a status that asks no
// node.
func (s *Service) machineLaunchersFrom(ctx context.Context, machine string, listed launcherList, ask bool) []proto.Launcher {
	d, _ := s.device(ctx, machine)
	hidden := s.hiddenLaunchers(ctx)
	// Only the providers in this computer's scope: one out of it is not named to the node, whose own launcher by
	// that name (if any) is what runs there.
	managed := slices.DeleteFunc(slices.Clone(s.storedLaunchers(ctx)), func(m storedLauncher) bool {
		return proto.IsExternalLauncher(m.Name) || !s.usableOnAsking(ctx, m, machine, ask)
	})
	out := make([]proto.Launcher, 0, len(listed)+len(managed))
	for _, l := range listed {
		if (proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource) && !d.ExternalInventory {
			continue // a historical snapshot never replaces the current node's enabled-source handshake
		}
		if slices.Contains(hidden, l.Name) || slices.ContainsFunc(managed, func(m storedLauncher) bool { return m.Name == l.Name }) {
			continue
		}
		l.Source = cmp.Or(l.Source, "zshrc") // a runtime's launcher (node/runtimes.go) keeps its own source, e.g. "dsh"
		out = append(out, l)
	}
	// The node leaves plain claude out when its shell has another Claude launcher. devices.list's version is the
	// same installation signal used by the built-in provider and Agent-start fallback, and works with older nodes.
	if d.ClaudeVersion != "" && !slices.Contains(hidden, "claude") &&
		!slices.ContainsFunc(out, func(l proto.Launcher) bool { return l.Name == "claude" }) {
		out = append(out, likeItsCLI(proto.Launcher{Name: "claude", Source: "builtin", AgentType: "claude"}, listed))
	}
	for _, m := range managed {
		if m.Kind != "api" {
			out = append(out, likeItsCLI(m.Launcher(), listed))
		}
	}
	return out
}

// pickerLaunchers is what machine can start, as New Agent's picker lists it: machineLaunchers with hub.json's
// launchers for it applied (sessionLaunchers).
func (s *Service) pickerLaunchers(ctx context.Context, machine string) ([]proto.Launcher, error) {
	ls, _, err := s.pickerLaunchersKnown(ctx, machine)
	return ls, err
}

func (s *Service) pickerLaunchersKnown(ctx context.Context, machine string) ([]proto.Launcher, bool, error) {
	ls, known, err := s.machineLaunchersKnown(ctx, machine)
	if err != nil {
		return nil, false, err
	}
	return s.pickerLaunchersFrom(ctx, machine, ls), known, nil
}

func (s *Service) pickerLaunchersFrom(ctx context.Context, machine string, ls []proto.Launcher) []proto.Launcher {
	return sessionLaunchers(ls, s.hello(ctx).Models.Launchers[machine])
}

// assistantPickerLaunchers bounds live shell discovery to the launcher sync deadline. If the shell is slow to start,
// the machine's last known shell launchers and scoped Persona providers can still populate the main chat's menu,
// including providers that cannot run here and why.
func (s *Service) assistantPickerLaunchers(ctx context.Context, d Device, refresh bool, lang i18n.Lang) (picker, fits []proto.Launcher, unavailable []unavailableLauncher, err error) {
	var syncErr error
	if d.ExternalInventory {
		picker, err = s.externalPickerLaunchers(ctx, d, refresh)
		if err != nil {
			return nil, nil, nil, err
		}
	} else {
		var listing launcherListing
		listing, syncErr = s.listLaunchers(ctx, d, refresh)
		if syncErr != nil {
			if ctx.Err() != nil || apierr.NodeCode(syncErr) != "timeout" {
				return nil, nil, nil, syncErr
			}
			listing = launcherListing{}
			lastSeen, _ := s.zshrcLaunchersLastSeen(ctx)
			if i := slices.IndexFunc(lastSeen, func(m zshrcLaunchers) bool { return m.MachineID == d.ID }); i >= 0 {
				// A saved runtime advertisement does not establish that the runtime is still connected.
				for _, l := range lastSeen[i].Launchers {
					if l.Source == "" || machineSource(l.Source) {
						listing.Launchers = append(listing.Launchers, l)
					}
				}
			}
		}
		picker = s.pickerLaunchersSeen(ctx, d.ID, listing.Launchers, true)
	}
	fits, err = s.assistantLaunchersOf(ctx, d.ID, picker)
	if err != nil {
		return nil, nil, nil, err
	}
	unavailable = s.mainChatUnavailable(ctx, d.ID, picker, fits, lang)
	if len(fits) == 0 && len(unavailable) == 0 {
		err = syncErr
	}
	return picker, fits, unavailable, err
}

// pickerLaunchersSeen is pickerLaunchers from seen, machine's own launchers as last seen, without asking its node for
// them: the same rule (machineLaunchersFrom: a Persona-managed provider in the computer's scope takes the place of its
// own launcher by that name, a hidden one is left out), then hub.json's launchers for it (sessionLaunchers). ask is
// machineLaunchersFrom's: false asks the node nothing at all.
func (s *Service) pickerLaunchersSeen(ctx context.Context, machine string, seen launcherList, ask bool) []proto.Launcher {
	return s.pickerLaunchersFrom(ctx, machine, s.machineLaunchersFrom(ctx, machine, seen, ask))
}

// assistantLaunchers are the machine's launchers backed by a provider the main conversation supports.
func (s *Service) assistantLaunchers(ctx context.Context, machine string) ([]proto.Launcher, error) {
	picker, err := s.pickerLaunchers(ctx, machine)
	if err != nil {
		return nil, err
	}
	return s.assistantLaunchersOf(ctx, machine, picker)
}

// assistantProviders are the launcher names whose current, merged configuration supports the main conversation on
// machine. picker is the node's current list; managed and direct Messages providers are added from their stored records.
func (s *Service) assistantProviders(ctx context.Context, machine string, picker []proto.Launcher) (map[string]bool, error) {
	p, err := s.modelPurposeDef(ctx, "assistant")
	if err != nil {
		return nil, err
	}
	p.MachineID = machine
	stored := s.storedLaunchers(ctx)
	current := slices.Clone(picker)
	for _, managed := range stored {
		if _, listed := launcherNamed(current, managed.Name); !listed {
			l := likeItsCLI(managed.Launcher(), picker)
			l.Assistant = l.Assistant || picker == nil && l.AgentType == "agy"
			current = append(current, l)
		}
	}
	current = sessionLaunchers(current, s.hello(ctx).Models.Launchers[machine])
	hidden := s.hiddenLaunchers(ctx)
	allowed := map[string]bool{}
	for _, l := range current {
		if l.Name == "" || slices.Contains(hidden, l.Name) && compat.Source(l.Source) != "persona" {
			continue
		}
		if s.modelLauncherCompatible(p, l, stored) {
			allowed[l.Name] = true
		}
	}
	return allowed, nil
}

// assistantLaunchersOf is assistantLaunchers from the machine's picker list (pickerLaunchers).
func (s *Service) assistantLaunchersOf(ctx context.Context, machine string, picker []proto.Launcher) ([]proto.Launcher, error) {
	ctx = withSettingsMemo(ctx)
	allowed, err := s.assistantProviders(ctx, machine, picker)
	if err != nil {
		return nil, err
	}
	stored := s.storedLaunchers(ctx)
	out := []proto.Launcher{}
	seen := map[string]bool{}
	for _, l := range picker {
		if allowed[l.Name] {
			out = append(out, l)
			seen[l.Name] = true
		}
	}
	// Ordinary Agent lists omit direct API providers; Messages providers are already sent to nodes as launchers.
	for _, l := range stored {
		if l.Kind == "api" && allowed[l.Name] && !seen[l.Name] && s.usableOn(ctx, l, machine) {
			out = append(out, likeItsCLI(l.Launcher(), picker))
		}
	}
	return out, nil
}

// launcherHasModel: whether the launcher offers model (its id or what an alias resolves to), from its list as it was
// a few minutes ago at most, or the user typed it for this launcher and machine before (models_custom.go). Unknown (an
// agent with no list, a failed call) counts as yes.
func (s *Service) launcherHasModel(ctx context.Context, machine, launcher, model string) bool {
	_, ok := s.resolveLauncherModel(ctx, machine, launcher, model)
	return ok
}

// resolveLauncherModel is model as the launcher's own spelling, and whether the launcher offers it at all. An unknown
// list (an agent with no list, a failed call) counts as yes and keeps model. An exact id passes as it is; a transcript
// echo the gateway rewrote — routed under a prefix, or with/without the 1M marker — folds to the declared id (or stays,
// as a remembered typed id). A model in no list and no remembered id is not offered: ok false.
func (s *Service) resolveLauncherModel(ctx context.Context, machine, launcher, model string) (string, bool) {
	if l, ok := s.managedNamed(ctx, launcher); ok && l.CatalogOnly {
		id := cmp.Or(model, l.Model)
		return id, slices.ContainsFunc(l.Models, func(m proto.ProviderModel) bool { return m.ID == id })
	}
	set := s.launcherModelSet(ctx, machine, launcher)
	if set == nil {
		return model, true
	}
	if set[model] {
		return model, true
	}
	declared := s.declaredLauncherModels(ctx, machine, launcher)
	base := proto.TrimModelWindow(model)
	for _, d := range declared {
		if strings.EqualFold(base, proto.TrimModelWindow(d)) || proto.SameLauncherModel(model, d) {
			if s.isCustomModel(ctx, machine, launcher, model) {
				return model, true
			}
			return d, true
		}
	}
	if norm := proto.NormalizeSessionModel(model, declared); norm != model && set[norm] {
		return norm, true
	}
	if s.isCustomModel(ctx, machine, launcher, model) {
		return model, true
	}
	return "", false
}

// declaredLauncherModels is every id the launcher declared in its cached list (ids, resolved ids, folded aliases). The
// list is read through launcherModelSet first, so it is there; unknown is nil.
func (s *Service) declaredLauncherModels(ctx context.Context, machine, launcher string) []string {
	key := launcherModelCacheKey(ctx, machine, launcher)
	c := &s.models
	c.cacheMu.Lock()
	if c.cacheAt != nil && time.Since(c.cacheAt[key]) < 5*time.Minute {
		out := c.declared[key]
		c.cacheMu.Unlock()
		return out
	}
	c.cacheMu.Unlock()
	s.launcherModelSet(ctx, machine, launcher)
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	return c.declared[key]
}

// launcherModelSet is the launcher's own /model list on machine (ids and what aliases resolve to), as it was a few
// minutes ago at most; nil when it is not known (an agent with no list, a failed call).
func (s *Service) launcherModelSet(ctx context.Context, machine, launcher string) map[string]bool {
	key := launcherModelCacheKey(ctx, machine, launcher)
	c := &s.models
	c.cacheMu.Lock()
	if c.cacheAt != nil && time.Since(c.cacheAt[key]) < 5*time.Minute {
		set := c.have[key]
		c.cacheMu.Unlock()
		return set
	}
	c.cacheMu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.askLauncherModels(cctx, machine, launcher, false)
	if err != nil {
		return nil
	}
	set, declared, aliases, defaultModel := models.CatalogIndex(res)
	if len(set) == 0 {
		return nil
	}
	c.cacheMu.Lock()
	if c.cacheAt == nil {
		c.cacheAt, c.have = map[string]time.Time{}, map[string]map[string]bool{}
	}
	if c.declared == nil {
		c.declared, c.efforts = map[string][]string{}, map[string][]string{}
	}
	if c.aliases == nil {
		c.aliases, c.defaults = map[string]map[string]string{}, map[string]string{}
	}
	c.cacheAt[key], c.have[key], c.declared[key] = time.Now(), set, declared
	c.efforts[key] = nil
	for _, m := range res.Models {
		c.efforts[key] = append(c.efforts[key], m.Efforts...)
	}
	c.aliases[key], c.defaults[key] = aliases, defaultModel
	c.cacheMu.Unlock()
	return set
}

// acceptsEffort is modelcatalog.Accepts for launcher name on machine ("": on a computer it may run on), whose CLI is the
// one last seen there. Only a level which that CLI does not declare is looked for in what the launcher's models list, as
// they were a few minutes ago at most.
func (s *Service) acceptsEffort(ctx context.Context, machine, name, effort string) bool {
	if effort == "" {
		return true
	}
	machines := []string{machine}
	if machine == "" {
		machines = s.launcherComputers(ctx, name)
	}
	return slices.ContainsFunc(machines, func(machine string) bool {
		return modelcatalog.Accepts(s.launcherCLISeen(ctx, machine, name), nil, effort)
	}) || slices.ContainsFunc(machines, func(machine string) bool { return s.listsEffort(ctx, machine, name, effort) })
}

// listsEffort: a model that launcher name lists on machine has the level effort.
func (s *Service) listsEffort(ctx context.Context, machine, name, effort string) bool {
	s.launcherModelSet(ctx, machine, name)
	s.models.cacheMu.Lock()
	defer s.models.cacheMu.Unlock()
	return slices.Contains(s.models.efforts[launcherModelCacheKey(ctx, machine, name)], effort)
}

// checkAnswerEffort is acceptsEffort for a launcher that answers on machine without an Agent: in a conversation of the
// assistant's (launcherPurpose) or a background call. Its level goes with every message, so refused is the answer to one
// that the computer's node would refuse each time: of a launcher that is another CLI since the list was kept (now: it is
// asked), of one nobody knows, which the node takes for Claude Code, or on an older node (olderNodeRefuses).
func (s *Service) checkAnswerEffort(ctx context.Context, machine, name, effort string, now bool, refused error) error {
	if effort == "" || slices.Contains(proto.EffortLevels, effort) {
		return nil // every CLI has it
	}
	cli := ""
	if now {
		cli = s.launcherCLI(ctx, machine, name)
	}
	cli = cmp.Or(cli, s.launcherCLISeen(ctx, machine, name), harnesspolicy.NamedCLI(name))
	if !modelcatalog.Accepts(cli, nil, effort) && !s.listsEffort(ctx, machine, name, effort) {
		return refused
	}
	if s.olderNodeRefuses(ctx, machine, cli, effort) {
		d, _ := s.device(ctx, machine)
		return i18n.Err("assistant-models.err_effort_older_node", i18n.Args{"machine": cmp.Or(d.Name, machine), "effort": effort})
	}
	return nil
}

// olderNodeRefuses: machine's node came before nodeproto.CatalogEfforts and refuses effort, which not every CLI has, with
// each message that a launcher of cli answers without an Agent. It judges by the CLI's own levels, and takes a
// companion's conversation for Claude Code's.
func (s *Service) olderNodeRefuses(ctx context.Context, machine, cli, effort string) bool {
	if nodes, ok := s.physicalDevices().(nodeAnnouncer); ok && nodes.NodeAnnounced(machine, nodeproto.CatalogEfforts) {
		return false
	}
	e, _ := harnesspolicy.EngineOf(cli)
	return !modelcatalog.Accepts(cli, nil, effort) || launcherPurpose(ctx) != "" && !e.Harness.AssistantBackend
}

// leaveOutRefusedEffort takes a level that machine's older node would refuse out of an assistant.send: one saved for
// another computer, or together with Agents. The conversation then answers at its model's own level, as its row shows.
func (s *Service) leaveOutRefusedEffort(ctx context.Context, machine string, params map[string]any) {
	effort, _ := params["effort"].(string)
	name, _ := params["launcher"].(string)
	if effort == "" || effort == "auto" || name == "" || slices.Contains(proto.EffortLevels, effort) {
		return
	}
	cli := cmp.Or(s.launcherCLISeen(ctx, machine, name), harnesspolicy.NamedCLI(name))
	if s.olderNodeRefuses(withLauncherPurpose(ctx, "assistant"), machine, cli, effort) {
		delete(params, "effort")
		s.logf("[%s] %s answers at its model's own effort: the node there is too old for %s", machine, name, effort)
	}
}

type effortMemoKey struct{}

// withEffortMemo lets checkBindingEffort judge a level of a launcher once for the rest of ctx: a check that is made again
// under a lock asks no computer again.
func withEffortMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, effortMemoKey{}, &sync.Map{})
}

// launcherComputers are the computers launcher name may run on: the scope of a provider kept in Persona, else those last
// seen with it, else the assistant's.
func (s *Service) launcherComputers(ctx context.Context, name string) []string {
	if m, ok := s.managedNamed(ctx, name); ok && len(m.ScopeMachines) > 0 {
		if m.Share == shareSelected {
			return m.ScopeMachines
		}
		return append([]string{s.settings(ctx).MachineID}, m.ScopeMachines...) // the owner's own, and the work ones it names
	}
	var machines []string
	seen, _ := s.zshrcLaunchersLastSeen(ctx)
	for _, z := range seen {
		if _, ok := launcherNamed(z.Launchers, name); ok {
			machines = append(machines, z.MachineID)
		}
	}
	if machines == nil {
		machines = []string{s.settings(ctx).MachineID}
	}
	return machines
}

// launcherModelResolution reads the alias and default relationships alongside launcherModelSet's cached ids. A failed
// or empty model read is unknown, not proof that a reply from another model belongs to this binding.
func (s *Service) launcherModelResolution(ctx context.Context, machine, launcher string) (map[string]string, string) {
	key := launcherModelCacheKey(ctx, machine, launcher)
	c := &s.models
	c.cacheMu.Lock()
	if c.cacheAt != nil && time.Since(c.cacheAt[key]) < 5*time.Minute {
		aliases, defaultModel := c.aliases[key], c.defaults[key]
		c.cacheMu.Unlock()
		return aliases, defaultModel
	}
	c.cacheMu.Unlock()
	if set := s.launcherModelSet(ctx, machine, launcher); set == nil {
		return nil, ""
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	return c.aliases[key], c.defaults[key]
}

// askLauncherModels is machine's node's /model list of launcher name (node/launcher_models.go), with the models of
// the plugin gateway behind it, one row per model (oneRowPerModel).
func (s *Service) askLauncherModels(ctx context.Context, machine, name string, refresh bool) (proto.LauncherModels, error) {
	res, err := s.launcherModelRows(ctx, machine, name, refresh)
	if err != nil {
		return res, err
	}
	return s.pickerModelRows(ctx, machine, name, res), nil
}

func (s *Service) pickerModelRows(ctx context.Context, machine, name string, res proto.LauncherModels) proto.LauncherModels {
	if l, ok := s.managedNamed(ctx, name); ok && l.CatalogOnly {
		return modelcatalog.Declared(l.ManagedLauncher)
	}
	res.Models = slices.Clone(res.Models)
	return builtinModels.PickerRows(s.oneRowPerModel(ctx, name, s.presetModels(ctx, machine, name, res)))
}

func (s *Service) pickerNodeModels(ctx context.Context, d Device, name string, refresh bool) (proto.LauncherModels, error) {
	if err := s.launcherScopeErr(ctx, d.ID, name); err != nil {
		return proto.LauncherModels{}, err
	}
	if s.models.picker == nil || !d.Online || proto.IsExternalLauncher(name) {
		return s.launcherModelRows(ctx, d.ID, name, refresh)
	}
	host, _ := ctx.Value(launcherModelHostKey{}).(string)
	key := strings.Join([]string{d.ID, name, launcherPurpose(ctx), host}, "\x00")
	managed, _ := s.managedNamed(ctx, name)
	configured, _ := s.configuredLauncher(ctx, d.ID, name)
	revision := strings.Join([]string{d.Version, d.ClaudeVersion, managed.Revision(), configured.AgentType}, "\x00")
	return s.models.picker.Read(ctx, key, revision, refresh, modelcatalog.NodeRPCReadTimeout,
		func(probe context.Context, refresh bool) (proto.LauncherModels, error) {
			return s.launcherModelRows(probe, d.ID, name, refresh)
		})
}

// launcherModelRows reads the target node's rows before the picker merges gateway models, routes and aliases.
func (s *Service) launcherModelRows(ctx context.Context, machine, name string, refresh bool) (proto.LauncherModels, error) {
	params := map[string]any{"refresh": refresh}
	if purpose := launcherPurpose(ctx); purpose != "" {
		params["purpose"] = purpose
	}
	if host, _ := ctx.Value(launcherModelHostKey{}).(string); host != "" {
		params["host"] = host
	}
	return pickercatalog.ReadNode(ctx, s.call, machine, s.launcherParams(ctx, machine, name, params))
}
