package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// TaskExecution is the shared execution context for scheduled prompts and their content references.
// An empty model or effort means the launcher's own default, not another provider's default.
type TaskExecution struct {
	MachineID          string `json:"machine_id"`
	Launcher           string `json:"launcher"`
	Agent              string `json:"agent,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	Runtime            string `json:"runtime,omitempty"` // legacy Claude execution evidence; new Claude runs use the CLI
	Cwd                string `json:"cwd,omitempty"`
	PermissionMode     string `json:"permission_mode,omitempty"`
	BindingFingerprint string `json:"binding_fingerprint,omitempty"` // independent of node discovery
	Fingerprint        string `json:"fingerprint,omitempty"`         // includes the observed launcher identity
	LegacyCompatible   bool   `json:"legacy_compatible,omitempty"`   // the conversation was admitted with inherited, ordinary execution
}

// ContextResetTokens is the context a conversation a recurring task reuses may hold before its next run leaves it for a
// new one: every run sends all of it again (a 15-minute patrol sent 208M input tokens in 56 runs). The task's saved
// state goes into the new conversation's first prompt (TaskStatePrompt), so cursors and what was reported carry over.
const ContextResetTokens = 100_000

// Outgrew reports whether t's next run must leave a conversation that holds used tokens of context. A one-off goes on
// in the conversation it was asked in, whatever its size.
func (t Task) Outgrew(used int) bool {
	return t.Repeat != RepeatOnce && used >= ContextResetTokens
}

func (t Task) StartsFresh() bool {
	return t.FreshEachRun && t.Repeat != RepeatOnce
}

func (t Task) ContinuesSource() bool {
	return t.SessionID != "" && !t.StartsFresh()
}

var errTaskEditGone = i18n.Err("assistant-schedule.gone")

// taskEditConfig keeps the fields that identify the edit's validated configuration and authorization.
func taskEditConfig(t Task) Task {
	t.RunMachineID, t.RunSessionID, t.RunLauncher, t.RunExecution, t.RunAgentSpec = "", "", "", nil, ""
	t.AgentTarget = t.AgentTarget.ConfigOnly()
	t.LastRun, t.StatusRun = time.Time{}, time.Time{}
	t.LastSessionID, t.LastStatus, t.LastError = "", "", ""
	t.StateNote = nil
	t.clearSkip() // a skip can be armed or consumed while a configuration edit is being validated
	if t.Repeat == RepeatInterval {
		t.At = time.Time{} // due runs advance At; ArmedAt records a deliberate retime
	}
	return t
}

// A saved selection can be paused or renamed without contacting its node.
func TaskInputEditNeedsValidation(before, after Task) bool {
	if (!before.Enabled && after.Enabled) || !reflect.DeepEqual(before.StateNote, after.StateNote) {
		return true
	}
	config := func(t Task) Task {
		t = taskEditConfig(t)
		t.Title, t.Enabled, t.DisabledAt = "", false, time.Time{}
		// Execution bindings are compared through the canonical model record.
		t.Launcher, t.Model, t.Effort = "", "", ""
		t.At, t.ArmedAt, t.Until = t.At.UTC(), t.ArmedAt.UTC(), t.Until.UTC()
		if len(t.Weekdays) == 0 {
			t.Weekdays = nil
		}
		return t
	}
	return !reflect.DeepEqual(config(before), config(after))
}

func (s *Domain) MergeTaskEditRuntime(task *Task, before, current Task) error {
	if !reflect.DeepEqual(taskEditConfig(before), taskEditConfig(current)) {
		return s.deps.ModelConflict
	}
	if reflect.DeepEqual(before.StateNote, task.StateNote) {
		task.StateNote = current.StateNote
	} else if !reflect.DeepEqual(before.StateNote, current.StateNote) {
		return errTaskStateChanged
	}
	if s.deps.Configuration.SameAgentTarget(before.AgentTarget, task.AgentTarget) {
		task.RunMachineID, task.RunSessionID = current.RunMachineID, current.RunSessionID
		task.RunLauncher, task.RunExecution = current.RunLauncher, current.RunExecution
		task.RunAgentSpec = current.RunAgentSpec
	}
	task.LastRun, task.StatusRun = current.LastRun, current.StatusRun
	task.LastSessionID, task.LastStatus, task.LastError = current.LastSessionID, current.LastStatus, current.LastError
	if before.Repeat == RepeatInterval && task.Repeat == RepeatInterval && task.EveryMinutes == before.EveryMinutes &&
		task.ArmedAt.Equal(before.ArmedAt) && task.Enabled == before.Enabled && !current.At.Equal(before.At) {
		task.At = current.At
	}
	task.keepSkipFrom(current)
	return nil
}

func CompatibleTaskExecution(old, next TaskExecution) bool {
	if old.BindingFingerprint != "" && old.BindingFingerprint != next.BindingFingerprint {
		return false
	}
	// Older snapshots can still compare an observed digest. Their empty-identity digest only records the binding.
	if old.BindingFingerprint == "" && old.Fingerprint == next.BindingFingerprint {
		old.Fingerprint = ""
	}
	if old.Fingerprint == "" || next.Fingerprint == "" {
		old.Fingerprint, next.Fingerprint = "", ""
	}
	if old.Agent == "" || next.Agent == "" {
		old.Agent, next.Agent = "", ""
	}
	old.BindingFingerprint, next.BindingFingerprint = "", ""
	old.LegacyCompatible, next.LegacyCompatible = false, false
	// Permission changes can be applied to a compatible session; the agent, directory and model identity cannot.
	old.PermissionMode, next.PermissionMode = "", ""
	return old == next
}

// ErrTaskModelNeedsOwnConversation: a task that runs into the conversation it came from keeps that conversation's
// launcher, so its own launcher / model / effort would never be used.
var ErrTaskModelNeedsOwnConversation = errors.New("launcher / model / effort need the task to run in its own conversation (pass new_conversation: true for a follow-up)")

// hasTaskModel says whether a schedule tool set any of the task's own launcher, model or effort.
func HasTaskModel(launcher, model, effort *string) bool {
	return launcher != nil || model != nil || effort != nil
}

func NonEmpty(v *string) bool { return v != nil && *v != "" }

func (s *Domain) applyAgentTargetToTask(old Task, t *Task, target *assistantwire.AgentTarget) {
	changed := !s.deps.Configuration.SameAgentTarget(old.AgentTarget, target)
	t.AgentTarget = target
	if target != nil {
		t.SessionID, t.ExecutionMachineID, t.Cwd = "", "", ""
		if target.Mode == assistantwire.TargetModeReuseAgent {
			t.FreshEachRun = false
		}
		if target.Mode == assistantwire.TargetModeReuseAgent || changed {
			t.RunMachineID, t.RunSessionID, t.RunLauncher, t.RunExecution, t.RunAgentSpec = "", "", "", nil, ""
		}
	} else if old.AgentTarget != nil {
		t.RunMachineID, t.RunSessionID, t.RunLauncher, t.RunExecution, t.RunAgentSpec = "", "", "", nil, ""
	}
}

func ValidateNoAssistantModelWithAgentTarget(target *assistantwire.AgentTarget, hasAssistantModel bool) error {
	if target != nil && hasAssistantModel {
		return fmt.Errorf("top-level launcher / model / effort are for Assistant conversations; put them inside agent_target for new_agent")
	}
	return nil
}

func (s *Domain) WriteTaskExecutionError(w http.ResponseWriter, err error) {
	var inputErr InputValidationError
	if errors.As(err, &inputErr) {
		apierr.Call(w, inputErr.Err)
		return
	}
	status := http.StatusBadRequest
	if errors.Is(err, s.deps.ModelConflict) {
		status = http.StatusConflict
	}
	apierr.Write(w, status, err)
}

// commitTaskExecutionEdit commits the validated configuration with the scheduler's latest runtime state.
func (s *Domain) commitTaskExecutionEdit(ctx context.Context, before *Task, task Task, edit ModelEdit) error {
	s.deps.Configuration.LockModels()
	defer s.deps.Configuration.UnlockModels()
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return err
	}
	defer sc.mu.Unlock()
	i := sc.indexLocked(task.ID)
	if before != nil && i < 0 {
		return errTaskEditGone
	}
	if before == nil && i >= 0 {
		return s.deps.ModelConflict
	}
	revision, err := s.deps.Configuration.ModelRevision(ctx, task.ID)
	if err != nil {
		return err
	}
	if revision != edit.Revision {
		return s.deps.ModelConflict
	}
	if before != nil {
		if err := s.MergeTaskEditRuntime(&task, *before, sc.tasks[i]); err != nil {
			return err
		}
	}
	tasks := slices.Clone(sc.tasks)
	if i < 0 {
		tasks = append(tasks, task)
	} else {
		tasks[i] = task
	}
	c := change{tasks: tasks}
	if edit.Document != nil {
		c.with = map[string]any{edit.Key: edit.Document}
	}
	return s.saveLocked(sc, c)
}

func (s *Domain) writeTaskExecutionCommitError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTaskEditGone):
		apierr.Write(w, http.StatusNotFound, err)
	case errors.Is(err, errTaskStateChanged):
		writeTaskStateError(w, err)
	case errors.Is(err, s.deps.ModelConflict):
		s.WriteTaskExecutionError(w, err)
	default:
		apierr.Write(w, http.StatusServiceUnavailable, err)
	}
}

func (s *Domain) ApplyTaskAgentTarget(ctx context.Context, old Task, t *Task, raw json.RawMessage, present bool) error {
	if !present {
		if t.AgentTarget == nil {
			return nil
		}
		target, err := s.deps.Configuration.ValidateSavedAgentTarget(t.AgentTarget, t.StartsFresh())
		if err == nil {
			t.AgentTarget = target
		}
		return err
	}
	target, _, err := s.deps.Configuration.ResolveAgentTarget(ctx, raw, t.StartsFresh())
	if err != nil {
		return err
	}
	s.applyAgentTargetToTask(old, t, target)
	return nil
}
