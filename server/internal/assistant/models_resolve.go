package assistant

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) modelBaseline(ctx context.Context, p ModelPurpose) (ModelBinding, string, error) {
	l := s.requestCtxLang(ctx)
	if p.Parent != "" {
		if isTaskPurpose(p.ID) && p.Parent == "assistant" {
			b, err := s.taskModelBaseline(ctx, p.MachineID)
			return b, p.Parent, err
		}
		b, err := s.resolveModel(ctx, p.Parent)
		return b, p.Parent, err
	}
	if p.Kind == "api" {
		provider := "legacy.ai"
		if p.ID == "kb" {
			provider = "legacy.kb"
		}
		c := s.legacyModelConfig(ctx, provider)
		if c.BaseURL == "" {
			// No hub.json connection for this use: fall back to a provider the assistant can call itself, instead of
			// failing while a keyed Claude connection sits unused (#388). Not stored, so a later explicit choice still
			// wins.
			if name := s.fallbackAPIProvider(ctx); name != "" {
				return ModelBinding{Provider: "launcher." + name, Effort: c.ReasoningEffort}, mc(l, modelAutoSource), nil
			}
		}
		return ModelBinding{Provider: provider, Model: c.Model, Effort: c.ReasoningEffort}, mc(l, "source_hub_config"), nil
	}
	if p.ID == "assistant" {
		return ModelBinding{Provider: launcherProvider(s.settings(ctx).Launcher)}, mc(l, "source_assistant_default"), nil
	}
	if p.Kind == "launcher" {
		name, source := s.settings(ctx).Launcher, "source_default"
		if name == "" {
			name = s.defaultAgentLauncher(ctx)
		}
		if p.ID == "agent.new" {
			source = "source_assistant_default"
		}
		return ModelBinding{Provider: launcherProvider(name)}, mc(l, source), nil
	}
	return ModelBinding{Provider: p.ID}, mc(l, "source_extension_default"), nil
}

// modelAutoSource is (the catalog name of) what modelBaseline calls the default of an API use that runs on
// fallbackAPIProvider's pick; "Inherited from" names the pick (inheritedLabel).
const modelAutoSource = "source_auto"

// inheritedLabel is what "Inherited from" says for p, whose default is base (from: what modelBaseline calls it). Nothing when
// p picks its own connection: none of it is inherited.
func inheritedLabel(l i18n.Lang, p ModelPurpose, base ModelBinding, from string, providers []ModelProvider) string {
	if p.Override.Provider != "" {
		return ""
	}
	name := base.Provider
	for _, v := range providers {
		if v.ID == base.Provider {
			name = cmp.Or(v.Name, v.ID)
			break
		}
	}
	switch {
	case ownModelRecord(p.ID), isExtensionPurpose(p.ID):
		return purposeName(l, p.Parent)
	case from == mc(l, modelAutoSource):
		return mc(l, "source_auto_named", i18n.Args{"provider": name})
	}
	return from
}

// modelNoAPIStatus explains an API use with nothing to call without assuming which launchers are installed.
const modelNoAPIStatus = "status_no_api"

// modelRunAgentSupported reports whether a launcher running agent can answer API-kind background purposes via
// model.run with strict zero-tool, zero-MCP, zero-hook, and no-session-persistence isolation (#12027).
func modelRunAgentSupported(agent string) bool {
	return agent == "" || agent == "claude" || agent == "codex" || agent == "agy"
}

// modelRunSourceSupported reports whether a launcher with the given source, agent, and built-in companion provenance
// can answer API-kind background purposes via model.run. Shell/PATH/built-in/Persona CLIs are permitted for supported
// agents; among runtime-backed launchers, only the verified built-in Antigravity companion is permitted.
func modelRunSourceSupported(source, agent string, builtinCompanion bool) bool {
	if !modelRunAgentSupported(agent) {
		return false
	}
	if runtimeSource(source) {
		return builtinCompanion && compat.Source(source) == "agy" && agent == "agy"
	}
	return true
}

// modelRunViewSupported reports whether launcher name is known to the manager and backed by a CLI or verified built-in
// Antigravity companion that model.run can execute (on machine when one is set, or on any machine otherwise).
func (s *Service) modelRunViewSupported(ctx context.Context, name, machine string) bool {
	for _, v := range s.launcherViews(ctx) {
		if v.Name != name {
			continue
		}
		if v.Source == "persona" {
			return modelRunAgentSupported(v.AgentType)
		}
		if v.modelRunMachines != nil {
			if machine == "" {
				return len(v.modelRunMachines) > 0
			}
			return slices.Contains(v.modelRunMachines, machine)
		}
		return modelRunSourceSupported(v.Source, v.AgentType, v.builtinCompanion)
	}
	return false
}

// noAPIStatus is the catalog key for an unconfigured API use, on the settings row and on a done judge's task alike.
func (s *Service) noAPIStatus(ctx context.Context) string {
	return modelNoAPIStatus
}

// modelUnverified is the status of a use nothing is known to be wrong with. Not translated: the apps compare it to
// this text (iOS ModelConfigurationView, Android HttpVoiceExtensions) to leave it out.
const modelUnverified = "未验证"

// messagesAPI includes the legacy empty value for the Messages protocol.
func messagesAPI(api string) bool { return api == "" || api == "messages" }

// fallbackAPIProvider names the managed connection an unconfigured API use runs on: the first direct API provider,
// else the first keyed launcher speaking Messages. Other launcher protocols cannot serve these uses. Hidden ones and
// ones without an address, a default model or a key are skipped. "" when there is none.
func fallbackAPIProviderFrom(stored []storedLauncher, hidden []string) string {
	usable := func(l storedLauncher) bool {
		return !proto.IsExternalLauncher(l.Name) && !slices.Contains(hidden, l.Name) && l.BaseURL != "" && l.Model != "" && l.KeySealed != ""
	}
	for _, l := range stored {
		if l.Kind == "api" && usable(l) {
			return l.Name
		}
	}
	for _, l := range stored {
		if l.Kind != "api" && messagesAPI(l.API) && usable(l) {
			return l.Name
		}
	}
	return ""
}

func (s *Service) fallbackAPIProvider(ctx context.Context) string {
	return fallbackAPIProviderFrom(s.storedLaunchers(ctx), s.hiddenLaunchers(ctx))
}

// mergeModel puts over's choices on base: another provider starts from nothing (its model, effort and permission mode are its own).
func mergeModel(base, over ModelBinding) ModelBinding {
	if over.Provider != "" && over.Provider != base.Provider {
		base = ModelBinding{Provider: over.Provider, ConfigDir: base.ConfigDir}
	}
	if over.Model != "" {
		if over.Model != base.Model {
			base.ContextPolicy = nil
			base.Speed = ""
		}
		base.Model = over.Model
	}
	if over.Speed != "" {
		base.Speed = over.Speed
	}
	if over.Effort != "" {
		base.Effort = over.Effort
	}
	if over.PermissionMode != "" {
		base.PermissionMode = over.PermissionMode
	}
	if over.ConfigDir != "" {
		base.ConfigDir = over.ConfigDir
	}
	if over.ContextPolicy != nil {
		policy, _, _ := contextpolicy.Inherit(contextpolicy.Layer{Policy: over.ContextPolicy}, contextpolicy.Layer{Policy: base.ContextPolicy})
		base.ContextPolicy = &policy
	}
	return base
}

// effectiveModel applies purpose overrides over base.
func effectiveModel(_ ModelPurpose, base, over ModelBinding) ModelBinding {
	return mergeModel(base, over)
}

// resolveModel reads category defaults, except the opt-in overrides of Agents (agentsOverride), a task's own and
// independent plugin models.
func (s *Service) resolveModel(ctx context.Context, id string) (ModelBinding, error) {
	return s.resolveModelRecord(ctx, id, nil)
}

// resolveModelRecord is resolveModel on id's record r when the caller has read it already (nil: it reads it).
func (s *Service) resolveModelRecord(ctx context.Context, id string, r *modelRecord) (ModelBinding, error) {
	p, err := s.modelPurposeDef(ctx, id)
	if err != nil {
		return ModelBinding{}, err
	}
	if recordID := modelRecordID(p); recordID != id { // r is id's, not recordID's
		return s.resolveModel(ctx, recordID)
	}
	base, _, err := s.modelBaseline(ctx, p)
	if err != nil {
		return base, err
	}
	if r == nil {
		read, err := s.modelRecord(ctx, id)
		if err != nil {
			return base, i18n.Err("assistant-models.err_read_config", i18n.Args{"error": err.Error()})
		}
		r = &read
	}
	b := effectiveModel(p, base, r.Binding)
	if err := checkExternalPurpose(b); err != nil {
		return b, err
	}
	return b, nil
}

func launcherProvider(name string) string {
	if name == "" {
		return ""
	}
	return "launcher." + name
}

// apiConfig is the connection an API binding calls, with its key opened.
func (s *Service) apiConfig(ctx context.Context, b ModelBinding) (ai.Config, error) {
	var c ai.Config
	if err := checkExternalPurpose(b); err != nil {
		return c, err
	}
	var providerModels []proto.ProviderModel
	if strings.HasPrefix(b.Provider, "legacy.") {
		c = s.legacyModelConfig(ctx, b.Provider)
	} else if name, ok := strings.CutPrefix(b.Provider, "launcher."); ok {
		found := false
		for _, l := range s.storedLaunchers(ctx) {
			if l.Name == name {
				if l.Kind != "api" && !messagesAPI(l.API) {
					break // no gateway the manager can call: its CLI answers on a computer (models_run.go)
				}
				if err := models.CheckAPITransport(l.Kind, l.API, l.Proxy, l.NoProxy); err != nil {
					return c, err
				}
				c = ai.Config{API: l.API, BaseURL: l.LaunchBaseURL(), Model: l.Model, ReasoningEffort: l.Effort, Bearer: l.BearerAuth(), ViaMachine: l.ViaMachine}
				providerModels = l.Models
				model, err := models.ResolveAPITierAlias(l.ManagedLauncher, cmp.Or(b.Model, l.Model))
				if err != nil {
					return c, err
				}
				c.Model, b.Model = model, ""
				key, err := s.openLauncherKey(ctx, l.KeySealed, l.Name, "")
				if err != nil {
					return c, err
				}
				c.APIKey = key
				if l.HeadersSealed != "" {
					headers, err := s.openKey(l.HeadersSealed)
					if err != nil {
						return c, i18n.Err("assistant-models_probe.err_open_headers")
					}
					if err := models.CheckHeaders(headers); err != nil {
						return c, err
					}
					if l.Kind != "api" && !l.CustomHeadersSupported() {
						return c, models.ErrRuntimeHeaders
					}
					for _, header := range models.ParseHeaders(headers) {
						name := http.CanonicalHeaderKey(header[0])
						if c.Headers == nil {
							c.Headers = map[string]string{}
						}
						c.Headers[name] = header[1]
						if strings.EqualFold(header[0], "User-Agent") {
							value := header[1]
							c.UserAgent = &value
						}
					}
				}
				found = true
				break
			}
		}
		if !found { // plain claude, a computer's own launcher, a managed one without a Messages gateway
			// Claude Code, Codex, and Antigravity launchers (an empty agent is Claude Code) known to the manager and
			// backed by a CLI or the verified built-in Antigravity companion: a deleted or unsupported launcher/runtime
			// is an error (#12027).
			viaMachine := s.settings(ctx).MachineID
			if name != "claude" && !s.modelRunViewSupported(ctx, name, viaMachine) {
				return c, i18n.Err("assistant-models.err_not_callable")
			}
			c = ai.Config{RunLauncher: name, ViaMachine: viaMachine}
			if c.ViaMachine == "" {
				return c, i18n.Err("assistant-models.err_run_no_machine")
			}
		}
	} else {
		return c, i18n.Err("assistant-models.err_not_api")
	}
	if proto.IsExternalLauncher(c.RunLauncher) {
		return c, i18n.Err("external-adapter.purpose_unsupported")
	}
	if b.Model != "" {
		c.Model = b.Model
	}
	if b.Effort != "" {
		c.ReasoningEffort = b.Effort
	}
	if c.API != "" && c.API != "messages" && c.API != "responses" && c.API != "chat" {
		return c, i18n.Err("assistant-models.err_api_protocol")
	}
	if c.API == "chat" {
		c.ReasoningEffort = models.ChatEffortForModel(providerModels, c.Model, c.ReasoningEffort)
	}
	return c, nil
}

// purposeModel is purpose id's model, resolved at the start of every request.
func (s *Service) purposeModel(id string) *ai.Client {
	return s.purposeModelFor(id, "")
}

func (s *Service) purposeModelFor(id, operation string) *ai.Client {
	return ai.NewResolved(func(ctx context.Context) (*ai.Client, error) {
		b, err := s.resolveModel(ctx, id)
		if err != nil {
			return nil, err
		}
		c, err := s.apiConfig(ctx, b)
		if err != nil {
			return nil, err
		}
		return s.countedClient(id, operation, b.Provider, c), nil
	})
}

// modelUsable says whether an API binding can be called: it resolves to an address, a model and a key.
func (s *Service) modelUsable(ctx context.Context, b ModelBinding) bool {
	c, err := s.apiConfig(ctx, b)
	return err == nil && c.Configured()
}

// modelBindingFingerprint changes when what the binding runs on does (the provider's settings, the key sealed anew).
func (s *Service) modelBindingFingerprint(ctx context.Context, b ModelBinding) string {
	b.Speed = ""          // a start preference never changes execution identity
	b.ConfigDir = ""      // where new conversations start, not what this binding runs on (#4633)
	b.PermissionMode = "" // applies to new starts/conversations, does not restart running ones
	raw, _ := json.Marshal(b)
	if strings.HasPrefix(b.Provider, "legacy.") {
		v, _ := json.Marshal(s.legacyModelConfig(ctx, b.Provider))
		raw = append(raw, v...)
	}
	if name, ok := strings.CutPrefix(b.Provider, "launcher."); ok {
		for _, l := range s.storedLaunchers(ctx) {
			if l.Name == name {
				l.Speed = ""
				v, _ := json.Marshal(l)
				raw = append(raw, v...)
				break
			}
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
