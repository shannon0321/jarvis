package assistant

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings/modelconfig"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// modelPatch is PATCH /api/v1/model-config/purposes/{id}'s body; patchModel puts it on a binding (modelconfig).
type modelPatch = modelconfig.Patch

func patchModel(b ModelBinding, in modelPatch) (ModelBinding, error) { return in.Apply(b) }

// modelProviderCompatible is the shared purpose and machine scope used by model settings and launcher pickers.
func (s *Service) modelProviderCompatible(p ModelPurpose, v ModelProvider, stored []storedLauncher) bool {
	if externalProvider(v.ID) {
		return false // a persisted main-chat pick is not a purpose configuration
	}
	compatible := v.Kind == p.Kind
	if p.Kind == "launcher" && v.Kind == "api" { // a direct Messages API provider starts Claude on its gateway (#2455)
		compatible = messagesAPI(v.API)
	}
	if p.Kind == "api" && v.Kind == "launcher" {
		// Claude Code, Codex, and Antigravity launchers can answer on the main chat's computer via model.run with
		// zero-tool isolation (#5823, #12027); a managed launcher with a Messages gateway is called over HTTP, as
		// before. Among runtime-backed launchers, only the verified built-in Antigravity companion is admitted. With
		// no main chat computer set it stays offered when at least one computer supports model.run, and its status
		// says to choose one.
		managed := false
		for _, l := range stored {
			if v.ID == "launcher."+l.Name {
				managed = true
				compatible = messagesAPI(l.API) || modelRunAgentSupported(l.AgentType()) && (p.MachineID == "" || s.scopeReason(l, p.MachineID) == "")
				break
			}
		}
		if !managed {
			if v.modelRunMachines != nil {
				if p.MachineID == "" {
					compatible = len(v.modelRunMachines) > 0
				} else {
					compatible = slices.Contains(v.modelRunMachines, p.MachineID)
				}
			} else {
				compatible = modelRunSourceSupported(v.Source, v.Agent, v.builtinCompanion) &&
					(p.MachineID == "" || len(v.Machines) == 0 || slices.Contains(v.Machines, p.MachineID))
			}
		}
	}
	if p.Kind == "plugin" {
		compatible = v.ID == p.ID
	}
	if compatible && p.CategoryID == "assistant" && v.Kind == "launcher" {
		compatible = slices.Contains([]string{"", "claude", "codex", "agy"}, v.Agent)

	}
	if compatible && p.Kind == "launcher" && len(v.Machines) > 0 && p.MachineID != "" {
		compatible = slices.Contains(v.Machines, p.MachineID)
	}
	if compatible && p.Kind == "launcher" && p.MachineID != "" {
		for _, l := range stored {
			if v.ID == "launcher."+l.Name {
				compatible = s.scopeReason(l, p.MachineID) == ""
				break
			}
		}
	}
	return compatible
}

// modelLauncherCompatible applies the shared provider rule to the current, merged launcher on one machine. Unlike
// the global discovery table, this includes new shell launchers, hub.json wrappers and a runtime's current caps.
func (s *Service) modelLauncherCompatible(p ModelPurpose, l proto.Launcher, stored []storedLauncher) bool {
	if proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource {
		return p.ID == "assistant" && p.MachineID != "" && externalLauncherError(l) == nil
	}
	v := ModelProvider{ID: "launcher." + l.Name, Kind: "launcher", Source: l.Source, Agent: l.AgentType, Model: l.Model, builtinCompanion: l.BuiltinCompanion}
	for _, managed := range stored {
		if managed.Name == l.Name {
			v.Kind, v.API = managed.Kind, managed.API
			if v.Kind == "" {
				v.Kind = "launcher"
			}
			break
		}
	}
	runtime := runtimeSource(l.Source)
	if p.CategoryID == "assistant" && (runtime || v.Kind == "launcher" && v.Agent == "agy") {
		if !l.Assistant {
			return false
		}
		// A runtime's assistant capability is explicit and does not depend on which agent it embeds.
		v.Agent = ""
	}
	return s.modelProviderCompatible(p, v, stored)
}

// permissionModesForAgent returns the permission modes supported by an agent launcher.
// Claude Code always has Persona's five modes; proto.Launcher.PermissionModes describes other agents.
// For them an explicitly declared list governs. Otherwise Codex and Antigravity (agy) support all standard
// modes.
func permissionModesForAgent(agent string, listed proto.PermissionModeSet) []string {
	if agent == "" || agent == "claude" {
		return proto.PermissionModes
	}
	if listed != 0 {
		return listed.List()
	}
	return proto.PermissionModes
}

func permissionModeSupported(agent string, listed proto.PermissionModeSet, mode string) bool {
	if mode == "" {
		return true
	}
	return slices.Contains(permissionModesForAgent(agent, listed), mode)
}

// permissionModesForLauncher are the permission modes launcher name takes on machine; with no machine, or none that has
// it, those of provider (nil: the launcher's row in Settings › Model providers), all computers' together.
func (s *Service) permissionModesForLauncher(ctx context.Context, machine, name string, provider *ModelProvider) []string {
	if l, ok := s.launcherRow(ctx, machine, name); ok {
		return permissionModesForAgent(l.AgentType, l.PermissionModes)
	}
	if provider != nil {
		return permissionModesForAgent(provider.Agent, provider.PermissionModes)
	}
	v := s.launcherViewNamed(ctx, name)
	return permissionModesForAgent(cmp.Or(v.AgentType, harnesspolicy.NamedCLI(name)), v.PermissionModes)
}

// checkBindingEffort: purpose p takes binding b's thinking level, as its launcher does. A direct API, and a provider
// whose Messages gateway an API purpose calls itself, is no CLI: it takes the usual levels, and none.
func (s *Service) checkBindingEffort(ctx context.Context, p ModelPurpose, b ModelBinding, provider *ModelProvider) (err error) {
	if memo, ok := ctx.Value(effortMemoKey{}).(*sync.Map); ok {
		key := [4]string{p.ID, p.MachineID, b.Provider, b.Effort}
		if judged, ok := memo.Load(key); ok {
			err, _ = judged.(error)
			return err
		}
		defer func() { memo.Store(key, err) }()
	}
	refused := i18n.Err("assistant-models.err_effort_unsupported")
	name, launcher := strings.CutPrefix(b.Provider, "launcher.")
	machine, api := cmp.Or(p.MachineID, s.settings(ctx).MachineID), p.Kind == "api"
	var takes bool
	switch {
	case api && (b.Effort == "off" || b.Effort == "none"):
		return nil
	case !launcher || api && (provider == nil || provider.Kind != "launcher" || provider.Source == "persona" && messagesAPI(provider.API)):
		takes = modelcatalog.Accepts("api", nil, b.Effort)
	case p.CategoryID == "assistant": // the assistant's own list, which the picker of its conversations shows
		return s.checkAnswerEffort(withLauncherPurpose(ctx, "assistant"), machine, name, b.Effort, true, refused)
	case api:
		return s.checkAnswerEffort(ctx, machine, name, b.Effort, true, refused)
	default:
		takes = s.acceptsEffort(ctx, machine, name, b.Effort)
	}
	if !takes {
		return refused
	}
	return nil
}

func (s *Service) validateModel(ctx context.Context, p ModelPurpose, b ModelBinding, providers []ModelProvider) error {
	if err := checkExternalPurpose(b); err != nil {
		return err
	}
	var provider *ModelProvider
	for i := range providers {
		if providers[i].ID == b.Provider {
			provider = &providers[i]
			break
		}
	}
	if p.Kind == "launcher" && p.CategoryID == "assistant" && p.MachineID != "" {
		// Model settings and the picker share the current machine's merged launchers, not the global discovery cache.
		name := strings.TrimPrefix(b.Provider, "launcher.")
		if provider == nil {
			// Not in the global discovery table yet: only a configured wrapper or a launcher on the machine's own list.
			_, configured := s.configuredLauncher(ctx, p.MachineID, name)
			if _, known := s.launchersHere(ctx, p.MachineID); !configured && !known {
				return i18n.Err("assistant-models.err_provider_missing")
			}
		}
		fit, refusal := s.mainChatFit(ctx, p.MachineID, name)
		switch fit {
		case mainChatGone:
			return i18n.Err("assistant-models.err_provider_missing")
		case mainChatRefused:
			return refusal
		}
	} else {
		if provider == nil {
			return i18n.Err("assistant-models.err_provider_missing")
		}
		if !slices.Contains(p.ProviderIDs, b.Provider) {
			return i18n.Err("assistant-models.err_provider_unsupported")
		}
	}
	if b.Speed != "" {
		if p.Kind != "launcher" || provider == nil {
			return i18n.Err("assistant-models.err_speed")
		}
		engine, _ := harnesspolicy.EngineOf(provider.Agent)
		if !slices.Contains(engine.StartSpeeds, b.Speed) {
			return i18n.Err("assistant-models.err_speed")
		}
	}
	if err := s.checkBindingEffort(ctx, p, b, provider); err != nil {
		return err
	}
	if carriesContextPolicy(p) && !contextpolicy.Empty(b.ContextPolicy) {
		if p.Kind != "launcher" {
			return contextpolicy.Refuse(contextpolicy.Unsupported)
		}
		if _, err := s.purposeContextSelection(ctx, p, b); err != nil {
			return err
		}
	}
	if b.PermissionMode != "" {
		if p.Kind != "launcher" {
			return i18n.Err("assistant-models.err_permission_mode_launcher_only")
		}
		if !slices.Contains(proto.PermissionModes, b.PermissionMode) {
			return i18n.Err("assistant-models.err_permission_mode_unsupported")
		}
		name := strings.TrimPrefix(b.Provider, "launcher.")
		if !slices.Contains(s.permissionModesForLauncher(ctx, p.MachineID, name, provider), b.PermissionMode) {
			return i18n.Err("assistant-models.err_permission_mode_unsupported")
		}
	}
	if p.Kind == "api" {
		c, err := s.apiConfig(ctx, b)
		if err == nil && c.RunLauncher != "" {
			return checkModelID(b.Model) // passed to the CLI as --model
		}
		return err
	}
	if p.Kind == "plugin" {
		if b.Effort != "" {
			return i18n.Err("assistant-models.err_extension_effort")
		}
		if b.Model != "" {
			if provider.Status != "" {
				return errors.New(provider.Status)
			}
			if !slices.ContainsFunc(provider.Models, func(m proto.ProviderModel) bool { return m.ID == b.Model }) {
				return i18n.Err("assistant-models.err_extension_model")
			}
		}
		return nil
	}
	if p.Kind == "launcher" {
		if provider != nil && len(provider.Machines) > 0 && p.MachineID != "" && !slices.Contains(provider.Machines, p.MachineID) {
			return i18n.Err("assistant-models.err_launcher_not_on_machine")
		}
		if b.Model != "" {
			machine := ""
			if p.MachineID == "" {
				// Like the model picker, unbound purposes use an online candidate;
				// with none available, saving leaves the model unverified.
				machine, _ = s.pickMachine(ctx, provider.Machines, "")
			} else if _, ok := s.device(ctx, p.MachineID); ok {
				machine = p.MachineID
			} else if len(provider.Machines) > 0 {
				if _, ok := s.device(ctx, provider.Machines[0]); ok {
					machine = provider.Machines[0]
				}
			}
			if machine != "" {
				var result struct {
					Agent string `json:"agent"`
				}
				params := map[string]any{"model": b.Model}
				if p.CategoryID == "assistant" {
					params["purpose"] = "assistant"
				}
				if err := s.call(ctx, machine, assistantwire.DeviceLaunchersModelCheck, s.launcherParams(ctx, machine, strings.TrimPrefix(b.Provider, "launcher."), params), &result); err != nil {
					return i18n.Err("assistant-models.err_check_model", i18n.Args{"error": i18n.Localize(err, s.requestCtxLang(ctx))})
				}
				if p.CategoryID == "agent.new" && result.Agent != "claude" && result.Agent != "codex" && result.Agent != "agy" {
					return i18n.Err("assistant-models.err_agent_launcher")
				}
				if b.PermissionMode != "" && result.Agent != "" && !permissionModeSupported(result.Agent, 0, b.PermissionMode) {
					return i18n.Err("assistant-models.err_permission_mode_unsupported")
				}
			}
		}
	}
	return nil
}

func (s *Service) purposeContextSelection(ctx context.Context, p ModelPurpose, b ModelBinding) (models.Selection, error) {
	launcher, _ := strings.CutPrefix(b.Provider, "launcher.")
	tier := ModelTier{Launcher: launcher, Model: b.Model, Effort: b.Effort, ContextPolicy: b.ContextPolicy}
	if p.launch() == "headless" {
		ctx = withLauncherPurpose(ctx, "assistant")
	}
	if p.MachineID == "" {
		return s.tierContext(ctx, tier)
	}
	return s.selectLaunchContext(ctx, p.MachineID, models.SelectionRequest{
		Launcher: launcher, Model: b.Model, Effort: b.Effort, ExplicitLauncher: true, ExplicitModel: b.Model != "",
	}, nil, tier)
}

func (s *Service) purposeContextSettingsDetails(ctx context.Context, id string) any {
	p, err := s.modelPurposeDef(ctx, id)
	if err != nil {
		return nil
	}
	b, err := s.resolveModel(ctx, id)
	if err != nil {
		return nil
	}
	requested, _, _ := contextpolicy.Inherit(contextpolicy.Layer{Policy: b.ContextPolicy})
	selected, err := s.purposeContextSelection(ctx, p, b)
	var sample *proto.NativeObservation
	if id == purposeMain && selected.ContextBinding != nil {
		cfg := s.settings(ctx)
		row, _ := s.session(ctx, cfg.mainRouteMachine(), cfg.Main)
		if contextpolicy.Equal(selected.ContextBinding, contextpolicy.Binding(row)) {
			sample = contextpolicy.Native(row)
		}
	}
	report := contextpolicy.Describe(contextpolicy.TierDefault, requested, selected.ContextBinding, sample, selected.ContextCapability)
	if code, _ := contextpolicy.ErrorDetails(err); code != "" {
		report.Reason = code
	}
	return struct {
		Context contextpolicy.Report `json:"context"`
	}{report}
}

// providerModelUses are the current configurable purposes assigned to provider: a provider in use is not deleted underneath them.
// Automatic selection by the built-in API categories is not an assignment; current extension purposes also protect an inherited provider.
// The In-meeting conversation and Meeting minutes (#7980) also count when assigned to a provider
// directly or by their category's explicit assignment.
func (s *Service) providerModelUses(ctx context.Context, provider string) ([]string, error) {
	uses := []string{}
	ids := slices.Clone(modelConfigIDs)
	for _, x := range s.modelExtensions(ctx) {
		ids = append(ids, assistantwire.ExtensionPurposePrefix+x.StorageKey())
	}
	for _, id := range ids {
		p, err := s.modelPurposeDef(ctx, id)
		if err != nil {
			return nil, err
		}
		b, err := s.resolveModel(ctx, id)
		if err != nil {
			return nil, err
		}
		if b.Provider != provider {
			continue
		}
		if p.Kind == "api" && (slices.Contains(modelCategoryIDs, id)) {
			// Automatic selection follows the remaining providers; only an assignment that still names this provider
			// without its automatic fallback blocks deletion (Information processing's it
			// follows still names it). Current extension purposes keep their inherited-use guard.
			without := slices.DeleteFunc(slices.Clone(s.storedLaunchers(ctx)), func(l storedLauncher) bool {
				return launcherProvider(l.Name) == provider
			})
			withoutCtx := withManagedSnapshot(ctx, without)
			fallback, err := s.resolveModel(withoutCtx, id)
			if err != nil {
				return nil, err
			}
			if fallback.Provider != "" && fallback.Provider != provider {
				if strings.HasPrefix(fallback.Provider, "launcher.") || s.legacyModelConfig(withoutCtx, fallback.Provider).BaseURL != "" {
					continue
				}
			}
		}
		uses = append(uses, p.Name)
	}
	return uses, nil
}
