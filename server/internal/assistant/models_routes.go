package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func pauseStatus(l i18n.Lang, p ai.Pause) string {
	prefix := "status_pause_busy_"
	switch p.Reason {
	case ai.ReasonQuota:
		prefix = "status_pause_quota_"
	case ai.ReasonFailed:
		prefix = "status_pause_failed_"
	}
	d := time.Until(p.Until)
	switch {
	case d <= 0:
		return mc(l, prefix+"soon")
	case d < time.Minute:
		return mc(l, prefix+"sec", i18n.Args{"seconds": int((d + time.Second - 1) / time.Second)})
	default:
		return mc(l, prefix+"min", i18n.Args{"minutes": int((d + time.Minute - 1) / time.Minute)})
	}
}

func carriesContextPolicy(p ModelPurpose) bool {
	return p.ID == "assistant" || p.ID == purposeMain || p.ID == "agent.new"
}

// modelPurpose is purpose id as Settings › Model configuration shows it: what it is set to, what it runs on, and how that stands.
func (s *Service) modelPurpose(ctx context.Context, id string, providers []ModelProvider) (ModelPurpose, error) {
	p, err := s.modelPurposeDef(ctx, id)
	if err != nil {
		return p, err
	}
	p.Launch = p.launch()
	recordID := modelRecordID(p)
	r, err := s.modelRecord(ctx, recordID)
	if err != nil {
		return p, err
	}
	p.Override, p.Revision = r.Binding, r.Revision
	readOnly := recordID != id
	if readOnly {
		p.Override = ModelBinding{}
	}
	p.Effective, err = s.resolveModel(ctx, id)
	if err != nil {
		return p, err
	}
	base, from, err := s.modelBaseline(ctx, p)
	if err != nil {
		return p, err
	}
	p.InheritedFrom = inheritedLabel(s.requestCtxLang(ctx), p, base, from, providers)
	if isExtensionPurpose(p.ID) && !readOnly {
		p.Candidates = s.purposeCandidates(ctx, p.ID, r.Candidates, p.Effective)
	}
	if p.Kind == "api" {
		p.MachineID = s.settings(ctx).MachineID // where a launcher picked for it runs (models_run.go)
	}
	stored := s.storedLaunchers(ctx)
	p.Fields = []string{"provider", "model"}
	p.ProviderIDs = []string{}
	for _, v := range providers {
		offered := s.modelProviderCompatible(p, v, stored)
		if offered {
			p.ProviderIDs = append(p.ProviderIDs, v.ID)
		}
		if v.ID == p.Effective.Provider {
			if p.Effective.Model == "" {
				p.Effective.Model = v.Model
			}
			if p.Kind == "api" && (v.API == "responses" || v.API == "messages" || v.API == "chat" || v.API == "") {
				p.Fields = append(p.Fields, "effort")
			}
		}
	}
	if p.Candidates != nil {
		for _, provider := range s.candidateProviders(ctx, p.Effective.Provider) {
			id := "launcher." + provider.Name
			if slices.Contains(p.ProviderIDs, id) {
				p.Candidates.DirectProviderIDs = append(p.Candidates.DirectProviderIDs, id)
			}
		}
	}
	if p.Kind == "launcher" {
		p.Fields = append(p.Fields, "effort", "permission_mode", "speed")
		if carriesContextPolicy(p) {
			p.Fields = append(p.Fields, "context_policy")
		}
	}
	if len(p.ConfigDirs) > 0 {
		p.Fields = append(p.Fields, "config_dir")
	}
	l := s.requestCtxLang(ctx)
	p.Status = modelUnverified
	if scope := s.purposeScopeStatus(ctx, l, p.Effective.Provider, p.MachineID); p.Kind == "launcher" && scope != "" {
		p.Status = scope // the provider is out of the main chat's computer's scope: why it does not run there
	} else if !slices.Contains(p.ProviderIDs, p.Effective.Provider) && !s.mainChatOffers(ctx, p) {
		// The provider list leaves out a runtime's launchers: one the main chat's picker offers on its computer is not
		// incompatible (#11772); one gone from that computer, or one there that can't run the assistant, still is.
		p.Status = mc(l, "status_provider_incompatible")
		if p.Kind == "api" && strings.HasPrefix(p.Effective.Provider, "legacy.") && s.legacyModelConfig(ctx, p.Effective.Provider).BaseURL == "" {
			p.Status = mc(l, s.noAPIStatus(ctx))
		}
	} else if p.Kind == "api" {
		config, e := s.apiConfig(ctx, p.Effective)
		switch {
		case config.RunLauncher != "": // the launcher's own model when none is chosen
			if e != nil {
				p.Status = i18n.Localize(e, l) // no main chat computer
			} else if d, ok := s.device(ctx, config.ViaMachine); ok && !d.Online {
				p.Status = mc(l, "status_machine_offline")
			} else if pause := ai.Held(config); pause != nil {
				p.Status, p.Limit = pauseStatus(l, *pause), pause
			}
		case p.Effective.Model == "":
			p.Status = mc(l, "status_no_model")
		case e != nil:
			p.Status = i18n.Localize(e, l)
		case config.APIKey == "" && config.APIKeyFile == "":
			p.Status = mc(l, "status_no_credentials")
		default:
			if pause := ai.Held(config); pause != nil {
				p.Status, p.Limit = pauseStatus(l, *pause), pause
			}
		}
	} else if p.Kind == "plugin" {
		for _, provider := range providers {
			if provider.ID == p.Effective.Provider && provider.Status != "" {
				p.Status = provider.Status
				break
			}
		}
	} else if p.Kind == "launcher" && p.MachineID != "" {
		if d, ok := s.device(ctx, p.MachineID); ok {
			if !d.Online {
				p.Status = mc(l, "status_machine_offline")
			} else if d.Version != "" && !d.ModelConfiguration {
				p.Status = mc(l, "status_node_outdated")
			}
		}
	}
	if readOnly {
		p.Fields = []string{}
		for _, category := range modelPurposes {
			if category.ID == recordID {
				p.InheritedFrom = purposeName(l, category.ID)
				break
			}
		}
	}
	return p, nil
}

func (s *Service) modelConfigRoutes() {
	s.handle("GET /api/v1/model-config", func(w http.ResponseWriter, r *http.Request) {
		// Every purpose resolves against the same provider list and records: each key is read once (read-only).
		ctx := withSettingsMemo(r.Context())
		providers := s.modelProviders(ctx)
		purposes := []ModelPurpose{}
		for _, id := range modelConfigIDs {
			p, err := s.modelPurpose(ctx, id, providers)
			if err != nil {
				apierr.Write(w, 500, err)
				return
			}
			purposes = append(purposes, p)
		}
		// The extensions' own (model_rpc.go), after the categories: each with its own record, like Lark /agent.
		for _, x := range s.modelExtensions(ctx) {
			p, err := s.modelPurpose(ctx, assistantwire.ExtensionPurposePrefix+x.StorageKey(), providers)
			if err != nil {
				apierr.Write(w, 500, err)
				return
			}
			purposes = append(purposes, p)
		}
		s.addModelUsage(ctx, purposes)
		out := map[string]any{"purposes": purposes, "providers": providers}
		if p, tiers := s.profileTiers(ctx); len(tiers) > 0 { // as the New Agent form's, whatever computer has their launchers
			out["tier_context_version"] = p.UpdatedAt
			out["tiers"], out["tiers_profile"] = tiers, map[string]string{"id": p.ID, "name": p.Name}
		}
		apierr.WriteJSON(w, out)
	})
	detail := func(w http.ResponseWriter, r *http.Request) {
		// Read-only, also after update's write: a memo of its own, made after the write.
		ctx := withSettingsMemo(r.Context())
		providers := s.modelProviders(ctx)
		p, err := s.modelPurpose(ctx, r.PathValue("id"), providers)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errModelPurposeNotFound) {
				status = http.StatusNotFound
			}
			apierr.Write(w, status, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"purpose": p, "providers": providers})
	}
	s.handle("GET /api/v1/model-config/purposes/{id}", detail)
	s.handle("GET /api/v1/model-config/providers/{id}/models", s.providerModels)
	// Both verbs keep sparse updates and the same revision-checked write path.
	update := func(w http.ResponseWriter, r *http.Request) {
		var in modelPatch
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			apierr.Write(w, 400, err)
			return
		}
		if f := s.modelConfig.Update(r.Context(), r.PathValue("id"), in); f != nil {
			writeModelSettingsError(w, f.Status, f.Err)
			return
		}
		detail(w, r)
	}
	s.handle("PATCH /api/v1/model-config/purposes/{id}", update)
	s.handle("PUT /api/v1/model-config/purposes/{id}", update)
	s.handle(assistantwire.TierContextPatch, s.updateTierSettings)
	s.handle(assistantwire.TierSpeedPatch, s.updateTierSettings)
}

func (s *Service) updateTierSettings(w http.ResponseWriter, r *http.Request) {
	if !userOnly(w, r) {
		return
	}
	var in struct {
		Profile string
		Version *time.Time
		Policy  json.RawMessage `json:"context_policy"`
		Speed   *string         `json:"speed"`
	}
	if err := decodeBody(w, r, &in, 4096); err != nil {
		writeBodyErr(w, err, err)
		return
	}
	var policy *proto.ContextPolicy
	var err error
	if r.Pattern == assistantwire.TierContextPatch {
		in.Speed = nil
		policy, err = contextpolicy.Decode(in.Policy)
		if err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
	} else if in.Speed == nil || !proto.ValidSpeed(*in.Speed) {
		writeModelSettingsError(w, http.StatusBadRequest, i18n.Err("assistant-models.err_speed"))
		return
	}
	if policy == nil && in.Speed == nil || in.Profile == "" || in.Version == nil {
		apierr.Write(w, http.StatusBadRequest, errors.New("profile, version and context_policy are required"))
		return
	}
	actor := ProfileActor{Kind: "device", Name: r.Header.Get(assistantwire.DeviceNameHeader)}
	tier := r.PathValue("tier")
	status, err := s.saveTierSettings(r.Context(), in.Profile, tier, *in.Version, policy, in.Speed, actor)
	if status == http.StatusConflict {
		apierr.WriteCode(w, http.StatusConflict, "model_config_conflict", i18n.Err("assistant-models.err_conflict"))
		return
	}
	if err != nil {
		writeModelSettingsError(w, status, err)
		return
	}
	if in.Speed != nil {
		apierr.WriteJSON(w, map[string]string{"profile": in.Profile, "tier": tier, "speed": *in.Speed})
		return
	}
	apierr.WriteJSON(w, assistantwire.TierContextReceipt{Tier: tier, Profile: in.Profile, Policy: *policy})
}
