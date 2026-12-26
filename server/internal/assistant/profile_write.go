package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

// putSettings is PUT /api/v1/assistant: what the body sets changes ("-" as main clears it); a launcher is checked
// on the assistant's machine and goes into Model configuration › Main chat too.
func (s *Service) putSettings(w http.ResponseWriter, r *http.Request) {
	if !fullRole(r) {
		apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot change settings"))
		return
	}
	ctx := r.Context()
	var in struct {
		Settings
		ExpectedWorkGuide      *bool           `json:"expected_work_guide"`
		WorkspaceRulesPatch    json.RawMessage `json:"workspace_rules"`
		Permission             json.RawMessage `json:"default_permission_mode"`
		TranscriptionMode      json.RawMessage `json:"meeting_transcription_default"`
		Glossary               json.RawMessage `json:"meeting_glossary"`
		TranscriptionExtension json.RawMessage `json:"meeting_transcription_extension"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	if in.Permission != nil {
		if err := json.Unmarshal(in.Permission, &in.DefaultPermissionMode); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
	}
	if in.Permission != nil && !slices.Contains(proto.PermissionModes, in.DefaultPermissionMode) {
		apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-schedule.bad_permission_mode", i18n.Args{"mode": strconv.Quote(in.DefaultPermissionMode)}))
		return
	}
	if (in.Permission != nil || in.WorkGuide != nil) && !s.explicitSettingsTarget(w, r) {
		return
	}
	if in.TaskWorkspacePreference != "" && !validWorkspacePreference(in.TaskWorkspacePreference) {
		apierr.Write(w, http.StatusBadRequest, errors.New("task_workspace_preference must be prefer-existing or prefer-new"))
		return
	}
	if len(in.WorkspaceRulesPatch) > 0 {
		if !s.explicitSettingsTarget(w, r) {
			return
		}
		if _, err := workspacenaming.Patch(workspacenaming.Rules{}, in.WorkspaceRulesPatch); err != nil {
			namingError(w, err)
			return
		}
	}
	if in.DispatchPolicy != nil && len(in.DispatchPolicy.Rules) > 0 {
		if err := in.DispatchPolicy.validate(true, time.Now().UTC()); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
	}
	if in.StartDefaults != nil && len(in.StartDefaults.Rules) > 0 {
		if err := in.StartDefaults.validate(true, time.Now().UTC()); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		in.StartDefaults.By = "owner" // this route is full credentials only
	}
	if err := in.LaunchPolicy.Validate(time.Now()); err != nil || !idlereap.ValidClosedTodoMinutes(in.ClosedTodoIdleCloseMinutes) {
		apierr.Write(w, http.StatusBadRequest, cmp.Or(err, errors.New("closed_todo_idle_close_minutes must be 0–10080")))
		return
	}
	before := s.settings(ctx)
	machine := before.MachineID
	if in.MachineID != "" {
		if _, ok := s.device(ctx, in.MachineID); !ok {
			apierr.Write(w, http.StatusBadRequest, errors.New("unknown machine"))
			return
		}
		machine = in.MachineID
	}
	if s.isWorkMachine(machine) {
		apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-start.work_machine"))
		return
	}
	if in.Launcher != "" {
		if err := s.checkLauncher(ctx, machine, in.Launcher); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
	}

	if m := in.SupervisionBatchMinutes; m != nil && (*m < 0 || *m > maxSupervisionBatchMinutes) {
		apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-profile.bad_supervision_batch_minutes"))
		return
	}
	if m := in.IdleReleaseMinutes; m != nil && (*m < minIdleReleaseMinutes || *m > maxIdleReleaseMinutes) {
		apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-profile.bad_idle_release_minutes"))
		return
	}
	if g := in.DeliveryGate; g != nil && !slices.Contains(deliveryGates, *g) {
		apierr.Write(w, http.StatusBadRequest, errors.New("delivery_gate must be off, merged or live"))
		return
	}
	if code := s.readMeetingTranscriptionSettings(&in.Settings, in.TranscriptionMode, in.Glossary, in.TranscriptionExtension); code != "" {
		apierr.WriteCode(w, http.StatusBadRequest, code, i18n.Err("assistant-meeting."+code))
		return
	}
	if p := in.ReviewSamplePercent; p != nil && (*p < 0 || *p > 100) {
		apierr.Write(w, http.StatusBadRequest, errors.New("review_sample_percent must be 0–100"))
		return
	}
	if p := in.MainCompactWindow; p != nil && !validMainCompactWindow(*p) {
		apierr.Write(w, http.StatusBadRequest, errors.New("main_compact_window must be 0 or 100000–10000000"))
		return
	}
	if d := in.IdleCloseHours; d != nil && (*d < 0 || *d > maxIdleCloseHours) {
		apierr.Write(w, http.StatusBadRequest, errors.New("idle_close_hours must be 0–8760"))
		return
	}
	if d := in.ArchiveClosedDays; d != nil && (*d < 0 || *d > maxArchiveClosedDays) {
		apierr.Write(w, http.StatusBadRequest, errors.New("archive_closed_days must be 0–3650"))
		return
	}
	if in.Timezone != "" {
		if _, err := time.LoadLocation(in.Timezone); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
	}
	if in.Launcher != "" {
		rec, err := s.modelRecord(ctx, "assistant")
		if err == nil {
			rec.Binding = mergeModel(rec.Binding, ModelBinding{Provider: "launcher." + in.Launcher})
			err = s.saveModel(ctx, "assistant", rec)
		}
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
	}
	if in.Main != "" && in.Main != "-" {
		// The user's from now on, as a main conversation started as one (startMain): no extension keeps its mode.
		if err := s.originMadeMain(ctx, in.Main); err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
	}
	launcher := s.launcherNow(ctx)
	var mainMachine string
	if in.Main != "" && in.Main != "-" && in.Main != before.Main {
		mainMachine = s.confirmedMainMachine(ctx, Settings{Main: in.Main, MachineID: machine})
	} else if (in.MachineID != "" || in.Main != "") && in.Main != "-" {
		mainMachine = s.confirmedMainMachine(ctx, before)
		if mainMachine == "" && before.Main != "" && in.MachineID != "" {
			// Keep the legacy route while its inventory is missing. This is a
			// routing hint only; the node must still attest actual execution.
			mainMachine = before.MachineID
		}
	}
	guideChanged := false
	errGuideChanged := errors.New("work guide setting changed")
	if _, err := s.updateSettings(ctx, func(v *Settings) error {
		if in.WorkGuide != nil && in.ExpectedWorkGuide != nil && *in.ExpectedWorkGuide != v.workGuideOn() {
			return errGuideChanged
		}
		if len(in.WorkspaceRulesPatch) > 0 {
			rules, err := workspacenaming.Patch(v.WorkspaceRules, in.WorkspaceRulesPatch)
			if err != nil {
				return err
			}
			v.WorkspaceRules = rules
		}
		*v = s.effective(ctx, *v) // saved as they are in effect, as the hub saved them
		v.MachineID, v.Launcher = machine, launcher
		if in.Launcher != "" {
			v.Launcher = in.Launcher
		}
		if in.Main == "-" {
			v.Main, v.MainMachineID = "", ""
		} else if in.Main != "" && in.Main != before.Main {
			v.Main, v.MainMachineID = in.Main, mainMachine
		} else if v.Main == before.Main && v.MainMachineID == "" {
			v.MainMachineID = mainMachine
		}
		v.Timezone = zoneWritten(*v, in.Timezone, in.TimezonePicked)
		if in.TimezonePicked != nil {
			v.TimezonePicked = in.TimezonePicked
		}
		if in.Notes != nil {
			v.Notes = in.Notes
		}
		if in.MainTasksQuiet != nil {
			v.MainTasksQuiet = in.MainTasksQuiet
		}
		if in.IdleReleaseMinutes != nil {
			v.IdleReleaseMinutes = in.IdleReleaseMinutes
		}
		if in.TaskWorkspacePreference != "" {
			v.TaskWorkspacePreference = in.TaskWorkspacePreference
		}
		if in.MainBackgroundFolded != nil {
			v.MainBackgroundFolded = in.MainBackgroundFolded
		}
		if in.MainCompactWindow != nil {
			v.MainCompactWindow = in.MainCompactWindow
		}
		if in.WorkGuide != nil {
			guideChanged = v.workGuideOn() != *in.WorkGuide
			v.WorkGuide = in.WorkGuide
		}
		if in.MeetingTranscriptionDefault != nil {
			v.MeetingTranscriptionDefault = in.MeetingTranscriptionDefault
		}
		if in.MeetingGlossary != nil {
			v.MeetingGlossary = in.MeetingGlossary
		}
		if in.MeetingTranscriptionExtension != nil {
			v.MeetingTranscriptionExtension = in.MeetingTranscriptionExtension
			v.MeetingTranscriptionInstall = in.MeetingTranscriptionInstall // readMeetingTranscriptionSettings's, never the body's
		}
		if in.IdleCloseHours != nil {
			v.IdleCloseHours = in.IdleCloseHours
		}
		if in.ArchiveClosedDays != nil {
			v.ArchiveClosedDays = in.ArchiveClosedDays
		}
		v.ClosedTodoIdleCloseMinutes = cmp.Or(in.ClosedTodoIdleCloseMinutes, v.ClosedTodoIdleCloseMinutes)
		v.LaunchPolicy = in.LaunchPolicy.Merge(v.LaunchPolicy) // absent keeps it, empty clears it
		if in.DeliveryGate != nil {
			v.DeliveryGate = in.DeliveryGate
			v.DoneNeedsDelivery = nil
		} else if in.DoneNeedsDelivery != nil {
			v.DoneNeedsDelivery = in.DoneNeedsDelivery
			v.DeliveryGate = nil
		}
		if in.ReviewSamplePercent != nil {
			v.ReviewSamplePercent = in.ReviewSamplePercent
		}
		if in.InterjectBackground != nil {
			v.InterjectBackground = in.InterjectBackground
		}
		if in.ClaudeInteractive != nil {
			v.ClaudeInteractive = in.ClaudeInteractive
		}
		if in.AgentTasks != nil {
			v.AgentTasks = in.AgentTasks
		}
		if in.CloseEndedTerminals != nil {
			v.CloseEndedTerminals = in.CloseEndedTerminals
		}
		if in.InboxSignals != nil {
			v.InboxSignals = in.InboxSignals
		}
		if in.InboxTodoForward != nil {
			v.InboxTodoForward = in.InboxTodoForward
		}
		if in.InboxPost != nil {
			v.InboxPost = in.InboxPost
		}
		if in.SupervisionBatchMinutes != nil {
			v.SupervisionBatchMinutes = in.SupervisionBatchMinutes
		}
		if in.DefaultPermissionMode != "" {
			v.DefaultPermissionMode = in.DefaultPermissionMode
		}
		if in.DispatchPolicy != nil {
			// A non-empty policy was validated above before any other change; empty rules clear it.
			if len(in.DispatchPolicy.Rules) == 0 {
				v.DispatchPolicy = nil
			} else {
				v.DispatchPolicy = in.DispatchPolicy
			}
		}
		if in.StartDefaults != nil { // the same for the start defaults (start_defaults.go)
			if len(in.StartDefaults.Rules) == 0 {
				v.StartDefaults = nil
			} else {
				v.StartDefaults = in.StartDefaults
			}
		}
		return nil
	}); err != nil {
		if errors.Is(err, errGuideChanged) {
			apierr.WriteCode(w, http.StatusConflict, "configuration_conflict", err)
			return
		}
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}
	if guideChanged {
		s.mcpChanges.notify()
	}
	s.settingsChanged(ctx)
	if in.Notes != nil {
		s.refreshInstructions(ctx)
	}
	if in.SupervisionBatchMinutes != nil && supervisionBatchMinutesOf(s.settings(ctx)) != supervisionBatchMinutesOf(before) {
		s.rescheduleSupervision()
	}
	if in.MeetingTranscriptionExtension != nil {
		s.TranscriptionReadinessChanged() // named again: probed again (the answer stands meanwhile)
	}
	if in.Main != "" && in.Main != "-" && in.Main != before.Main {
		s.handOverMainTasks(context.WithoutCancel(ctx), before.Main, in.Main) // its open tasks follow the main conversation (main_handover.go)
	}
	apierr.WriteJSON(w, s.view(ctx, false))
}

// checkLauncher: the assistant runs Claude Code (claude -p), Codex (codex app-server) or an agent runtime that says it
// can (its launcher has assistant: AGENTS/integrations/runtimes.md "Assistant"); anything else would fail every message. One that can't
// be probed now goes.
func (s *Service) checkLauncher(ctx context.Context, machine, launcher string) error {
	if proto.IsExternalLauncher(launcher) {
		return i18n.Err("external-adapter.purpose_unsupported")
	}
	if launcher == "claude" {
		return nil
	}
	if _, ok := s.device(ctx, machine); !ok || s.runtimeAssistantLauncher(ctx, machine, launcher) {
		return nil
	}
	var res struct {
		Detail proto.LauncherDetail `json:"detail"`
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err := s.call(pctx, machine, DeviceLaunchersProbe, map[string]any{"name": launcher}, &res)
	cancel()
	if err == nil && res.Detail.Agent != "" && res.Detail.Agent != "claude" && res.Detail.Agent != "codex" {
		return i18n.Err("assistant-profile.launcher_agent", i18n.Args{"launcher": launcher, "agent": res.Detail.Agent})
	}
	return nil
}

// runtimeAssistantLauncher: launcher is one an agent runtime on machine offers to run the assistant (the node's
// launchers.list says assistant), not a login-shell launcher to probe.
func (s *Service) runtimeAssistantLauncher(ctx context.Context, machine, launcher string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res struct {
		Launchers []proto.Launcher `json:"launchers"`
	}
	if err := s.call(ctx, machine, DeviceLaunchersList, map[string]any{}, &res); err != nil {
		return false
	}
	return slices.ContainsFunc(res.Launchers, func(l proto.Launcher) bool { return l.Name == launcher && l.Assistant })
}

// zoneWritten is the zone a settings write leaves (#1855): one the user picked (`timezone_picked` true) or a device's
// own once the user goes back to following the devices (false); without `timezone_picked` the write is a device syncing
// its zone, as apps did before picking was kept, and it lands only while no zone was picked. An empty zone changes nothing.
func zoneWritten(saved Settings, zone string, picked *bool) string {
	if zone == "" || (picked == nil && saved.TimezonePicked != nil && *saved.TimezonePicked) {
		return saved.Timezone
	}
	return zone
}
