package assistant

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/owner"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

// The assistant's own settings (settings `assistant`): the machine its
// conversations run on, its launcher, the user's time zone, "About me", the main conversation and the ones it replaced,
// and whether tasks from the main conversation are told only there. Only the assistant reads and writes them; hub.json's
// assistant section is their default (the hub's hello). It reports what the hub's own features need of them in every
// snapshot (Profile), and serves GET / PUT /api/v1/assistant, and the memory routes.

// settingsKey is the setting the assistant keeps them in (the hub wrote the same JSON until 2026-11-04).
const settingsKey = "assistant"

// assistantRel is this manager's assistant directory on a machine, relative to its home (node assistant.prepare):
// assistant for the built-in manager, assistant-<id> for another (identity.AssistantDirName), in the state directory. It
// is spelled with the former state directory's name (compat.StateDir), which older nodes join to HOME as it is; a
// current node resolves either spelling to the state directory it runs on (node/assistant_guest.go assistantDirOf,
// #1681), so the spelling never decides where the directory is.
func (s *Service) assistantRel() string {
	return path.Join(compat.StateDir, identity.AssistantDirName(s.id))
}

// Settings are the assistant's settings, as saved.
type Settings struct {
	// WorkspaceRules are used only by explicit backend preparation.
	WorkspaceRules workspacenaming.Rules `json:"workspace_rules,omitempty"`
	MachineID      string                `json:"machine_id"`
	Launcher       string                `json:"launcher"`
	// DefaultPermissionMode applies only to new non-guest conversations without an explicit mode.
	// Empty keeps the runtime's existing default; it never changes an existing conversation.
	DefaultPermissionMode string `json:"default_permission_mode,omitempty"`
	// Timezone is the phone's (IANA name): routines and the snapshot read times in it, and the hub its own.
	Timezone string `json:"timezone,omitempty"`
	// TimezonePicked: the user picked Timezone by hand (#1855); while true, a device's own sync (a `timezone` written
	// without `timezone_picked`) leaves it alone. false: it follows the devices again. nil: never said (every write
	// lands, as before).
	TimezonePicked *bool `json:"timezone_picked,omitempty"`
	// Notes, once edited in the app, replace manager.json's assistant.notes.
	Notes         *string `json:"notes,omitempty"`
	NotesRevision uint64  `json:"notes_revision,omitempty"`
	ReplyLanguage string  `json:"reply_language,omitempty"` // what models answer in (replylang.Choices); "" the interface's
	// Main is the main conversation (the Persona tab opens it): one long-running conversation, the others are side ones.
	Main          string `json:"main,omitempty"`
	MainMachineID string `json:"main_machine_id,omitempty"` // confirmed routing device of Main
	// Former are the main conversations replaced since (newest first, POST /api/v1/assistant/main/new): their machine
	// keeps listing them, archived, however long they are quiet.
	Former []FormerMain `json:"former_main,omitempty"`
	// MainTasksQuiet: tasks the main conversation opens are told only there, not pushed, on the Persona Link summary or in
	// task badges (#1731). nil is on (the default); the view always says what is in effect.
	MainTasksQuiet     *bool `json:"main_tasks_quiet,omitempty"`
	IdleReleaseMinutes *int  `json:"idle_release_minutes,omitempty"` // #12008, idle_compact_settings.go
	// MainBackgroundFolded: the apps fold the main conversation's background rounds (another conversation's message,
	// a scheduled task or follow-up) into one line that opens on request (#4314). nil is on (the default).
	MainBackgroundFolded *bool `json:"main_background_folded,omitempty"`
	// MainCompactWindow: the compaction window, in tokens, the main conversation is held to when its launcher declares a
	// larger one (#7314, main_compact_window.go); nil is 400000, 0 follows the launcher.
	MainCompactWindow *int `json:"main_compact_window,omitempty"`
	// Meeting transcription stays on the device until the user chooses the hub. A nil glossary is empty;
	// a nil or empty extension reference selects the built-in transcription contribution.
	MeetingTranscriptionDefault   *string   `json:"meeting_transcription_default,omitempty"`
	MeetingGlossary               *[]string `json:"meeting_glossary,omitempty"`
	MeetingTranscriptionExtension *string   `json:"meeting_transcription_extension,omitempty"`
	// MeetingTranscriptionInstall pins MeetingTranscriptionExtension to the installation the owner named
	// (transcribers.TranscriptionInstall): set with it on every PUT, never by the apps, never shown. Nil for the
	// built-in contribution (or a choice stored before pins were kept).
	MeetingTranscriptionInstall *string `json:"meeting_transcription_install,omitempty"`
	// DeliveryGate: three-tier delivery gate for PR/Issue tasks (off, merged, live; delivery.go). nil falls back to
	// DoneNeedsDelivery (true -> live, explicit false -> off) and otherwise defaults to merged.
	DeliveryGate *string `json:"delivery_gate,omitempty"`
	// DoneNeedsDelivery: legacy boolean toggle for live delivery gating (true -> live, false -> off; #3306,
	// delivery.go). Kept for backward compatibility alongside DeliveryGate.
	DoneNeedsDelivery *bool `json:"done_needs_delivery,omitempty"`
	// AgentTasks: every agent Persona starts is on a quiet, supervised todo (#3617, agent_tasks.go). nil is off (the
	// default).
	AgentTasks *bool `json:"agent_tasks,omitempty"`
	// CloseEndedTerminals: when an Agent's session ends (its task is done or cancelled, it quit by itself or was told
	// to), its terminal tab is closed too, through the "Archive and close" path (#10355, agent_terminal_close.go).
	// nil is off (the default): the terminal stays, as since #4754.
	CloseEndedTerminals *bool `json:"close_ended_terminals,omitempty"`
	// InboxSignals opts in to direct delivery for linked GitHub discussions.
	InboxSignals *bool `json:"inbox_signals,omitempty"`
	// InboxTodoForward: deterministically forward PR/Issue Inbox items to the bound open to-do's Agent without LLM
	// calls (#12492, assistant/inboxconsumers bound_todo). nil is off (the default): zero automatic forwards until opted in.
	InboxTodoForward *bool `json:"inbox_todo_forward,omitempty"`
	// InboxPost: the assistant may put a conversation into the Inbox (a task's "put it in the Inbox when done",
	// inbox_post.go). nil is on: a row only comes from a task the user set. The Inbox Sources page's switch for it.
	InboxPost *bool `json:"inbox_post,omitempty"`
	// IdleCloseHours: an agent Persona started that has been idle this many hours with nothing going on is closed
	// (tasks_idle.go); 0 turns it off, nil is 12 (the default).
	IdleCloseHours *int `json:"idle_close_hours,omitempty"`
	// ArchiveClosedDays: a closed session idle this many days, on no to-do or only on done ones, is archived by itself
	// (agent_archive_auto.go, #3618); 0 turns it off, nil is 3 (the default).
	ArchiveClosedDays *int `json:"archive_closed_days,omitempty"`
	// ClosedTodoIdleCloseMinutes: minutes the Agent of a closed to-do stays still before its process stops (tasks_close.go,
	// idlereap.ClosedTodoPolicy); nil keeps 3 for to-dos opened from a conversation, 0 turns it off.
	ClosedTodoIdleCloseMinutes *int `json:"closed_todo_idle_close_minutes,omitempty"`
	// LaunchPolicy: a temporary default tier or model and per-computer scopes for dispatched tasks (launchpolicy).
	LaunchPolicy *launchpolicy.Rules `json:"launch_policy,omitempty"`
	// ReviewSamplePercent: the share (0–100) of the finished supervised tasks that passed the judge's own check whose
	// review still goes to the main conversation (#3128, supervise_sample.go); the rest the judge closes. nil is 100:
	// every finished task waits for task_review, as before.
	ReviewSamplePercent *int `json:"review_sample_percent,omitempty"`
	// DispatchPolicy is the optional organization policy restricting which conversation classes may hand out work or
	// relay to the main or a leader conversation (dispatch_policy.go). nil or expired: every conversation behaves as
	// without it.
	DispatchPolicy *DispatchPolicy `json:"dispatch_policy,omitempty"`
	// StartDefaults is the optional policy of what task Agents start with beyond what their caller named, by the kind
	// of work (start_defaults.go). nil or expired: every task starts as without it.
	StartDefaults *StartDefaultsPolicy `json:"start_defaults,omitempty"`
	// BriefingWaits tunes only the deterministic wait rows in morning/evening facts. Nil uses the supervision
	// thresholds documented by briefingWaitsOf; changes go through persona_settings' ordinary owner approval.
	BriefingWaits *BriefingWaits `json:"briefing_waits,omitempty"`
	// InterjectBackground: a message the user sends while a Claude conversation is still answering moves what runs in
	// the foreground (Bash commands, subagents) to the background, so the message is taken up at once instead of after
	// them (Claude Code 2.1.139 or later, node/assistant_interject.go). nil is off (the default). A round the
	// user did not start is moved to the background by their message either way (owner_preempt.go).
	InterjectBackground *bool `json:"interject_background,omitempty"`
	// ClaudeInteractive: a Claude assistant conversation runs in interactive Claude Code instead of `claude -p`
	// (#10058, node/assistant_tui.go). nil is off (the default). Observed, not documented by Anthropic: a Claude
	// subscription's 5-hour window lasts longer in interactive use; driving the interactive program from Persona may also
	// be read as a different kind of use than it is, so it is the owner's opt-in.
	ClaudeInteractive *bool `json:"claude_interactive,omitempty"`
	// LoadAllTools: every Persona tool of an assistant conversation is loaded up front, as before #7317. nil is off
	// (the default): only the frequently used ones are, the rest wait behind ToolSearch (tool_loading.go).
	LoadAllTools *bool `json:"load_all_tools,omitempty"`
	// SupervisionBatchMinutes independently batches routine supervision per final recipient, anchored at its first
	// routine signal. Nil or 0 preserves the legacy shared gather and spacing. Immediate signals bypass the batch.
	SupervisionBatchMinutes *int `json:"supervision_batch_minutes,omitempty"`
}

// FormerMain is a main conversation that was replaced, and until when it was the main one.
type FormerMain struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	Until     time.Time `json:"until"`
}

type profileStore struct{ Store }

func (p profileStore) Read(ctx context.Context, v *Settings) error {
	_, err := p.Setting(ctx, settingsKey, v)
	return err
}

func (p profileStore) Save(ctx context.Context, v Settings) error {
	return p.PutSetting(ctx, settingsKey, v)
}

func (s *Service) profileStore() settings.PreferenceStore[Settings] {
	if st := s.store(); st != nil {
		return profileStore{st}
	}
	return nil
}

func (s *Service) savedSettings(ctx context.Context) (Settings, bool) {
	return s.settingsTool.SavedPreferences(ctx)
}

func (s *Service) updateSettings(ctx context.Context, fn func(*Settings) error) (Settings, error) {
	return s.settingsTool.UpdatePreferences(ctx, func(v *Settings) error {
		before, revision := s.notesFor(ctx, *v), v.NotesRevision
		if err := fn(v); err != nil {
			return err
		}
		v.NotesRevision = revision
		if assistantwire.NormalizeNotes(s.notesFor(ctx, *v)) != assistantwire.NormalizeNotes(before) {
			v.NotesRevision++
		}
		return nil
	})
}

// settings are the settings in effect, what the rest of the package reads (the main conversation, the machine, the time
// zone; isMain and mainTasksQuiet for short): the machine one the hub has (else the hub's default), the launcher the
// assistant's own (else hub.json's, else claude; Model configuration › Main chat goes over it: launcherNow). A read that fails once
// they were read serves those (settingsLastGood): the zero value would say there is no main conversation, which
// would let it be archived and title it by its first message for that moment.
func (s *Service) settings(ctx context.Context) Settings {
	v, _ := s.settingsLastGood(ctx)
	return s.effective(ctx, v)
}

func (s *Service) effective(ctx context.Context, v Settings) Settings {
	def := s.hello(ctx).Assistant
	if v.MachineID == "" || !slices.Contains(def.Machines, v.MachineID) {
		v.MachineID = def.MachineID
	}
	if s.isWorkMachine(v.MachineID) {
		v.MachineID = def.MachineID
		if s.isWorkMachine(v.MachineID) {
			v.MachineID = ""
		}
	}
	if v.Launcher == "" {
		v.Launcher = def.Launcher
	}
	if v.Launcher == "" {
		v.Launcher = s.defaultLauncherOn(ctx, v.MachineID)
	}
	if def.SupervisionBatchMinutes != nil {
		v.SupervisionBatchMinutes = def.SupervisionBatchMinutes
	}
	return v
}

// hasLauncherSnapshot reports whether machineID already has a recorded launcher scan (or a finished scan attempt).
func (s *Service) hasLauncherSnapshot(ctx context.Context, machineID string) bool {
	if machineID == "" {
		return false
	}
	snapshot, _ := s.zshrcLaunchersLastSeen(ctx)
	for _, m := range snapshot {
		if m.MachineID == machineID {
			return m.Launchers != nil || m.Sync.State != ""
		}
	}
	return false
}

// defaultLauncherOn resolves the default assistant launcher for machineID from the local CLIs actually installed there.
// No node RPC is made here: it reads the cached/persisted launcher snapshot and hub.json machine launchers only.
// Persona-managed providers are intentionally excluded because assigning them is an explicit opt-in.
// When a machine has been scanned and has no assistant-capable CLI, "" is returned rather than assuming claude.
func (s *Service) defaultLauncherOn(ctx context.Context, machineID string) string {
	if machineID == "" {
		return s.defaultAgentLauncher(ctx)
	}
	snapshot, hasSnapshot := s.zshrcLaunchersLastSeen(ctx)
	var seen []proto.Launcher
	scanned := false
	for _, m := range snapshot {
		if m.MachineID == machineID {
			seen = m.Launchers
			scanned = hasSnapshot && m.Launchers != nil
			break
		}
	}
	picker := s.pickerLaunchersSeen(ctx, machineID, seen, false)
	stored := s.storedLaunchers(ctx)
	p := ModelPurpose{ID: "assistant", CategoryID: "assistant", Kind: "launcher", MachineID: machineID}
	first := ""
	for _, l := range picker {
		if l.Name == "" || proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource || compat.Source(l.Source) == "persona" {
			continue
		}
		if !s.modelLauncherCompatible(p, l, stored) {
			continue
		}
		if l.Name == "claude" {
			return "claude"
		}
		if first == "" {
			first = l.Name
		}
	}
	if first != "" {
		return first
	}
	if scanned {
		return ""
	}
	// Before the first launcher scan arrives, fall back to claude only when a machine is present and has not been
	// scanned yet so callers without a launcher catalog keep working until discovery completes.
	return "claude"
}

// defaultAgentLauncher resolves a fallback default launcher for machine-independent purposes (such as agent.new) when
// no assistant machine is configured.
func (s *Service) defaultAgentLauncher(ctx context.Context) string {
	for _, d := range s.devices(ctx) {
		if d.ID == "" {
			continue
		}
		if l := s.defaultLauncherOn(ctx, d.ID); l != "" {
			return l
		}
	}
	return ""
}

// notes is what the assistant knows about the user: edited in the app, else manager.json's assistant.notes.
func (s *Service) notes(ctx context.Context) string {
	return s.notesFor(ctx, s.settings(ctx))
}

func (s *Service) notesFor(ctx context.Context, v Settings) string {
	if n := v.Notes; n != nil {
		return strings.TrimSpace(*n)
	}
	return strings.TrimSpace(s.hello(ctx).OwnerNotes)
}

func quietOn(v *bool) bool { return v == nil || *v }

// mainTasksQuiet: a task opened from the main conversation now is quiet (main_tasks_quiet, on by default).
func (s *Service) mainTasksQuiet(ctx context.Context) bool {
	return quietOn(s.settings(ctx).MainTasksQuiet)
}

// interjectBackground: a message sent while a conversation answers moves its foreground work to the background
// (interject_background, off by default). The owner's message to a round they did not start does so whatever this says
// (owner_preempt.go).
// claudeInteractive: Claude assistant conversations run in interactive Claude Code (claude_interactive, off by default).
func (s *Service) claudeInteractive(ctx context.Context) bool {
	v := s.settings(ctx).ClaudeInteractive
	return v != nil && *v
}

func (s *Service) interjectBackground(ctx context.Context) bool {
	v := s.settings(ctx).InterjectBackground
	return v != nil && *v
}

// settingsLastGood is savedSettings, except that a transient read failure serves the settings read last when there
// are any.
func (s *Service) settingsLastGood(ctx context.Context) (Settings, bool) {
	return s.settingsTool.LastGoodPreferences(ctx)
}

// mainBackgroundFolded: the apps fold the main conversation's background rounds (main_background_folded, on by default).
func (s *Service) mainBackgroundFolded(ctx context.Context) bool {
	return quietOn(s.settings(ctx).MainBackgroundFolded)
}

// launcherNow is the launcher new conversations start with: Model configuration › Main chat's, else the assistant's own.
func (s *Service) launcherNow(ctx context.Context) string {
	if name, ok := s.configuredAssistantLauncher(ctx); ok {
		return name
	}
	return s.settings(ctx).Launcher
}

func (s *Service) configuredAssistantLauncher(ctx context.Context) (string, bool) {
	rec, err := s.modelRecord(ctx, "assistant")
	return strings.TrimPrefix(rec.Binding.Provider, "launcher."), err == nil && rec.Binding.Provider != ""
}

// mainLauncherNow resolves the main-only binding without changing new-chat defaults.
// An unreadable main override must not become permission to probe another launcher.
func (s *Service) mainLauncherNow(ctx context.Context) string {
	binding, err := s.resolveModel(ctx, purposeMain)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(binding.Provider, "launcher.")
}

// profile is what the hub's features need of the settings (Snapshot.Profile); tasks are the scheduled tasks and todos
// the open todos' agents as reported (either nil: unreadable, and Keep is left out, so the nodes keep what they list).
// nil when the settings could not be read.
func (s *Service) profile(ctx context.Context, tasks []TaskView, todos *TodoReport) *Profile {
	saved, ok := s.savedSettings(ctx)
	if !ok {
		return nil
	}
	v := s.effective(ctx, saved)
	p := &Profile{MachineID: v.MachineID, Main: v.Main, MainMachineID: v.MainMachineID, Launcher: v.Launcher, Timezone: v.Timezone,
		ExtensionOwners: s.extensionOwners(ctx)}
	if tasks != nil && todos != nil {
		p.Keep = keptSessions(v, tasks, todos.Links, s.spaceKeep(ctx, v))
	}
	return p
}

// keptSessions are the conversations their machines list however long they have been quiet: the main conversation,
// the main ones it replaced, scheduled tasks' own, the agents of open todos and those listed
// for their spaces to be told (convs, spaceKeep: the task leaders' agents of open tasks, and a batch at a time of the
// conversations to-dos name that were never noted). Otherwise a busy machine's 80 newest transcripts crowd them out of
// the list and the Persona tab has no main chat (2026-11-01: the main one, quiet for two days, was gone), a weekly
// task's conversation drops out in between, with the app's link to it and the check that its last run still goes, an
// open task whose agent finished and exited shows "Starting Agent" for ever: its todo names a session the list no
// longer has (#4510), and the space of a to-do's conversation quiet since before the manager noted
// spaces could never be told (conversation_space_backfill.go, #10941). Keeping a row listed does not keep its transcript file.
func keptSessions(v Settings, tasks []TaskView, links []TodoLink, convs []SessionRef) []SessionRef {
	out := []SessionRef{}
	add := func(machine, id string) {
		if machine != "" && id != "" && !slices.Contains(out, SessionRef{MachineID: machine, SessionID: id}) {
			out = append(out, SessionRef{MachineID: machine, SessionID: id})
		}
	}
	add(v.mainRouteMachine(), v.Main)
	for _, f := range v.Former { // archived, still to be found
		add(f.MachineID, f.SessionID)
	}
	for _, t := range tasks {
		add(t.RunMachineID, t.RunSessionID)
		if t.AgentTarget != nil && t.AgentTarget.SessionID != "" {
			add(t.AgentTarget.MachineID, t.AgentTarget.SessionID)
		}
	}
	for _, l := range links {
		add(l.MachineID, l.SessionID)
	}
	for _, c := range convs {
		add(c.MachineID, c.SessionID)
	}
	return out
}

// settingsChanged: the hub learns them (the snapshot's profile) and the next message reads the time in the new zone.
func (s *Service) settingsChanged(ctx context.Context) {
	s.transcriptionSettingsChanged(ctx) // only another contribution chosen drops the readiness answer
	s.ProfileChanged(ctx)
	s.publish(ctx)
}

// ---- GET / PUT /api/v1/assistant, the memory ----

// assistantCwd is this manager's assistant directory on d, or "" while d has not reported its home.
func (s *Service) assistantCwd(d Device) string {
	return stateDirOn(d.Home, d.DataDir, identity.AssistantDirName(s.id))
}

// stateDirOn is the directory name in a machine's state directory: its data directory when it reported one (a custom
// PERSONA_HOME), else ~/.persona; "" while it has not reported its home.
func stateDirOn(home, dataDir, name string) string {
	if home == "" {
		return ""
	}
	if dataDir != "" {
		return path.Join(dataDir, name)
	}
	return path.Join(home, ".persona", name)
}

type assistantView struct {
	WorkspaceNamingVersion  string                `json:"workspace_naming_version"`
	EffectiveWorkspaceRules workspacenaming.Rules `json:"effective_workspace_rules"`
	Settings
	// Owner is who the assistant serves (assistant/owner); an extension is not told.
	Owner *assistantwire.Owner `json:"owner,omitempty"`
	// AssistantName is the assistant's name of its own (Hello.AssistantName), absent while it has none.
	AssistantName          string             `json:"assistant_name,omitempty"`
	Manager                string             `json:"manager"`
	PermissionDefaults     permissionDefaults `json:"permission_defaults"`
	Cwd                    string             `json:"cwd"`
	Conversations          []proto.Session    `json:"conversations"`
	NotesEffective         string             `json:"notes_effective"`  // what the assistant is told about the user
	MainTasksQuiet         bool               `json:"main_tasks_quiet"` // in effect (the setting's own is left out while unset)
	IdleAutoCompact        bool               `json:"idle_auto_compact"`
	IdleAutoCompactMinutes int                `json:"idle_auto_compact_minutes"`
	IdleAutoCompactTokens  int                `json:"idle_auto_compact_tokens"`
	// Older web clients can still read the retired settings as off.
	CacheKeepalive        bool `json:"cache_keepalive"`
	CacheKeepaliveMinutes int  `json:"cache_keepalive_minutes"`
	CacheKeepaliveMax     int  `json:"cache_keepalive_max"`
	IdleReleaseMinutes    int  `json:"idle_release_minutes"`
	// DeliveryGate and DoneNeedsDelivery are in effect, like MainTasksQuiet.
	DeliveryGate      string `json:"delivery_gate"`
	DoneNeedsDelivery bool   `json:"done_needs_delivery"`
	// MainBackgroundFolded is in effect, like MainTasksQuiet.
	MainBackgroundFolded          bool     `json:"main_background_folded"`
	WorkGuide                     bool     `json:"work_guide"`
	MeetingTranscriptionDefault   string   `json:"meeting_transcription_default"`
	MeetingGlossary               []string `json:"meeting_glossary"`
	MeetingTranscriptionExtension string   `json:"meeting_transcription_extension"`
	MeetingTranscriptionReady     bool     `json:"meeting_transcription_ready"`
	// IdleCloseHours is in effect (0: off).
	IdleCloseHours int `json:"idle_close_hours"`
	// ArchiveClosedDays is in effect (0: off).
	ArchiveClosedDays int `json:"archive_closed_days"`
	// ReviewSamplePercent is in effect (100: every finished task waits for task_review).
	ReviewSamplePercent int `json:"review_sample_percent"`
	// InterjectBackground is in effect, like DoneNeedsDelivery.
	InterjectBackground bool `json:"interject_background"`
	// ClaudeInteractive is in effect, like DoneNeedsDelivery.
	ClaudeInteractive bool `json:"claude_interactive"`
	// AgentTasks is in effect, like DoneNeedsDelivery.
	AgentTasks bool `json:"agent_tasks"`
	// CloseEndedTerminals is in effect, like DoneNeedsDelivery.
	CloseEndedTerminals bool `json:"close_ended_terminals"`
	// InboxSignals is in effect, like DoneNeedsDelivery.
	InboxSignals bool `json:"inbox_signals"`
	// InboxTodoForward is in effect, like InboxSignals (#12492).
	InboxTodoForward        bool `json:"inbox_todo_forward"`
	SupervisionBatchMinutes int  `json:"supervision_batch_minutes"`
}

// view is GET /api/v1/assistant; withArchived lists archived conversations too (flagged `archived`). It lists the
// assistant's own conversations; a space (space "health") lists that space's instead, with
// that space's directory as Cwd.
func (s *Service) view(ctx context.Context, withArchived bool, space ...string) assistantView {
	sp := ""
	if len(space) > 0 {
		sp = space[0]
	}
	v := s.settings(ctx)
	v.MeetingTranscriptionInstall = nil // the hub's own, never shown
	if sp == "" {
		v.MainMachineID = s.confirmedMainMachine(ctx, v)
	}
	if name, ok := s.configuredAssistantLauncher(ctx); ok {
		v.Launcher = name
	}
	effectiveRules, _ := workspacenaming.Effective(v.WorkspaceRules, workspacenaming.Rules{})
	out := assistantView{WorkspaceNamingVersion: workspacenaming.Version, EffectiveWorkspaceRules: effectiveRules, Settings: v, Manager: s.managerIdentity(), PermissionDefaults: s.permissionDefaults(), Conversations: []proto.Session{}, NotesEffective: s.notesFor(ctx, v), MainTasksQuiet: quietOn(v.MainTasksQuiet),
		IdleReleaseMinutes:          v.idleReleaseMinutes(),
		MeetingTranscriptionDefault: meetingTranscriptionDefaultOf(v), MeetingGlossary: meetingGlossaryOf(v),
		MeetingTranscriptionExtension: meetingTranscriptionExtensionOf(v), MeetingTranscriptionReady: s.transcriptionReadyNow(),
		MainBackgroundFolded: quietOn(v.MainBackgroundFolded),
		DeliveryGate:         deliveryGateOf(v),
		DoneNeedsDelivery:    deliveryGateOf(v) == deliveryGateLive, IdleCloseHours: int(v.idleCloseAfter() / time.Hour),
		ArchiveClosedDays:       int(v.archiveClosedAfter() / (24 * time.Hour)),
		ReviewSamplePercent:     v.reviewSamplePercent(),
		InterjectBackground:     v.InterjectBackground != nil && *v.InterjectBackground,
		ClaudeInteractive:       v.ClaudeInteractive != nil && *v.ClaudeInteractive,
		AgentTasks:              v.AgentTasks != nil && *v.AgentTasks,
		CloseEndedTerminals:     v.CloseEndedTerminals != nil && *v.CloseEndedTerminals,
		InboxSignals:            v.InboxSignals != nil && *v.InboxSignals,
		InboxTodoForward:        v.InboxTodoForward != nil && *v.InboxTodoForward,
		SupervisionBatchMinutes: supervisionBatchMinutesOf(v)}
	out.AssistantName = s.hello(ctx).AssistantName
	if o, err := s.owner.Now(ctx); err == nil {
		out.Owner = &o
	} else {
		s.logf("assistant: owner: %v", err)
	}
	if d, ok := s.device(ctx, v.MachineID); ok {
		out.Cwd = s.spaceCwd(ctx, d, sp)
		var list []proto.Session
		if s.fleetOn() {
			// Select the headless conversations before copying, decorating or serializing the inventory: coding
			// sessions can outnumber them by thousands.
			if m, found := s.fleetMachine(d.ID); found {
				list = s.decorateInventory(m.ID, s.assistantSessions(m), false)
			}
		} else {
			list, _ = s.sessions(ctx, d.ID)
		}
		for _, c := range list {
			// A shared chat's conversation is not listed: its place is the chat.
			if c.Assistant && !c.IsDeleted() && spaceOf(c) == sp && (withArchived || !c.Archived) && !s.isRoomConversation(ctx, c.SessionID) {
				out.Conversations = append(out.Conversations, c)
			}
		}
	}
	if sp == "" && v.MainMachineID != "" && v.MainMachineID != v.MachineID {
		if c, ok := s.session(ctx, v.MainMachineID, v.Main); ok && c.Assistant && spaceOf(c) == "" {
			out.Conversations = append(out.Conversations, c)
		}
	}
	return out
}

func (s *Service) profileRoutes() {
	s.handle("GET /api/v1/assistant", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("view") == "main-runtime" {
			apierr.WriteJSON(w, s.mainExecution(r.Context()))
			return
		}
		archived := r.URL.Query().Get("archived")
		space := r.URL.Query().Get("space")
		if !s.trackKnown(r.Context(), space) {
			apierr.Write(w, http.StatusBadRequest, fmt.Errorf("space %q: not a registered space", space))
			return
		}
		out := s.view(r.Context(), archived == "1" || archived == "true", space)
		if r.Header.Get(RoleHeader) == roleExtension {
			out.StartDefaults, out.LaunchPolicy = nil, nil // read with full credentials (start defaults: their own scope), not assistant.ask
			out.Owner = nil                                // the owner's name and photo are not an extension's
			out.Conversations = extensionConversations(out.Conversations)
		}
		apierr.WriteJSON(w, out)
	})
	s.handle("PUT /api/v1/assistant", s.putSettings)
}

// newOwnerDomain keeps the owner's name and photo (assistant/owner).
func (s *Service) newOwnerDomain() *owner.Domain {
	return owner.New(owner.Dependencies{Store: storeOf[owner.Store](s), Handle: s.handle, Full: fullRole,
		Configured: func(ctx context.Context) string { return strings.TrimSpace(s.hello(ctx).Owner) },
		Event: func(ctx context.Context, ev map[string]any) {
			s.event(ctx, ev)
			s.rulesChanged() // a new name goes into the standing rules at once
		}})
}

// ownerName is what the owner is called: the name saved in the app, else manager.json's assistant.owner.
func (s *Service) ownerName(ctx context.Context) string {
	o, err := s.owner.Now(ctx)
	if err != nil {
		s.logf("assistant: owner: %v", err)
		return strings.TrimSpace(s.hello(ctx).Owner)
	}
	return o.Name
}

// memory runs one memory operation (node/memory.go) on the assistant's machine.
func (s *Service) memory(ctx context.Context, op map[string]any, out any) error {
	d, ok := s.device(ctx, s.settings(ctx).MachineID)
	if !ok {
		return errNoAssistantMachine
	}
	space, _ := op["space"].(string)
	delete(op, "space")
	if !s.trackKnown(ctx, space) {
		return badRequest(fmt.Errorf("space %q: not a registered space", space))
	}
	cwd := s.spaceCwd(ctx, d, space) // a space keeps a memory of its own
	if cwd == "" {
		return errMemoryMachineOffline
	}
	op["cwd"] = cwd
	return s.call(ctx, d.ID, DeviceAssistantMemory, op, out)
}
