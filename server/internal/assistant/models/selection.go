package models

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type SelectionRequest struct {
	Launcher, Model, Effort         string
	ExplicitLauncher, ExplicitModel bool
	Remembered, RequireDefault      bool
	AdmitLauncher                   func() error
	NamesDefault                    func(launcher, model string) bool
	DefaultChoices                  string
	ReadContext                     bool
	ContextPeer                     bool
	LegacyContext                   *proto.LegacyLaunchContext
	ContextLayers                   func(proto.AgentModel) []contextpolicy.Layer
}

// CatalogReader uses the picker's freshness window when checking a miss.
type CatalogReader func(ctx context.Context, reprobe bool) (proto.LauncherModels, error)

type Selection struct {
	Model             string
	ContextCapability *proto.ModelContextCapability
	ContextBinding    *proto.LaunchBinding
}

// ValidateSelection admits the launcher, then checks the exact catalog used by the picker.
func ValidateSelection(ctx context.Context, req SelectionRequest, read CatalogReader) (Selection, error) {
	if req.AdmitLauncher != nil {
		if err := req.AdmitLauncher(); err != nil {
			return Selection{}, err
		}
	}
	if req.Model == "" && req.Effort == "" && !req.RequireDefault && !req.ReadContext && req.NamesDefault == nil {
		return Selection{}, nil
	}
	if req.Model != "" && !proto.ValidModelID(req.Model) {
		return Selection{}, i18n.Err("assistant-models.err_model_invalid", i18n.Args{"model": req.Model})
	}
	initial, cancel := context.WithTimeout(ctx, 10*time.Second)
	catalog, err := read(initial, false)
	cancel()
	model, row := matchSelection(catalog.Models, req.Model, req.Remembered, modelcatalog.TypedModel(catalog))
	if row.ID == "" && req.Model != "" {
		reprobe, cancel := context.WithTimeout(ctx, 5*time.Second)
		if next, refreshErr := read(reprobe, true); refreshErr == nil {
			catalog, err = next, nil
			model, row = matchSelection(catalog.Models, req.Model, req.Remembered, modelcatalog.TypedModel(catalog))
		}
		cancel()
	}
	if ctx.Err() != nil {
		return Selection{}, ctx.Err()
	}
	if catalog.Locked != "" && req.ExplicitModel {
		return Selection{}, i18n.Err("assistant-model_pick.err_locked", i18n.Args{"launcher": req.Launcher})
	}
	if req.RequireDefault && model == "" && req.Model == "" {
		return Selection{}, i18n.ErrEnglish("assistant-models.err_selection_default", i18n.Args{"launcher": req.Launcher, "models": candidateModels(catalog.Models), "choices": req.DefaultChoices})
	}
	if row.ID == "" && req.Model != "" {
		// A known closed catalog stays closed even when it was empty or its refresh failed.
		unknown := catalog.AllowTypedModel == nil && (err != nil || len(catalog.Models) == 0)
		if !unknown && (!modelcatalog.TypedModel(catalog) || !req.Remembered && !(req.ExplicitLauncher && req.ExplicitModel)) {
			return Selection{}, i18n.ErrEnglish("assistant-models.err_selection_unlisted", i18n.Args{"model": req.Model, "launcher": req.Launcher, "models": candidateModels(catalog.Models)})
		}
		model = req.Model
	}
	policy := modelcatalog.ForLauncher(req.Launcher, catalog.Agent).Catalog
	restricted := row.ExplicitOnly || policy.RequiresExplicit(req.Model, row.ID, row.Resolved)
	if restricted && !req.ExplicitModel {
		// A named binding authorizes only the exact catalog model, never an inferred alias or typed ID.
		if req.NamesDefault == nil || model == "" || model != cmp.Or(row.Resolved, row.ID) || !req.NamesDefault(req.Launcher, model) {
			return Selection{}, i18n.ErrEnglish("assistant-models.err_selection_explicit", i18n.Args{"model": cmp.Or(model, req.Model)})
		}
	}
	if req.Effort != "" {
		levels := row.Efforts
		if len(levels) == 0 {
			engine, _ := harnesspolicy.EngineOf(catalog.Agent)
			levels = engine.EffortLevels()
			if catalog.Agent == "" {
				levels = slices.Clone(proto.EffortWords)
			}
			for _, offered := range catalog.Models {
				levels = append(levels, offered.Efforts...)
			}
			levels = modelcatalog.Efforts(levels)
		}
		if !modelcatalog.LevelWord(req.Effort) || !slices.Contains(levels, req.Effort) {
			return Selection{}, i18n.ErrEnglish("assistant-models_launchers.err_effort_model", i18n.Args{"effort": req.Effort, "model": model, "levels": strings.Join(levels, ", ")})
		}
	}
	selected := Selection{Model: model, ContextCapability: row.ContextCapability}
	if req.ContextLayers != nil {
		layers := req.ContextLayers(row)
		if !req.ContextPeer {
			requested, _, _ := contextpolicy.Inherit(layers...)
			if !contextpolicy.Empty(&requested) {
				return Selection{}, contextpolicy.Refuse(contextpolicy.Unsupported)
			}
		} else {
			bindingModel := cmp.Or(model, req.Model)
			bindingEffort := cmp.Or(req.Effort, row.DefaultEffort)
			selected.ContextBinding, err = contextpolicy.Bind(req.Launcher, bindingModel, bindingEffort,
				catalog.CatalogFingerprint, row.ContextCapability, req.LegacyContext, layers...)
			if err != nil {
				return Selection{}, err
			}
		}
	}
	if req.Model == "" && !req.RequireDefault && !restricted && selected.ContextBinding == nil {
		selected.Model = ""
	}
	return selected, nil
}

func candidateModels(rows []proto.AgentModel) string {
	var ids []string
	for _, row := range rows {
		for _, id := range []string{row.ID, row.Resolved} {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return strings.Join(ids, ", ")
}

// ListedModel is an offered row ID or an equivalent spelling reported by a gateway.
func ListedModel(rows []proto.AgentModel, model string, equivalent bool) bool {
	_, row := matchSelection(rows, model, false, equivalent)
	return row.ID != ""
}

func matchSelection(rows []proto.AgentModel, model string, remembered, equivalent bool) (string, proto.AgentModel) {
	for _, row := range rows {
		switch {
		case model == "" && row.Default:
			return cmp.Or(row.Resolved, row.ID), row
		case model != "" && (row.ID == model || row.Resolved == model):
			return model, row
		}
		for _, id := range row.Variants {
			if id != "" && id == model {
				return model, row
			}
		}
	}
	if model != "" {
		for _, row := range rows {
			if slices.Contains(row.Aliases, model) {
				return model, row
			}
			if row.Family == model {
				return row.ID, row
			}
			if equivalent && (proto.SameLauncherModel(model, row.ID) || proto.SameLauncherModel(model, row.Resolved)) {
				if remembered {
					return model, row
				}
				return row.ID, row
			}
		}
	}
	return "", proto.AgentModel{}
}

// InheritedSpeed resolves an unqualified binding against the catalog's default row.
func InheritedSpeed(rows []proto.AgentModel, model string, b assistantwire.ModelBinding, launcher string) string {
	_, row := matchSelection(rows, model, false, true)
	if b.Speed != "" {
		_, configured := matchSelection(rows, b.Model, false, true)
		if row.ID == configured.ID && slices.Contains(row.Speeds, b.Speed) {
			return b.Speed
		}
	}
	if slices.Contains(row.Speeds, launcher) {
		return launcher
	}
	return ""
}
