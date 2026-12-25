package external

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PendingSettings keeps a deferred model choice specific to one connection and
// thread. A later connection may report and write the same logical session.
type PendingSettings struct {
	connection, thread string
	Model, Effort      string
}

func (p PendingSettings) Matches(connection, thread string) bool {
	return p.connection == connection && p.thread == thread
}

func (p PendingSettings) Empty() bool { return p.Model == "" && p.Effort == "" }

func (p PendingSettings) Merge(connection, thread string, request Settings) PendingSettings {
	if !p.Matches(connection, thread) {
		p = PendingSettings{connection: connection, thread: thread}
	}
	p.Model = cmp.Or(request.Model, p.Model)
	if request.ClearEffort {
		p.Effort = ""
	} else {
		p.Effort = cmp.Or(request.Effort, p.Effort)
	}
	return p
}

func (p *PendingSettings) Taken(model, effort string) {
	if model == p.Model {
		p.Model = ""
	}
	if effort == p.Effort {
		p.Effort = ""
	}
}

// SelectSettings validates the requested effort against the native catalog
// and reconciles a previously selected effort on a model-only change.
func SelectSettings(models map[string]codex.ModelEfforts, model, effort string, current func() (model string, effort func() string)) (Settings, error) {
	if model != "" && !proto.ValidModelID(model) {
		return Settings{}, fmt.Errorf("invalid model %q", model)
	}
	curModel, curEffort := current()
	choice := Settings{Model: model, Effort: effort}
	if effort != "" {
		target := cmp.Or(model, curModel)
		meta, known := models[target]
		levels := proto.CodexEffortLevels
		if target != "" && known {
			levels = meta.Levels
		}
		if len(levels) == 0 {
			return Settings{}, fmt.Errorf("这个会话的模型不支持设置思考强度")
		}
		if !slices.Contains(levels, effort) {
			return Settings{}, fmt.Errorf("这个会话的模型不支持思考强度 %s（可选：%s）", effort, strings.Join(levels, " / "))
		}
	} else if meta, known := models[model]; model != "" && known {
		if len(meta.Levels) == 0 {
			choice.ClearEffort = true
		} else if e := curEffort(); e != "" && !slices.Contains(meta.Levels, e) {
			choice.Effort = codex.ReconcileEffort(meta)
		}
	}
	return choice, nil
}

// ReadBackSettings supplies persistence only with native evidence of the
// requested model or effort on the correct thread.
func ReadBackSettings(ctx context.Context, source ThreadReader, thread, model, effort string, setEffort bool) (appserver.Thread, bool) {
	actual, err := source.ReadThread(ctx, thread)
	return actual, err == nil && actual.ID == thread && (model == "" || actual.Model == model) && (!setEffort || actual.Effort == effort)
}

// DisplayEffort is the pending choice, then native settings, then the last
// recorded rollout effort or the running model's default.
func DisplayEffort(pending, native, rollout, model string, defaultEffort func(string) string) string {
	if effort := cmp.Or(pending, native, rollout); effort != "" {
		return effort
	}
	if model != "" {
		return defaultEffort(model)
	}
	return ""
}
