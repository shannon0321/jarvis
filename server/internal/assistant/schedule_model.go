package assistant

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
)

// taskModel is a scheduled task's own launcher / model / effort from the schedule_followup tool. A nil field is left as it is; an empty launcher (or model, or effort) clears that part, and
// clearing the launcher returns the task to Main chat. Validation is the one PATCH /model-config applies: the launcher
// has to be one the task's machine starts, and a model is checked on that machine. With save false it only validates
// (an existing task, before its schedule is changed).
func (s *Service) taskModel(ctx context.Context, taskID string, launcher, model, effort *string, save bool) (ModelBinding, error) {
	if !schedule.HasTaskModel(launcher, model, effort) {
		return ModelBinding{}, nil
	}
	if launcher != nil && *launcher != "" && !schedule.LauncherName.MatchString(*launcher) {
		return ModelBinding{}, i18n.Err("assistant-schedule.bad_launcher", i18n.Args{"launcher": strconv.Quote(*launcher)})
	}
	if effort != nil && !modelcatalog.Accepts("claude", nil, *effort) {
		// Not every CLI has it, so its computer may be asked: before anybody waits for the lock, and not again under it.
		ctx = withEffortMemo(ctx)
		if _, err := s.taskModelNow(withSettingsMemo(ctx), taskID, launcher, model, effort, false); err != nil {
			return ModelBinding{}, err
		}
	}
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	return s.taskModelNow(withSettingsMemo(ctx), taskID, launcher, model, effort, save)
}

// taskModelNow is taskModel by what is saved now; with save, under the lock of the model configuration.
func (s *Service) taskModelNow(ctx context.Context, taskID string, launcher, model, effort *string, save bool) (ModelBinding, error) {
	id := "task." + taskID
	if save {
		// An owner save takes the same model lock before changing the schedule.
		// Recheck the current task after the tool's earlier schedule write.
		task, found, err := s.sched.ReadTask(ctx, taskID)
		if err != nil {
			return ModelBinding{}, err
		}
		if found && task.PromptSelections {
			return ModelBinding{}, schedule.ErrTaskSelectionsOwner
		}
	}
	providers := s.modelProviders(ctx)
	p, err := s.modelPurpose(ctx, id, providers)
	if err != nil {
		return ModelBinding{}, err
	}
	if len(p.Fields) == 0 {
		return ModelBinding{}, i18n.Err("assistant-models.err_purpose_readonly")
	}
	in := modelPatch{Model: jsonStringOrNull(model), Effort: jsonStringOrNull(effort)}
	if launcher != nil {
		if *launcher == "" {
			in.Provider = json.RawMessage("null")
		} else {
			in.Provider, _ = json.Marshal(launcherProvider(*launcher))
		}
	}
	b, err := patchModel(p.Override, in)
	if err != nil {
		return ModelBinding{}, err
	}
	base, _, err := s.modelBaseline(ctx, p)
	if err != nil {
		return ModelBinding{}, err
	}
	if b.Provider == "" && (schedule.NonEmpty(model) || schedule.NonEmpty(effort)) && base.Provider != "" {
		// A model or effort without a launcher is checked against the launcher the task runs on now; store that
		// launcher too, or a later change to Main chat could pair the model with another agent.
		b.Provider = base.Provider
	}
	if p.Kind == "launcher" {
		if err := checkModelID(b.Model); err != nil {
			return ModelBinding{}, err
		}
	}
	effective := mergeModel(base, b)
	if b != (ModelBinding{}) {
		if err := s.validateModel(ctx, p, effective, providers); err != nil {
			return ModelBinding{}, err
		}
	}
	if !save {
		return b, nil
	}
	return b, s.saveModelRecord(ctx, id, p.Revision, b)
}

// setTaskModel writes the task's own model configuration from the schedule tools.
func (s *Service) setTaskModel(ctx context.Context, taskID string, launcher, model, effort *string) error {
	_, err := s.taskModel(ctx, taskID, launcher, model, effort, true)
	return err
}

// validateTaskModel checks what setTaskModel would write without writing it.
func (s *Service) validateTaskModel(ctx context.Context, taskID string, launcher, model, effort *string) error {
	_, err := s.taskModel(ctx, taskID, launcher, model, effort, false)
	return err
}

// forgetTaskModel makes a deleted task's override inert, so a later task that happened to get the same id does not
// inherit it. Best effort: a task without a record writes nothing.
func (s *Service) forgetTaskModel(ctx context.Context, taskID string) {
	id := "task." + taskID
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	r, err := s.modelRecord(ctx, id)
	if err != nil || (r.Revision == 0 && r.Binding == (ModelBinding{})) {
		return
	}
	if err := s.saveModelRecord(ctx, id, r.Revision, ModelBinding{}); err != nil {
		s.logf("task %s: clear its model configuration: %v", taskID, err)
	}
}

// jsonStringOrNull is a tool argument as a sparse patch field: nil leaves the field out, "" clears it (null).
func jsonStringOrNull(v *string) json.RawMessage {
	if v == nil {
		return nil
	}
	if *v == "" {
		return json.RawMessage("null")
	}
	raw, _ := json.Marshal(*v)
	return raw
}
