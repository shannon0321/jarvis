package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings/modelconfig"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// newModelConfig wires Settings › Model configuration's update and its persona_settings keys (models.<purpose>,
// model_config.kb) to the purposes as modelPurpose reads them. No credential field is part of either.
func (s *Service) newModelConfig() *modelconfig.Domain {
	uses := make([]modelconfig.Use, 0, len(modelPurposes))
	for _, p := range modelPurposes {
		uses = append(uses, modelconfig.Use{
			ID: p.ID, Kind: p.Kind, Parent: p.Parent, Own: p.Parent == "" || ownModelRecord(p.ID),
			ConfigDirs: len(p.ConfigDirs) > 0, ContextPolicy: carriesContextPolicy(p),
		})
	}
	return modelconfig.New(modelconfig.Dependencies{
		Read: func(ctx context.Context, id string) (modelconfig.Purpose, error) {
			providers := s.modelProviders(ctx)
			p, err := s.modelPurpose(ctx, id, providers)
			return modelUse{s, p, providers}, err
		},
		Lock: &s.models.mu, Once: withEffortMemo, NotFound: errModelPurposeNotFound, Conflict: errModelConflict, ModelID: checkModelID,
		Uses: uses, Name: purposeName, Language: s.lang, Now: time.Now, ContextReport: s.purposeContextSettingsDetails,
		Approve: func(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			if c, ok := ctx.Value(toolCallerKey{}).(toolCaller); ok {
				ix.MachineID, ix.SessionID = c.machine, c.conversation
			}
			return s.waitPreparedCard(ctx, ix, op)
		},
		Guard: func(ctx context.Context, key, launcher, model string, save func(context.Context) error) error {
			return s.recovery.Change(ctx, key, recovery.Target{Launcher: launcher, Model: model}, save)
		},
	})
}

// modelUse is one purpose read for the model configuration's update, with the providers it was read against.
type modelUse struct {
	s         *Service
	p         ModelPurpose
	providers []ModelProvider
}

func (u modelUse) Facts() modelconfig.Facts {
	p := u.p
	return modelconfig.Facts{ID: p.ID, Kind: p.Kind, Revision: p.Revision, Override: p.Override, Effective: p.Effective,
		InheritedFrom: p.InheritedFrom, Status: p.Status, Fields: p.Fields, ProviderIDs: p.ProviderIDs, ConfigDirs: p.ConfigDirs}
}

func (u modelUse) Effective(ctx context.Context, b ModelBinding) (ModelBinding, error) {
	base, _, err := u.s.modelBaseline(ctx, u.p)
	return effectiveModel(u.p, base, b), err
}

func (u modelUse) Validate(ctx context.Context, b ModelBinding) error {
	return u.s.validateModel(ctx, u.p, b, u.providers)
}

func (u modelUse) TakesEffort(ctx context.Context, b ModelBinding) error {
	config, err := u.s.apiConfig(ctx, b)
	if err == nil && !messagesAPI(config.API) && config.API != "responses" && config.API != "chat" {
		err = i18n.Err("assistant-models.err_api_effort")
	}
	return err
}

func (u modelUse) Candidates(ctx context.Context, raw json.RawMessage) (any, error) {
	return u.s.patchCandidates(ctx, u.p, raw)
}

func (u modelUse) Save(ctx context.Context, b, effective ModelBinding, candidates any, set bool) error {
	c, _ := candidates.(*candidateSetting)
	if err := u.s.writeModelRecord(ctx, u.p.ID, u.p.Revision, b, c, set); err != nil {
		return err
	}
	if u.p.ID == "assistant" && effective.PermissionMode != u.p.Effective.PermissionMode {
		u.s.rooms.DefaultChanged()
	}
	if u.p.Kind == "api" {
		if config, err := u.s.apiConfig(ctx, effective); err == nil {
			ai.ResetGate(config)
		}
	}
	return nil
}

func (u modelUse) DefaultModel(provider string) string {
	if i := slices.IndexFunc(u.providers, func(v ModelProvider) bool { return v.ID == provider }); i >= 0 {
		return u.providers[i].Model
	}
	return ""
}

// Test is the existing launcher or connection check, on the computer the purpose runs on.
func (u modelUse) Test(ctx context.Context, provider string) (string, proto.LauncherCheck, error) {
	i := slices.IndexFunc(u.providers, func(v ModelProvider) bool { return v.ID == provider })
	if i < 0 {
		return "", proto.LauncherCheck{}, i18n.Err("assistant-models.err_provider_missing")
	}
	purpose := ""
	if u.p.CategoryID == "assistant" {
		purpose = "assistant"
	}
	ctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	return u.s.checkModelProvider(ctx, u.providers[i], u.p.MachineID, purpose)
}

func (u modelUse) View(ctx context.Context) (any, any) {
	compatible := make([]ModelProvider, 0, len(u.p.ProviderIDs))
	for _, v := range u.providers {
		if slices.Contains(u.p.ProviderIDs, v.ID) {
			compatible = append(compatible, v)
		}
	}
	return u.p.localized(u.s.requestCtxLang(ctx)), compatible
}
