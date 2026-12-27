package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func (s *Service) taskMachine(ctx context.Context, t schedule.Task) string {
	return cmp.Or(t.ExecutionMachineID, s.settings(ctx).MachineID)
}

func taskExecutionNeedsOwnChat(t schedule.Task, override ModelBinding) bool {
	// Legacy launcher/effort fields were inert when continuing a source conversation.
	// New changes to those fields are refused at save time; unchanged old records may still continue it.
	return t.ContinuesSource() && (t.ExecutionMachineID != "" || t.Cwd != "" || override.Model != "" || override.ConfigDir != "")
}

// Schedule tools cannot clear the user's execution choices when restoring a task's source conversation.
func (s *Service) checkTaskSourceRestore(ctx context.Context, previous, next schedule.Task) error {
	if !previous.StartsFresh() || !next.ContinuesSource() {
		return nil
	}
	record, err := s.modelRecord(ctx, "task."+next.ID)
	if err != nil {
		return err
	}
	if taskExecutionNeedsOwnChat(next, record.Binding) || record.Binding != (ModelBinding{}) {
		return i18n.Err("assistant-schedule.execution_own_chat")
	}
	return nil
}

// A space's task may choose its computer and model, but its directory and instructions belong to the space.
// Check both edited candidates and stored tasks; validation in the editor alone cannot protect old records.
func checkTaskExecutionSpace(t schedule.Task) error {
	if t.Space != "" && t.Cwd != "" {
		return i18n.Err("assistant-schedule.execution_space_directory")
	}
	return nil
}

// Before continuing a space's assistant, verify its actual cwd against the node's canonical directory of the space
// (a space without one fails: prepareSpace refuses it).
func (s *Service) taskSourceCwd(ctx context.Context, t schedule.Task) (string, bool) {
	if t.Space == "" {
		return "", true
	}
	c, known := s.session(ctx, t.MachineID, t.SessionID)
	if !known || !c.Assistant || c.Space != t.Space {
		return "", false
	}
	cwd, err := s.prepareSpace(ctx, t.MachineID, t.Space)
	return cwd, err == nil && cwd != "" && c.Cwd == cwd
}

func (s *Service) taskExecution(ctx context.Context, t schedule.Task, validate bool, binding ...ModelBinding) (schedule.TaskExecution, error) {
	machine := s.taskMachine(ctx, t)
	ex := schedule.TaskExecution{MachineID: machine, Cwd: t.Cwd, PermissionMode: cmp.Or(t.PermissionMode, s.settings(ctx).DefaultPermissionMode, "bypassPermissions")}
	if err := checkTaskExecutionSpace(t); err != nil {
		return ex, err
	}
	var b ModelBinding
	if len(binding) > 0 {
		b = binding[0]
	} else {
		var err error
		b, err = s.resolveModel(ctx, "task."+t.ID)
		if err != nil {
			return ex, err
		}
	}
	ex.Launcher, ex.Model, ex.Effort = strings.TrimPrefix(b.Provider, "launcher."), b.Model, b.Effort
	ex.PermissionMode = cmp.Or(t.PermissionMode, b.PermissionMode, s.settings(ctx).DefaultPermissionMode, "bypassPermissions")
	ex.BindingFingerprint, ex.Fingerprint = s.taskExecutionFingerprints(ctx, machine, b)
	if !validate {
		ex.Agent = s.launcherCLI(ctx, machine, ex.Launcher)
		if ex.Cwd == "" {
			if d, ok := s.device(ctx, machine); ok {
				ex.Cwd = s.spaceCwd(ctx, d, t.Space) // "" for a space without a directory, never the assistant's
			}
		}
		return ex, nil
	}
	d, ok := s.device(ctx, machine)
	if machine == "" {
		return ex, s.missingAssistantMachine(ctx)
	}
	if !ok || !d.Online {
		return ex, i18n.Err("assistant-schedule.execution_offline")
	}
	if s.isWorkMachine(machine) {
		return ex, errWorkAssistant
	}
	p := ModelPurpose{ID: "task." + t.ID, Kind: "launcher", CategoryID: "assistant", Parent: "assistant", MachineID: machine}
	if err := checkModelID(b.Model); err != nil {
		return ex, err
	}
	previous := t.RunExecution
	if t.RunSessionID == "" {
		previous = nil
	}
	known, err := s.checkTaskLauncher(ctx, machine, ex.Launcher, previous)
	if err != nil {
		return ex, err
	}
	launch := b
	launch.Effort = "" // judged as it was saved; a computer that cannot say what its models list now refuses no run
	if err := s.validateTaskExecutionModel(ctx, p, launch, known); err != nil {
		return ex, err
	}
	if err := s.checkTaskModelCapabilities(ctx, machine, b); err != nil {
		return ex, err
	}
	ex.Agent = s.launcherCLI(ctx, machine, ex.Launcher)
	if ex.Cwd != "" {
		var result struct {
			Cwd string `json:"cwd"`
		}
		if err := s.call(ctx, machine, assistantwire.DeviceAssistantDirectory, map[string]any{"path": ex.Cwd}, &result); err != nil {
			if errors.Is(err, rpc.ErrNotSent) && strings.Contains(err.Error(), "task_execution_wait_timeout") {
				return ex, err
			}
			return ex, i18n.Err("assistant-schedule.execution_directory", i18n.Args{"error": err.Error()})
		}
		if result.Cwd == "" {
			return ex, i18n.Err("assistant-schedule.execution_directory", i18n.Args{"error": "directory validation is unavailable; update this computer"})
		}
		ex.Cwd = result.Cwd
	}
	return ex, nil
}

type taskExecutionEdit struct {
	revision int64
	record   *modelRecord
}

// prepareTaskExecutionEdit reads the model revision that the node checks will validate against.
// The schedule and model writers remain free while the node answers.
func (s *Service) prepareTaskExecutionEdit(ctx context.Context, previous schedule.Task, t *schedule.Task, raw map[string]json.RawMessage) (taskExecutionEdit, error) {
	old, err := s.modelRecord(ctx, "task."+t.ID)
	if err != nil {
		return taskExecutionEdit{}, err
	}
	if t.AgentTarget != nil {
		return taskExecutionEdit{revision: old.Revision}, nil
	}
	record, err := s.patchTaskExecution(ctx, t, raw, old, previous.StartsFresh())
	return taskExecutionEdit{revision: old.Revision, record: record}, err
}

func (s *Service) patchTaskExecution(ctx context.Context, t *schedule.Task, raw map[string]json.RawMessage, old modelRecord, wasFresh bool) (*modelRecord, error) {
	changed := false
	destinationChanged := false
	for key, dst := range map[string]*string{"execution_machine_id": &t.ExecutionMachineID, "cwd": &t.Cwd} {
		if v, ok := raw[key]; ok {
			previous := *dst
			if err := json.Unmarshal(v, dst); err != nil {
				return nil, err
			}
			if key != "cwd" {
				*dst = strings.TrimSpace(*dst)
			}
			if strings.ContainsAny(*dst, "\x00\r\n") {
				return nil, i18n.Err("assistant-models.err_field_invalid")
			}
			destinationChanged = destinationChanged || *dst != previous
			changed = true
		}
	}
	if err := checkTaskExecutionSpace(*t); err != nil {
		return nil, err
	}
	patch := modelPatch{}
	for key, dst := range map[string]*json.RawMessage{"launcher": &patch.Provider, "model": &patch.Model, "effort": &patch.Effort} {
		if v, ok := raw[key]; ok {
			var text string
			if err := json.Unmarshal(v, &text); err != nil {
				return nil, err
			}
			text = strings.TrimSpace(text)
			if key == "launcher" && text != "" {
				if !schedule.LauncherName.MatchString(text) {
					return nil, i18n.Err("assistant-models.err_field_invalid")
				}
				text = launcherProvider(text)
			}
			*dst = jsonStringOrNull(&text)
			changed = true
		}
	}
	if v, ok := raw["model_revision"]; ok {
		var rev int64
		if err := json.Unmarshal(v, &rev); err != nil {
			return nil, err
		}
		if rev != old.Revision {
			return nil, errModelConflict
		}
	}
	b, err := patchModel(old.Binding, patch)
	if err != nil {
		return nil, err
	}
	// Old clients echo launcher/effort during unrelated saves, without the revision used by
	// execution-aware clients. Preserve an equal effective binding rather than creating new pins.
	if changed && raw["model_revision"] == nil && raw["model"] == nil && raw["cwd"] == nil && raw["execution_machine_id"] == nil && string(patch.Provider) != "null" && string(patch.Effort) != "null" {
		if !b.Equal(old.Binding) {
			p := ModelPurpose{ID: "task." + t.ID, Kind: "launcher", CategoryID: "assistant", Parent: "assistant", MachineID: s.taskMachine(ctx, *t)}
			base, _, err := s.modelBaseline(ctx, p)
			if err != nil {
				return nil, err
			}
			if mergeModel(base, b).Equal(mergeModel(base, old.Binding)) {
				b = old.Binding
			}
		}
		changed = !b.Equal(old.Binding)
	}
	source := t.ContinuesSource()
	if taskExecutionNeedsOwnChat(*t, b) || source && b != (ModelBinding{}) && (wasFresh || !b.Equal(old.Binding)) {
		return nil, i18n.Err("assistant-schedule.execution_own_chat")
	}
	// Echoing the stored execution fields with a selected prompt leaves its
	// destination and model unchanged, even if the computer is offline.
	if !changed || (t.PromptSelections && !destinationChanged && b.Equal(old.Binding)) {
		return nil, nil
	}
	if source {
		// Clearing overrides restores the source conversation's context, even while its computer is offline.
		if b.Equal(old.Binding) {
			return nil, nil
		}
		return &modelRecord{Revision: old.Revision + 1, Binding: b}, nil
	}
	p := ModelPurpose{ID: "task." + t.ID, Kind: "launcher", CategoryID: "assistant", Parent: "assistant", MachineID: s.taskMachine(ctx, *t)}
	base, _, err := s.modelBaseline(ctx, p)
	if err != nil {
		return nil, err
	}
	if b.Provider == "" && (b.Model != "" || b.Effort != "") {
		b.Provider = base.Provider
	}
	effective := mergeModel(base, b)
	if err := checkModelID(effective.Model); err != nil {
		return nil, err
	}
	d, ok := s.device(ctx, p.MachineID)
	if !ok || !d.Online {
		return nil, i18n.Err("assistant-schedule.execution_offline")
	}
	if s.isWorkMachine(p.MachineID) {
		return nil, errWorkAssistant
	}
	known, err := s.checkTaskLauncher(ctx, p.MachineID, strings.TrimPrefix(effective.Provider, "launcher."))
	if err != nil {
		return nil, err
	}
	if err := s.validateTaskExecutionModel(ctx, p, effective, known); err != nil {
		return nil, err
	}
	if err := s.checkTaskModelCapabilities(ctx, p.MachineID, effective); err != nil {
		return nil, err
	}
	if t.Cwd != "" {
		var result struct {
			Cwd string `json:"cwd"`
		}
		if err := s.call(ctx, p.MachineID, assistantwire.DeviceAssistantDirectory, map[string]any{"path": t.Cwd}, &result); err != nil {
			return nil, i18n.Err("assistant-schedule.execution_directory", i18n.Args{"error": err.Error()})
		}
		if result.Cwd == "" {
			return nil, i18n.Err("assistant-schedule.execution_directory", i18n.Args{"error": "directory validation is unavailable; update this computer"})
		}
		// Keep the path the user chose. Each run resolves symlinks again on that computer.
	}
	if _, specified := raw["execution_machine_id"]; !specified && (b.Model != "" || b.Effort != "") {
		// Keep the computer on which this override was validated, just as we keep its provider.
		// An explicit empty computer still restores inheritance.
		t.ExecutionMachineID = p.MachineID
	}
	if b.Equal(old.Binding) {
		return nil, nil
	}
	return &modelRecord{Revision: old.Revision + 1, Binding: b}, nil
}

func (s *Service) validateTaskExecutionModel(ctx context.Context, p ModelPurpose, b ModelBinding, catalogKnown bool) error {
	ctx = withLauncherPurpose(ctx, "assistant")
	providers := s.modelProviders(ctx)
	name := strings.TrimPrefix(b.Provider, "launcher.")
	if !catalogKnown && strings.HasPrefix(b.Provider, "launcher.") && schedule.LauncherName.MatchString(name) && !slices.ContainsFunc(providers, func(v ModelProvider) bool { return v.ID == b.Provider }) {
		// Unknown discovery cannot prove absence. Keep model, effort, capability and machine-scope checks.
		providers = append(providers, ModelProvider{ID: b.Provider, Kind: "launcher"})
	}
	return s.validateModel(ctx, p, b, providers)
}

// A successful task catalog is authoritative, including an empty list. The ordinary assistant's legacy fallback
// treats an empty list as unknown; tasks must not silently retain a removed choice or substitute another launcher.
// Configured wrappers and managed providers are merged before checking. Failed discovery remains unknown.
func (s *Service) checkTaskLauncher(ctx context.Context, machine, name string, previous ...*schedule.TaskExecution) (known bool, err error) {
	stored, known := s.storedLaunchersKnown(ctx)
	if !known {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(withUnhidden(withManagedSnapshot(ctx, stored), name), 10*time.Second)
	defer cancel()
	picker, known, err := s.pickerLaunchersKnown(ctx, machine)
	if err != nil || !known {
		return false, nil
	}
	fits, err := s.assistantLaunchersOf(ctx, machine, picker)
	if err != nil {
		return false, nil
	}
	if _, ok := launcherNamed(fits, name); ok {
		return true, nil
	}
	if l, ok := launcherNamed(picker, name); ok {
		// The terminal agy entry remains discoverable when its Assistant companion is away.
		// Refuse this run without suggesting a different launcher or losing the conversation binding.
		bound := len(previous) > 0 && previous[0] != nil && previous[0].Agent == "agy" &&
			previous[0].MachineID == machine && previous[0].Launcher == name
		if bound && l.AgentType == "agy" && machineSource(l.Source) {
			d, _ := s.device(ctx, machine)
			return true, i18n.Err("assistant-schedule.execution_antigravity_unavailable", i18n.Args{"machine": firstNonEmpty(d.Name, machine)})
		}
		return true, s.mainChatRefusal(ctx, machine, name, "")
	}
	return true, i18n.Err("assistant-models.err_provider_missing")
}

type taskRunModel struct {
	effective ModelBinding
	override  ModelBinding
}

// taskRunSnapshot pairs the task's directory/computer with its model record under the writers' lock order.
func (s *Service) taskRunSnapshot(ctx context.Context, t schedule.Task) (schedule.Task, taskRunModel, error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	saved, ok, err := s.sched.ReadTask(ctx, t.ID)
	if err != nil {
		return t, taskRunModel{}, err
	}
	if ok {
		t = saved
	}
	if t.AgentTarget != nil || t.CreatedBy == taskleader.FollowupCreator {
		return t, taskRunModel{}, nil
	}
	if err := checkTaskExecutionSpace(t); err != nil {
		return t, taskRunModel{}, err
	}
	r, err := s.modelRecord(ctx, "task."+t.ID)
	if err != nil {
		return t, taskRunModel{}, err
	}
	if taskExecutionNeedsOwnChat(t, r.Binding) {
		return t, taskRunModel{}, i18n.Err("assistant-schedule.execution_own_chat")
	}
	b, err := s.resolveModelRecord(ctx, "task."+t.ID, &r)
	return t, taskRunModel{effective: b, override: r.Binding}, err
}

// Only explicit pre-delivery refusals permit starting a replacement conversation.
func taskConversationUnavailable(err error, id string) bool {
	text := err.Error()
	return text == "conversation "+id+" is gone" ||
		text == "task execution context differs from this conversation; start a new conversation" ||
		strings.HasPrefix(text, "config_dir cannot move an existing conversation;")
}

// Use the launcher's own capability metadata when it advertises model-specific thinking levels.
func (s *Service) checkTaskModelCapabilities(ctx context.Context, machine string, b ModelBinding) error {
	// Scheduled conversations run on the Assistant backend, independently of the Agent engine.
	// Its same-named provider can have a different model catalog and thinking vocabulary.
	ctx = withLauncherPurpose(ctx, "assistant")
	launcher := strings.TrimPrefix(b.Provider, "launcher.")
	if b.Model != "" {
		if err := s.pickedModelRefusal(ctx, machine, launcher, b.Model, b.Effort); err != nil {
			return err
		}
	}
	if b.Effort == "" {
		return nil
	}
	list, err := s.askLauncherModels(ctx, machine, launcher, false)
	if err != nil {
		return nil
	} // older catalogs do not advertise these levels; the node still validates its input
	for _, m := range list.Models {
		if b.Model == m.ID || b.Model != "" && (b.Model == m.Resolved || slices.Contains(m.Aliases, b.Model)) || b.Model == "" && m.Default {
			if len(m.Efforts) > 0 && !slices.Contains(m.Efforts, b.Effort) {
				return i18n.Err("assistant-models.err_effort_unsupported")
			}
			break
		}
	}
	return nil
}
