package assistant

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func writeModelSettingsError(w http.ResponseWriter, status int, err error) {
	if code, details := contextpolicy.ErrorDetails(err); code != "" {
		body := apierr.CodeBody(w, http.StatusBadRequest, code, err)
		body["details"] = details
		apierr.WriteBody(w, http.StatusBadRequest, body)
		return
	}
	apierr.Write(w, status, err)
}

func (s *Service) launcherRoutes() {
	s.handle("GET /api/v1/launchers", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), launcherSyncTimeout+5*time.Second)
		defer cancel()
		// A last-seen snapshot answers at once; a first-ever list still fills before it answers.
		zshrc, cached := s.zshrcLaunchersLastSeen(ctx)
		if cached {
			s.refreshZshrcLaunchers(r.Context())
		} else {
			zshrc = s.zshrcLaunchers(ctx, true)
		}
		views := s.withKeyMachines(ctx, s.launcherViewsOf(ctx, zshrc))
		if b, ok := s.builtinClaude(ctx, zshrc); ok {
			views = append(views, b)
		}
		apierr.WriteJSON(w, map[string]any{"launchers": views, "sync": launcherSyncList(zshrc)})
	})
	s.handle("GET /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		name := r.PathValue("name")
		if b, ok := s.builtinClaude(ctx, s.zshrcLaunchers(ctx, false)); ok && name == b.Name {
			apierr.WriteJSON(w, map[string]any{"launcher": b})
			return
		}
		for _, v := range s.withKeyMachines(ctx, s.launcherViews(ctx)) {
			if v.Name != name {
				continue
			}
			if machineSource(v.Source) {
				// Every machine at once, the text and the probe apart: a launcher that fetches a token first is slow to
				// probe (the node allows 15 s), and its text should still show.
				v.Definitions, v.Details = map[string]string{}, map[string]proto.LauncherDetail{}
				var mu sync.Mutex
				var wg sync.WaitGroup
				for _, id := range v.Machines {
					wg.Add(2)
					go func() {
						defer wg.Done()
						var res struct {
							Definition string `json:"definition"`
						}
						if err := s.call(ctx, id, assistantwire.DeviceLaunchersShow, map[string]any{"name": name}, &res); err == nil {
							mu.Lock()
							v.Definitions[id] = res.Definition
							mu.Unlock()
						}
					}()
					go func() {
						defer wg.Done()
						var res struct {
							Detail proto.LauncherDetail `json:"detail"`
						}
						if err := s.call(ctx, id, DeviceLaunchersProbe, s.launcherParams(ctx, id, name, map[string]any{}), &res); err == nil {
							mu.Lock()
							v.Details[id] = res.Detail
							mu.Unlock()
						}
					}()
				}
				wg.Wait()
			} else if v.Source == "agy" {
				v.Details = map[string]proto.LauncherDetail{}
				for _, id := range v.Machines {
					l := s.requestCtxLang(ctx)
					models := []proto.LauncherModel{{Role: i18n.T(l, "assistant-models_launchers.role_default"), Env: "Antigravity ACP", Model: v.Model}}
					if res, err := s.askLauncherModels(ctx, id, name, false); err == nil && len(res.Models) > 0 {
						models = nil
						for _, am := range res.Models {
							role := i18n.T(l, "assistant-models_launchers.role_optional")
							if am.Default {
								role = i18n.T(l, "assistant-models_launchers.role_default")
							}
							models = append(models, proto.LauncherModel{Role: role, Env: am.ID, Model: am.Name})
						}
					}
					v.Details[id] = proto.LauncherDetail{
						Agent:  "agy",
						Auth:   "Antigravity OAuth (~/.gemini/antigravity-cli)",
						Models: models,
					}
				}
			}
			apierr.WriteJSON(w, map[string]any{"launcher": v})
			return
		}
		apierr.Write(w, http.StatusNotFound, errors.New("no such launcher"))
	})
	s.handle("POST /api/v1/launchers", func(w http.ResponseWriter, r *http.Request) {
		var in launcherInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		ctx := r.Context()
		if err := s.presetFill(ctx, &in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		for _, id := range in.Assign {
			if !slices.Contains(assignablePurposes, id) {
				apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-models_launchers.err_assign", i18n.Args{"purpose": strconv.Quote(id)}))
				return
			}
		}
		stored, err := s.readStoredLaunchers(ctx)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		views := s.launcherViewsFrom(ctx, s.zshrcLaunchers(ctx, false), stored)
		taken := func(n string) bool {
			return slices.ContainsFunc(views, func(v LauncherView) bool { return v.Name == n })
		}
		if in.Name == "" {
			display := ""
			if in.DisplayName != nil {
				display = strings.TrimSpace(*in.DisplayName)
			}
			var n int
			if in.Preset != "" {
				in.Name, n = launcherNameFor(in.Preset, taken)
				if display == "" {
					d := s.presetDisplayName(ctx, in.Preset, n)
					in.DisplayName = &d
				}
			} else {
				// Without a preset (launcher_auto_name, #5029): named after the display name, else after the gateway's
				// host, which then is the display name too.
				host := models.GatewayHost(strings.TrimSpace(in.BaseURL))
				in.Name, n = customLauncherName(display, host, taken)
				if display == "" && host != "" {
					d := numberedName(host, n)
					in.DisplayName = &d
				}
			}
		}
		if err := s.validateLauncher(ctx, in); err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
		if taken(in.Name) {
			apierr.Write(w, http.StatusConflict, i18n.Err("assistant-models_launchers.err_name_taken", i18n.Args{"name": in.Name}))
			return
		}
		if err := s.sealKeyReferences(ctx, &in, false); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		l, err := s.saveLauncher(ctx, in, nil)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, models.ErrAPITransport) || errors.Is(err, models.ErrChatTransport) || errors.Is(err, models.ErrChatLaunchSettings) || errors.Is(err, models.ErrRuntimeHeaders) || errors.Is(err, models.ErrScopeEmpty) {
				status = http.StatusBadRequest
			}
			writeModelSettingsError(w, status, err)
			return
		}
		out := map[string]any{"launcher": s.withKeyMachines(ctx, []LauncherView{s.launcherView(l)})[0]}
		if in.Assign != nil {
			assigned, kept := s.assignIfDefault(ctx, launcherProvider(l.Name), in.Assign)
			out["assigned"], out["kept"] = assigned, kept
		}
		apierr.WriteJSON(w, out)
	})
	s.handle("PUT /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		var in launcherInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		in.Name = r.PathValue("name")
		stored, err := s.readStoredLaunchers(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		var old *storedLauncher
		for _, l := range stored {
			if l.Name == in.Name {
				l := l
				old = &l
				break
			}
		}
		if old != nil && in.Agent == "" && in.Kind != "api" {
			in.Agent = old.Agent
		}
		if err := s.validateLauncher(r.Context(), in); err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
		if old == nil {
			apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_not_managed"))
			return
		}
		if err := s.sealKeyReferences(r.Context(), &in, true); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		saved, err := s.saveLauncher(r.Context(), in, old)
		if err != nil {
			if errors.Is(err, approvalops.ErrStale) {
				apierr.WriteCode(w, http.StatusConflict, "model_config_conflict", i18n.Err("assistant-models.err_conflict"))
				return
			}
			status := http.StatusInternalServerError
			if errors.Is(err, models.ErrChatProtocolChange) || errors.Is(err, models.ErrAPITransport) || errors.Is(err, models.ErrChatTransport) || errors.Is(err, models.ErrChatLaunchSettings) || errors.Is(err, models.ErrRuntimeHeaders) || errors.Is(err, models.ErrScopeEmpty) {
				status = http.StatusBadRequest
			}
			writeModelSettingsError(w, status, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"launcher": s.withKeyMachines(r.Context(), []LauncherView{s.launcherView(saved)})[0]})
	})
	s.handle("DELETE /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		deleted, status, err := s.deleteLauncher(r.Context(), r.PathValue("name"), "")
		if err != nil {
			apierr.Write(w, status, err)
			return
		}
		if deleted {
			apierr.WriteJSON(w, map[string]any{"ok": true, "deleted": true})
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "hidden": true})
	})
	// "Test": one real request through the launcher on a machine (default: the assistant's).
	s.handle("POST /api/v1/launchers/{name}/check", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if proto.IsExternalLauncher(name) {
			apierr.Write(w, http.StatusBadRequest, i18n.Err("external-adapter.scope_required"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
		defer cancel()
		provider := ModelProvider{ID: launcherProvider(name), Kind: "launcher"}
		for _, l := range s.storedLaunchers(ctx) {
			if l.Name == name && l.Kind == "api" {
				provider.Kind, provider.Model = "api", l.Model
				break
			}
		}
		machine, res, err := s.checkModelProvider(ctx, provider, r.URL.Query().Get("machine"), r.URL.Query().Get("purpose"))
		if err != nil {
			if errors.Is(err, errNoLauncherCheckMachine) {
				apierr.Write(w, http.StatusBadRequest, err)
			} else {
				apierr.Call(w, err)
			}
			return
		}
		out := map[string]any{"check": res}
		if machine != "" {
			out["machine"] = machine
		}
		apierr.WriteJSON(w, out)
	})
	// What still names a launcher as its own (Model configuration's purposes, extensions' too, scheduled tasks, model
	// profiles and their tiers), in words, for the hide confirmation (#4661): hiding an rc-file launcher only takes it
	// out of the pickers, and these keep running on it.
	s.handle("GET /api/v1/launchers/{name}/uses", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		f, err := s.importHideFacts(ctx, "", nil, s.storedLaunchers(ctx))
		var uses []string
		if err == nil {
			uses, err = s.aliasUses(ctx, f, r.PathValue("name"))
		}
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"uses": append([]string{}, uses...)})
	})
	s.handle("POST /api/v1/launchers/{name}/restore", func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.catalog.RestoreLauncher(r.Context(), &s.models.mu, r.PathValue("name")); err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})
}

// sessionLaunchers is the machine's launchers with the configured ones (hub.json machines[].launchers) applied: a
// configured launcher overrides the CLI (and with it what the sessions can do), the permission modes, base URL and model
// of the one with its name, or adds a wrapper the node does not list.
func sessionLaunchers(discovered, configured []proto.Launcher) []proto.Launcher {
	list := slices.Clone(discovered)
	for _, override := range configured {
		if override.Name == "" || proto.IsExternalLauncher(override.Name) || override.Source == proto.ExternalLauncherSource {
			continue // only this machine's node may advertise an external target
		}
		i := slices.IndexFunc(list, func(l proto.Launcher) bool { return l.Name == override.Name })
		added := i < 0
		if added {
			i, list = len(list), append(list, override)
		}
		l := &list[i]
		l.BaseURL, l.Model = cmp.Or(override.BaseURL, l.BaseURL), cmp.Or(override.Model, l.Model)
		if cli := cmp.Or(override.AgentType, harnesspolicy.LauncherCLI(*l)); added || cli != l.AgentType {
			l.AgentType = cli
			*l = likeItsCLI(*l, discovered)
		}
		if modes := override.PermissionModes; modes != 0 {
			l.PermissionModes = modes
			if l.Harness != nil {
				h := *l.Harness
				h.SupportedPermissionModes, l.Harness = modes.List(), &h
			}
		}
	}
	return list
}

var errUnknownMachine = errors.New("unknown machine")

// pickerTier is a tier of the profile in use with its name: one of the New Agent form's presets where the machine
// starts its launcher, and what Settings › Models says the Agents of tasks run on.
type pickerTier struct {
	ModelTier
	Name string `json:"name"`
}

// profileTiers are the tiers of the profile in use, by name. None when no profile is in use or it cannot be read.
func (s *Service) profileTiers(ctx context.Context) (*ModelProfile, []pickerTier) {
	p, _, err := s.activeModelProfile(ctx)
	if err != nil || p == nil {
		return nil, nil
	}
	var out []pickerTier
	for _, name := range slices.Sorted(maps.Keys(p.Tiers)) {
		if t := p.Tiers[name]; !proto.IsExternalLauncher(t.Launcher) {
			out = append(out, pickerTier{ModelTier: t, Name: name})
		}
	}
	return p, out
}

// pickerTiers are the presets the New Agent form offers on a machine with these launchers: the tiers of the profile
// in use, by name, for launchers the machine has. None when no profile is in use or it cannot be read: the
// form then has no preset row.
func (s *Service) pickerTiers(ctx context.Context, machine string, launchers []proto.Launcher) (*ModelProfile, []pickerTier) {
	p, tiers := s.profileTiers(ctx)
	if p == nil {
		return nil, nil
	}
	hidden := s.hiddenLaunchers(ctx)
	return p, slices.DeleteFunc(tiers, func(t pickerTier) bool {
		return !slices.ContainsFunc(launchers, func(l proto.Launcher) bool { return l.Name == t.Launcher }) &&
			(!slices.Contains(hidden, t.Launcher) || !s.hiddenUsable(ctx, machine, t.Launcher)) // hidden still runs (#4661)
	})
}

// hiddenUsable: machine has hidden launcher name (launchersHere, which a start goes by) and its latest check did not
// fail, as withHealth holds the visible ones.
func (s *Service) hiddenUsable(ctx context.Context, machine, name string) bool {
	_, _, usable := s.hiddenLauncherInventory(ctx, machine, name)
	return usable
}

// hiddenLauncherInventory retains the explicit-hidden read so candidate metadata can come from the same RPC.
func (s *Service) hiddenLauncherInventory(ctx context.Context, machine, name string) (list []proto.Launcher, known, usable bool) {
	if _, bad := s.launcherUnusableFor(ctx, machine, name, ""); bad {
		return nil, false, false
	}
	list, known = s.launchersHere(withUnhidden(ctx, name), machine)
	return list, known, known && slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == name })
}

// machineLauncherRoutes are "New Agent"'s pickers on one machine: its launchers with the agent each starts
// (sessionLaunchers), and a launcher's /model list (node/launcher_models.go; the node keeps a list 10 minutes,
// ?refresh=1 asks the CLI again) with the ids the user typed for it before (models_custom.go).
func (s *Service) machineLauncherRoutes() {
	s.handle("GET /api/v1/machines/{mid}/launchers", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		mid := r.PathValue("mid")
		d, ok := s.device(ctx, mid)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errUnknownMachine)
			return
		}
		purpose := r.URL.Query().Get("purpose")
		var list []proto.Launcher
		var err error
		var unavailable []unavailableLauncher
		var all []proto.Launcher
		switch purpose {
		case "assistant":
			if !d.ExternalInventory {
				// Leave a short window for own-service checks even when the shell uses its full sync timeout.
				ctx = context.WithValue(ctx, pickerDiscoveryDeadline{}, time.Now().Add(launcherSyncTimeout+time.Second))
			}
			all, list, unavailable, err = s.assistantPickerLaunchers(ctx, d, r.URL.Query().Get("refresh") == "1", s.requestLang(r))
		case "task":
			all, err = s.pickerLaunchers(ctx, mid)
			if err == nil {
				list, err = s.assistantLaunchersOf(ctx, mid, all)
				if err == nil {
					unavailable = s.mainChatUnavailable(ctx, mid, all, list, s.requestLang(r))
				}
			}
		default:
			list, err = s.pickerLaunchers(ctx, mid)
			list = slices.DeleteFunc(list, func(l proto.Launcher) bool {
				return proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource
			})
		}
		if err != nil {
			apierr.Call(w, err)
			return
		}
		// Interactive pickers keep the inventory visible for a retry.
		def := s.pickerDefault(ctx, r, list)
		keep, _ := def["provider"].(string)
		shown := s.withHealth(ctx, mid, list, keep, purpose == "" || purpose == "agent.new" || purpose == "assistant")
		// A Persona-managed provider shows its display name over its ID (launcher_auto_name), and a runtime's provider the
		// name the runtime gives it (Paseo's label, the node's display_name, #8261); tiers and default still name the
		// ID, which clients look up here.
		stored := s.storedLaunchers(ctx)
		for i, l := range shown {
			if proto.IsExternalLauncher(l.Name) && l.External != nil {
				shown[i].DisplayName = l.External.Name
				continue
			}
			j := slices.IndexFunc(stored, func(m storedLauncher) bool { return m.Name == l.Name })
			if j >= 0 && proto.CanonicalLauncherSource(l.Source) == "persona" {
				shown[i].DisplayName = stored[j].DisplayName
				shown[i].ContextPolicy = stored[j].ContextPolicy
				shown[i].ModelContextPolicies = stored[j].ModelContextPolicies
			}
			shown[i].DisplayName = modelcatalog.DisplayName(l.Name, l.AgentType, shown[i].DisplayName)
		}
		out := map[string]any{"launchers": shown, "default": def}
		if unavailable != nil {
			out["unavailable"] = unavailable
		}
		if purpose == "" || purpose == "agent.new" {
			usable := make([]proto.Launcher, 0, len(shown))
			for _, l := range shown {
				usable = append(usable, l.Launcher)
			}
			if p, tiers := s.pickerTiers(ctx, mid, usable); len(tiers) > 0 {
				out["tiers"], out["tiers_profile"] = tiers, map[string]string{"id": p.ID, "name": p.Name}
			}
			// and the providers left out here for their own-service rule, with why (#8109), as the main chat's has them
			if skipped := s.ownServiceSkipped(ctx, mid, list, s.requestLang(r)); len(skipped) > 0 {
				out["unavailable"] = skipped
			}
		}
		apierr.WriteJSON(w, out)
	})
	s.handle("GET /api/v1/machines/{mid}/launchers/{name}/models", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(withLauncherPurpose(r.Context(), r.URL.Query().Get("purpose")), modelcatalog.ManagerReadTimeout)
		defer cancel()
		mid, name := r.PathValue("mid"), r.PathValue("name")
		_, ok := s.device(ctx, mid)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errUnknownMachine)
			return
		}
		if host := r.URL.Query().Get("host"); launcherPurpose(ctx) == "" && host != "" && checkStartHostName(host) == nil {
			ctx = context.WithValue(ctx, launcherModelHostKey{}, host)
		}
		res, err := s.askLauncherModels(ctx, mid, name, r.URL.Query().Get("refresh") == "1")
		if err != nil {
			writeLauncherModelsErr(w, err)
			return
		}
		apierr.WriteJSON(w, s.withCustomModels(ctx, mid, name, res))
	})
	s.customModelRoutes()
	s.handle("GET /api/v1/launchers/presets", func(w http.ResponseWriter, r *http.Request) {
		apierr.WriteJSON(w, map[string]any{"presets": s.launcherPresets(r.Context())})
	})
}

// pickMachine is the machine to ask about a launcher the machines in has have: want when it has it, else the
// assistant's, the hub's own, then the others; the first of them online. false when none is.
func (s *Service) pickMachine(ctx context.Context, has []string, want string) (string, bool) {
	devices := s.devices(ctx)
	local := ""
	for _, d := range devices {
		if d.Kind == "local" {
			local = d.ID
			break
		}
	}
	order := append([]string{want, s.settings(ctx).MachineID, local}, has...)
	for _, id := range order {
		if id == "" || !slices.Contains(has, id) {
			continue
		}
		if slices.ContainsFunc(devices, func(d Device) bool { return d.ID == id && d.Online }) {
			return id, true
		}
	}
	return "", false
}

// providerModels is GET /api/v1/model-config/providers/{id}/models: a launcher provider's /model list for Model configuration.
// Model configuration is not one machine's, so the list comes from a machine that has the
// launcher (pickMachine), and the answer says which. Other providers have no list to ask for: a plugin's comes with
// it, an API connection has none.
func (s *Service) providerModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 70*time.Second)
	defer cancel()
	name, ok := strings.CutPrefix(r.PathValue("id"), "launcher.")
	if !ok || name == "" {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_no_models"))
		return
	}
	machine, err := s.providerMachine(ctx, name, r.URL.Query().Get("machine"))
	if err != nil {
		apierr.Write(w, http.StatusNotFound, err)
		return
	}
	if machine == "" {
		apierr.Write(w, http.StatusServiceUnavailable, i18n.Err("assistant-models_launchers.err_all_offline"))
		return
	}
	res, err := s.askLauncherModels(ctx, machine, name, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeLauncherModelsErr(w, err)
		return
	}
	apierr.WriteJSON(w, struct {
		proto.LauncherModels
		Machine string `json:"machine"`
	}{s.withCustomModels(ctx, machine, name, res), machine})
}

// providerMachine chooses an online source for the model picker and settings.
// An empty machine means the launcher exists but all its computers are offline.
func (s *Service) providerMachine(ctx context.Context, name, want string) (string, error) {
	found, everywhere := name == "claude", name == "claude"
	var has []string
	for _, v := range s.launcherViews(ctx) {
		if v.Name != name {
			continue
		}
		if v.Kind == "api" {
			return "", i18n.Err("assistant-models_launchers.err_api_no_models")
		}
		found = true
		if compat.Source(v.Source) == "persona" { // personad launch runs on every computer in the provider's scope
			if l, ok := s.managedNamed(ctx, name); ok {
				for _, d := range s.devices(ctx) {
					if s.scopeReason(l, d.ID) == "" {
						has = append(has, d.ID)
					}
				}
				continue
			}
		}
		everywhere = everywhere || len(v.Machines) == 0
		has = append(has, v.Machines...)
	}
	if !found {
		return "", i18n.Err("assistant-models_launchers.err_no_provider")
	}
	if everywhere {
		has = has[:0]
		for _, d := range s.devices(ctx) {
			has = append(has, d.ID)
		}
	}
	machine, _ := s.pickMachine(ctx, has, want)
	return machine, nil
}

// localLauncherModels reads the same native projection as the picker, without remembered typed IDs.
func (s *Service) localLauncherModels(ctx context.Context, name, want string) (string, proto.LauncherModels, error) {
	ctx, cancel := context.WithTimeout(ctx, modelcatalog.ManagerReadTimeout)
	defer cancel()
	machine, err := s.providerMachine(ctx, name, want)
	if err != nil {
		return "", proto.LauncherModels{}, err
	}
	if machine == "" {
		return "", proto.LauncherModels{}, i18n.Err("assistant-models_launchers.err_all_offline")
	}
	rows, err := s.askLauncherModels(ctx, machine, name, false)
	if err != nil {
		return "", proto.LauncherModels{}, errors.New("launcher_models_unavailable")
	}
	return machine, rows, nil
}

// writeLauncherModelsErr answers a failed /model list: a node too old to list them is 404 like an older hub (the apps
// leave the picker out instead of offering a retry that cannot work).
func writeLauncherModelsErr(w http.ResponseWriter, err error) {
	if kind := launcherdiag.Of(err); launcherdiag.Message(kind) != nil {
		apierr.WriteCode(w, http.StatusBadGateway, kind, launcherdiag.Message(kind))
		return
	}
	if strings.HasPrefix(err.Error(), "unknown method") {
		apierr.WriteCode(w, http.StatusNotFound, proto.CodeNodeOutdated, i18n.Err("assistant-models_launchers.err_node_outdated"))
		return
	}
	apierr.Call(w, err)
}
