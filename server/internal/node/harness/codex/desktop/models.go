package desktop

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const modelRefresh = 10 * time.Minute

type modelEntry struct {
	at     time.Time
	models map[string]codex.ModelEfforts
}

func (d *Catalog) ModelMetadata(home, model string) (codex.ModelEfforts, bool) {
	if model == "" {
		return codex.ModelEfforts{}, false
	}
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	entry := d.models[home]
	if d.now().Sub(entry.at) >= modelRefresh {
		models, _ := codex.ReadHomeModelEfforts(home)
		entry = modelEntry{at: d.now(), models: models}
		d.models[home] = entry
	}
	meta, known := entry.models[model]
	return meta, known
}

func (d *Catalog) Efforts(home, model string) []string {
	if meta, known := d.ModelMetadata(home, model); known {
		return meta.Levels
	}
	return proto.CodexEffortLevels
}

// ObservedSettings records what the latest turn ran with.
type ObservedSettings struct {
	Model, Effort     string
	ModelAt, EffortAt time.Time
}

// Pick is the setting acknowledged by the desktop window for the next turn.
type Pick struct {
	model, effort     string
	modelAt, effortAt time.Time
	hasEffort         bool
}

func (p Pick) With(model string, setModel bool, effort string, setEffort bool, now time.Time) Pick {
	if setModel {
		p.model, p.modelAt = model, now
	}
	if setEffort {
		p.effort, p.hasEffort, p.effortAt = effort, true, now
	}
	return p
}

// Initial applies the acknowledged settings to a newly created thread.
func (p *Pick) Initial(model, effort string) (string, string) {
	if p == nil {
		return model, effort
	}
	return cmp.Or(p.model, model), cmp.Or(p.effort, effort)
}

func (p *Pick) current(fallback, model string, modelAt time.Time, effort string, effortAt time.Time) (string, string) {
	model = cmp.Or(model, fallback)
	if p != nil && p.model != "" && p.modelAt.After(modelAt) {
		model = p.model
	}
	if p != nil && p.hasEffort && p.effortAt.After(effortAt) {
		effort = p.effort
	}
	return model, effort
}

// ProjectSettings advertises the desktop model picker and projects the latest acknowledged choice.
func (d *Catalog) ProjectSettings(s *proto.Session, home, thread string, observed ObservedSettings, pick *Pick) {
	if s.Capabilities != nil {
		s.Capabilities.Model = proto.Bool(true)
	}
	row := d.Threads(home)[thread]
	s.Model, s.Effort = pick.current(row.Model, s.Model, observed.ModelAt, cmp.Or(observed.Effort, row.Effort), observed.EffortAt)
	s.Efforts = d.Efforts(home, cmp.Or(s.Model, observed.Model))
	if len(s.Efforts) == 0 {
		s.Efforts, s.Effort = nil, ""
	}
}

func (d *Catalog) PendingEffort(home, model, requested, pending string) string {
	if model != "" && requested == "" && pending != "" {
		if meta, known := d.ModelMetadata(home, model); known && !slices.Contains(meta.Levels, pending) {
			return codex.ReconcileEffort(meta)
		}
	}
	return cmp.Or(requested, pending)
}

type SettingsChange struct {
	Effort    string
	SetEffort bool
}

// PlanSettings reconciles the requested model with the next turn's effort.
func (d *Catalog) PlanSettings(ctx context.Context, home, thread, model, effort string, observed ObservedSettings, pick *Pick) (SettingsChange, error) {
	row := d.Threads(home)[thread]
	currentModel, currentEffort := pick.current(row.Model, observed.Model, observed.ModelAt, cmp.Or(observed.Effort, row.Effort), observed.EffortAt)
	change := SettingsChange{Effort: effort, SetEffort: effort != ""}
	if effort != "" {
		levels := d.Efforts(home, cmp.Or(model, currentModel))
		if len(levels) == 0 {
			return change, errors.New(i18n.T(i18n.From(ctx), "codex-desktop.effort_unavailable"))
		}
		if !slices.Contains(levels, effort) {
			return change, errors.New(i18n.T(i18n.From(ctx), "codex-desktop.effort_unsupported", i18n.Args{"effort": effort, "levels": strings.Join(levels, " / ")}))
		}
	} else if meta, known := d.ModelMetadata(home, model); known {
		if len(meta.Levels) == 0 {
			change.SetEffort = true
		} else if currentEffort != "" && !slices.Contains(meta.Levels, currentEffort) {
			change.Effort = codex.ReconcileEffort(meta)
			change.SetEffort = change.Effort != ""
		}
	}
	return change, nil
}
