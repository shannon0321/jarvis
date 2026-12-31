package agyruntime

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Model is one selectable model of the CLI. Its ID names a model and thinking
// level together, as session/set_model takes it.
type Model struct {
	DisplayName string
}

type Catalog struct {
	picker    []proto.AgentModel
	Policy    modelcatalog.Policy
	Secondary map[string]bool
	Default   string
	Models    map[string]Model
	Order     []string
}

// catalogOf reads the models a session reply offers; the account default is
// the model a new session starts with.
func catalogOf(state *acp.ModelState) Catalog {
	c := Catalog{Models: map[string]Model{}}
	if state == nil {
		return c
	}
	c.Default = state.CurrentModelID
	for _, model := range state.AvailableModels {
		if model.ModelID == "" {
			continue
		}
		if _, seen := c.Models[model.ModelID]; !seen {
			c.Order = append(c.Order, model.ModelID)
		}
		c.Models[model.ModelID] = Model{DisplayName: model.Name}
	}
	return c
}

func (c Catalog) pickerRows() []proto.AgentModel {
	if c.picker != nil {
		return c.picker
	}
	ids := c.Order
	if ids == nil {
		ids = slices.Sorted(maps.Keys(c.Models))
	}
	models := make([]proto.AgentModel, 0, len(ids))
	for _, id := range ids {
		model := c.Models[id]
		models = append(models, proto.AgentModel{ID: id, Name: cmp.Or(strings.TrimSpace(model.DisplayName), id),
			Default: id == c.Default, Secondary: c.Secondary[id]})
	}
	return c.Policy.Normalize(models)
}

func (c Catalog) resolveModel(spec assistantwire.ModelSpec) (string, Model, error) {
	id := cmp.Or(spec.ModelID, c.Default)
	if _, ok := c.Models[id]; !ok {
		for _, key := range slices.Sorted(maps.Keys(c.Models)) {
			if c.Models[key].DisplayName == id {
				id = key
				break
			}
		}
	}
	model, exact := c.Models[id]
	sameVariant := exact && c.Policy.VariantEffortOf(proto.AgentModel{ID: id, Name: model.DisplayName}) == spec.Effort
	if spec.Effort != "" && spec.Effort != "auto" && !sameVariant || !exact {
		var resolved bool
		id, _, resolved = modelcatalog.ResolveNativeModel(c.pickerRows(), c.Policy, id, spec.Effort)
		if !resolved {
			return "", Model{}, modelSelectionError(cmp.Or(spec.ModelID, c.Default))
		}
		model, exact = c.Models[id]
	}
	if !exact {
		return "", Model{}, modelSelectionError(cmp.Or(spec.ModelID, c.Default))
	}
	return id, model, nil
}

func modelSelectionError(model string) error {
	return &rpc.Error{Code: assistantwire.CodeLauncherModelUnavailable,
		Message: i18n.T(i18n.Default, "rpc-errors.launcher_model_unavailable", i18n.Args{"model": model}),
		Data:    assistantwire.LauncherModelUnavailableData(model)}
}

const modelCatalogUnavailable = "model_catalog_unavailable"

// errModelsUnread: the server has no model list yet, after a passing failure upstream. It refuses no choice.
func errModelsUnread() error {
	return &rpc.Error{Code: modelCatalogUnavailable, Message: i18n.T(i18n.Default, "rpc-errors.model_catalog_unavailable"),
		Data: []byte(`{"delivered":"none","retryable":true}`)}
}

// errStartTimeout reports that the native handshake expired and the server was ended.
func errStartTimeout() error {
	return &rpc.Error{Code: "agy_start_timeout", Message: i18n.T(i18n.Default, "rpc-errors.agy_start_timeout", i18n.Args{"seconds": int(harness.SessionOpenTimeout.Seconds())}),
		Data: []byte(`{"delivered":"none","retryable":true}`)}
}

func applyTurnOptions(s *row, p parameters) {
	if p.Model != "" {
		s.Model, s.Effort = p.Model, ""
	}
	if p.Effort != "" {
		s.Effort = p.Effort
	}
	// Existing assistant sessions can predate the role on the stored row.
	s.Assistant = s.Assistant || p.Assistant
	// A read-only Agent stays in plan mode. An assistant can leave it in place.
	if p.Mode != "" && (s.Assistant || s.PermissionMode != proto.ModePlan) {
		s.PermissionMode = p.Mode
	}
}

func (r *Runtime) changeModes(id string, p parameters) error {
	return r.change(id, func(s *row) error {
		if s.Archived {
			return &rpc.Error{Code: "not_found", Message: "Antigravity session is archived"}
		}
		p.Mode = p.Perm
		applyTurnOptions(s, p)
		if p.Model == "" && p.Effort == "" {
			return nil
		}
		sample, found := r.catalogFor(s.Launcher)
		if !found {
			return errModelsUnread()
		}
		selection, _, err := sample.catalog.selection(s.Model, s.Effort, p.Effort != "")
		if err != nil {
			return err
		}
		s.Model, s.Effort = selection.ModelID, selection.Effort
		return nil
	})
}

// Existing rows can carry an effort from their previous model. A selected
// native variant is sufficient when the request did not specify an effort.
func (c Catalog) selection(model, effort string, explicitEffort bool) (assistantwire.ModelSpec, Model, error) {
	id, native, err := c.resolveModel(assistantwire.ModelSpec{ModelID: model, Effort: effort})
	if err != nil && !explicitEffort {
		id, native, err = c.resolveModel(assistantwire.ModelSpec{ModelID: model})
	}
	level := cmp.Or(modelcatalog.VariantEffort(c.pickerRows(), id), c.Policy.VariantEffortOf(proto.AgentModel{ID: id, Name: native.DisplayName}))
	return assistantwire.ModelSpec{ModelID: id, Effort: level}, native, err
}
