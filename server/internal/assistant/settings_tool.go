package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/peera2a"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/settingslist"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// persona_settings: Persona changes its own settings for the user (the
// "Control Persona itself" row). The assistant's own ("About me", its launcher, "notify tasks the main chat starts only
// in the main chat") are its to read and change; the hub's (the inbox's rules, the blocked Claude config directories,
// mail accounts…) are the hub's settings app's (app.tool persona_settings). Reads are free; non-secret changes apply
// immediately and return before → after, while changes that require the user to type a secret on a card (such as
// adding a mail account) still wait for that card.

// ownSetting is one of the assistant's own settings persona_settings offers.
type ownSetting struct {
	Setting
	get func(ctx context.Context) (string, error)
	set func(ctx context.Context, v json.RawMessage) (*ownChange, error)
	// cardTitle localizes a dynamic setting's title (a model group's); static keys use settingTitles instead.
	cardTitle func(l i18n.Lang) string
	// change is a setting's other actions (for example, a list's add and remove), in place of set.
	change func(ctx context.Context, action string, v json.RawMessage) (*ownChange, error)
	// noCurrent: list leaves the value out (reading it costs a call to another computer); get still reads it.
	noCurrent bool
	meta      settings.Meta // what describe says beyond the definition, and the read a revert_token takes back
}

// ownChange is a change waiting for the phone: what the card says and how it is made (none: nothing to change).
type ownChange struct {
	summary  string                   // for the assistant: the change made nothing to do
	cardText func(l i18n.Lang) string // what the card says, in the user's language
	apply    func(ctx context.Context) (string, error)
	// applyChecksProposal marks an apply that re-reads current state and
	// atomically checks the exact card revision itself. Rebuilding such an
	// operation would move its revision baseline forward and hide a conflict.
	applyChecksProposal bool
}

// card is what the approval card says in l.
func (c *ownChange) card(l i18n.Lang) string {
	if c.cardText != nil {
		return c.cardText(l)
	}
	return c.summary
}

func (s *Service) ownSettings() []ownSetting {
	getSet := []string{"get", "set"}
	out := []ownSetting{
		s.hiddenDirSetting(),
		{Setting: Setting{Key: standingAuthorizationsKey, Title: "Standing authorizations", Actions: getSet,
			About: "user-confirmed actions for one computer and absolute directory tree; only the main conversation may set them, and changes apply immediately with before → after",
			Value: "{revision, authorizations: [{id?, machine_id, directory, actions, conditions, quote, source, reversible}]}; get first; retain existing entries unchanged or remove them; omit id for new grants; granted_at is set by the server"},
			get: s.getStandingAuthorizations, set: s.setStandingAuthorizations},
		{Setting: Setting{Key: "assistant.notes", Title: "About me", Actions: getSet,
			About: "who the user is and how they like to be answered (Settings › Assistant › About me), Markdown that every request of the assistant carries: keep it short. A lasting rule goes to knowledge_create or knowledge_patch with rule, a direction for one goal to its to-do",
			Value: "a string (Markdown; the whole text)"},
			get: func(ctx context.Context) (string, error) { return orNone(s.notes(ctx)), nil },
			set: s.setNotes},
		{Setting: Setting{Key: "assistant.main_tasks_quiet", Title: "Keep main chat task notifications in the main chat", Actions: getSet,
			About: "on (the default): tasks the main conversation opens (task_plan) send no pushes, stay off the Persona Link summary and " +
				"task badges, and the main conversation is told when one is done, waits for the user or fails instead; off: they notify like any agent. " +
				"Applies to tasks opened from now on",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.mainTasksQuiet(ctx)), nil },
			set: s.setMainTasksQuiet},
		{Setting: Setting{Key: "assistant.idle_release_minutes", Title: "Main chat stays loaded when idle", Actions: getSet,
			About: "how long the main chat's process stays loaded after its last activity before it is let go (it resumes on the " +
				"next message); 20 minutes by default. Applies from the main chat's next message",
			Value: "a whole number of minutes from 5 to 55"},
			get: func(ctx context.Context) (string, error) {
				return fmt.Sprint(s.settings(ctx).idleReleaseMinutes()), nil
			},
			set: s.setIdleReleaseMinutes},
		{Setting: Setting{Key: "assistant.task_workspace_preference", Title: "Task workspace preference", Actions: getSet,
			About: "prefer-existing (default): reuse the task directory if free; prefer-new: isolate writable Git tasks. Busy directories default to new; explicit task workspace wins. Paths come from the machine engine",
			Value: "prefer-existing or prefer-new"},
			get: func(ctx context.Context) (string, error) { return s.settings(ctx).taskWorkspacePreference(), nil },
			set: s.setTaskWorkspacePreference},
		{Setting: Setting{Key: "assistant.main_background_folded", Title: "Fold background rounds", Actions: getSet,
			About: "on (the default): in the apps, a main-conversation round the user did not start (another conversation's " +
				"agent_send / conversation_new message, a scheduled task or follow-up) is one line that opens on request, and " +
				"a scheduled task's prompt is not shown; rounds with native questions or verdict cards stay shown. Off: every round is shown in full. Display only: what runs is unchanged",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.mainBackgroundFolded(ctx)), nil },
			set: s.setMainBackgroundFolded},
		{Setting: Setting{Key: "assistant.main_compact_window", Title: "Main chat compaction window", Actions: getSet,
			About: "400000 (the default): the main conversation is compacted at about this many tokens (and sent /compact when " +
				"idle at 75% of it) instead of its model's whole window, when it runs on a launcher Persona manages that declares " +
				"a larger one; fewer tokens re-read every turn and rewritten after a long pause, while early details stay in the " +
				"task ledger and the old conversation. 0: the launcher's window, as for every other conversation and Agent. " +
				"Applies from the main conversation's next message while it is idle",
			Value: "0, or a whole number of tokens, 100000–10000000"},
			get: func(ctx context.Context) (string, error) {
				return fmt.Sprint(mainCompactWindowOf(s.settings(ctx))), nil
			},
			set: s.setMainCompactWindow},
		{Setting: Setting{Key: "assistant.meeting_transcription_default", Title: "Meeting transcription", Actions: getSet,
			About: prompts.RenderMeetingTranscriptionSetting(), Value: "device or hub"},
			get: s.getMeetingTranscriptionDefault, set: s.setMeetingTranscriptionDefault},
		{Setting: Setting{Key: "assistant.delivery_gate", Title: "PR/Issue task closeout gate", Actions: getSet,
			About: "merged (the default): linked issues are checked for closure when reviewing writable work. " +
				"off: close on done_when without an issue gate. live: also require delivery evidence for the done judgment and fail closed if linked issues cannot be checked. " +
				"Applies from the next judgment or review",
			Value: "off, merged or live"},
			get: func(ctx context.Context) (string, error) { return s.deliveryGate(ctx), nil },
			set: s.setDeliveryGate},
		{Setting: Setting{Key: "assistant.review_sample_percent", Title: "Share of finished tasks to spot-check", Actions: getSet,
			About: "100 (the default): the done judge adds no per-criterion check. Below 100 it also checks each done_when criterion " +
				"and the delivery as evidence for review. Passing, failing, sampled and unsampled work all stay open as delivered, " +
				"awaiting their supervisor's task_review; the judge never accepts or closes a task. Applies from the next judgment on",
			Value: "a whole number, 0–100"},
			get: func(ctx context.Context) (string, error) {
				return fmt.Sprint(s.settings(ctx).reviewSamplePercent()), nil
			},
			set: s.setReviewSamplePercent},
		{Setting: Setting{Key: "assistant.briefing_waits", Title: "Briefing wait rows", Actions: getSet,
			About: "thresholds for the deterministic per-direction wait rows in morning/evening facts. Defaults come from the existing " +
				"supervision floors: stalled_minutes=20 (superviseStallMin), silent_minutes=120 (superviseSilentMin), " +
				"orphan_minutes=10 (orphanOfflineAfter), card_minutes=3 (superviseNeedsAfter); max_rows=15 bounds only non-owner " +
				"rows per direction, and every owner-wait row is kept. These values do not change supervision notifications",
			Value: "the whole object {stalled_minutes, silent_minutes, orphan_minutes, card_minutes, max_rows}; minutes 1–10080, max_rows 1–100; null restores the defaults"},
			get: s.getBriefingWaits,
			set: s.setBriefingWaits},
		{Setting: Setting{Key: "assistant.interject_background", Title: "Move running work to the background when I interject", Actions: getSet,
			About: "off (the default): a message the user sends while a Claude conversation is still answering waits until the command " +
				"or subagent running in the foreground ends; on: that work moves to the background (it goes on and reports when done) " +
				"and the message is answered at once. " +
				"Either way, a message the user sends into a round they did not start (supervision, a scheduled task or follow-up, another " +
				"conversation's message, a task's notice) moves that round's work to the background. " +
				"Needs Claude Code 2.1.139 or later on the conversation's computer; applies from the next message",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.interjectBackground(ctx)), nil },
			set: s.setInterjectBackground},
		{Setting: Setting{Key: "assistant.claude_interactive", Title: "Run Claude chats in interactive Claude Code", Actions: getSet,
			About: "off (the default): Claude assistant conversations run Claude Code in print mode (claude -p), as always. on: they run " +
				"the real interactive Claude Code in a private terminal on their computer instead, with the same instructions, tools, " +
				"permission mode and settings. Why: people report that on a Claude subscription print mode uses the 5-hour limit faster " +
				"than interactive use (Anthropic does not document this). Risk: Persona then drives a program made for a person, which " +
				"Anthropic may treat as a different kind of use than it is; an account restriction is possible. Changes: replies show " +
				"a block at a time instead of word by word; images reach Claude as files it reads; cancelling a queued message or Send " +
				"now is not available. Needs tmux on that computer; when the interactive start fails the conversation runs in print mode " +
				"and says why (Settings › Assistant › Runs on), trying again 10 minutes later. Applies to each conversation's next " +
				"start; a running idle one restarts with its next message",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.claudeInteractive(ctx)), nil },
			set: s.setClaudeInteractive},
		{Setting: Setting{Key: "assistant.load_all_tools", Title: "Load every Persona tool up front", Actions: getSet,
			About: prompts.RenderLoadAllToolsSetting(), Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.loadAllTools(ctx)), nil },
			set: s.setLoadAllTools},
		{Setting: Setting{Key: "assistant.agent_tasks", Title: "Every Agent Persona starts is a supervised task", Actions: getSet,
			About: "off (the default): assistant-dispatched task_plan and agent_send task work is still supervised by its planning lead or main. " +
				"on: manually linked user to-dos and reporting-Agent compatibility are supervised too; an Agent opened by hand on the Agents " +
				"page is not adopted merely because it did work. Agents started by hand in a terminal are left alone. Costs model calls " +
				"(the done judge, supervision turns). Applies from the next start, turn end and report",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.agentTasks(ctx)), nil },
			set: s.setAgentTasks},
		{Setting: Setting{Key: "assistant.close_ended_terminals", Title: "Close an Agent's terminal when it ends", Actions: getSet,
			About: "off (the default): an Agent's terminal tab stays open after it stops, with the shell it ran in, until the user " +
				"closes it. on: when an Agent Persona started ends, Persona closes the tab it opened for it, the way Archive and " +
				"close does: when its task is done or cancelled (an idle Agent), and when it quits by itself or is told to (/exit). " +
				"Never closed: a busy Agent (working, waiting for an answer, background work, subagents or workflows running, a " +
				"/loop, queued messages, a server it runs), one the user stopped with Stop or that was stopped for being idle, and " +
				"terminals Persona did not open. The conversation is kept and can be resumed in a new tab. Applies from the next " +
				"Agent that ends",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.closeEndedTerminals(ctx)), nil },
			set: s.setCloseEndedTerminals},
		{Setting: Setting{Key: "assistant.inbox_signals", Title: "Forward linked GitHub discussions to the task's Agent", Actions: getSet,
			About: "Off by default. When on, new comments in linked GitHub PR and issue discussions are sent to the task's Agent, else to its supervisor. Applies from the next new comment.",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.inboxWorkerDeliveryOn(ctx)), nil },
			set: s.setInboxSignals},
		{Setting: Setting{Key: "inbox.todo_forward.enabled", Title: "Auto-forward PR/Issue Inbox events to the bound to-do's Agent", Actions: getSet,
			About: "off (the default): Inbox ingestion performs zero automatic forwards to task Agents. on: incoming Inbox items " +
				"with an exact canonical GitHub PR or Issue URL bound to an open to-do's pr_url or repository links are " +
				"deterministically forwarded (zero LLM calls) to that to-do's latest bound Agent (direct send if idle, queued if " +
				"working, resumed on non-user stops), wrapped in an untrusted-content envelope with self-author suppression and " +
				"idempotent deduplication; unavailable Agents fall back to the supervising conversation. Applies from the next " +
				"Inbox round",
			Value: "true or false"},
			get: func(ctx context.Context) (string, error) { return fmt.Sprint(s.inboxTodoForwardOn(ctx)), nil },
			set: s.setInboxTodoForward},
		{Setting: Setting{Key: "assistant.supervision_batch_minutes", Title: "Routine supervision batching per recipient", Actions: getSet,
			About: "0 (the default) keeps the existing supervision gather and shared spacing. A nonzero interval batches routine signals independently for each final recipient conversation, anchored at that recipient's first routine signal. needs_you, ask, escalated, decide, decision_reply, park_decided, owner_cannot_answer, recheck, undecidable and failed bypass the batch after the existing 15-second gather; any one of them releases that recipient's whole digest. Due batches still use the recipient's existing busy queue",
			Value: "a whole number from 0 to 1440 minutes"},
			get: func(ctx context.Context) (string, error) {
				return fmt.Sprint(supervisionBatchMinutesOf(s.settings(ctx))), nil
			},
			set: s.setSupervisionBatchMinutes},
		{Setting: Setting{Key: "assistant.launcher", Title: "Persona launcher", Actions: getSet,
			About: "which launcher (model) new Persona conversations start with by default",
			Value: "a launcher name from this setting's get"},
			get: s.getLauncher, set: s.setLauncher,
			meta: settings.Meta{Risk: settings.RiskSelf, Applies: recovery.Applies, Preflight: recovery.PreflightLauncher}},
		{Setting: Setting{Key: recovery.SettingKey, Title: "Main conversation recovery", Actions: []string{"get", "restore"},
			About: "what the main conversation runs on, the last setup a main turn completed with and the change on probation; restore goes back to that setup"},
			get: s.recovery.Text, meta: settings.Meta{Risk: settings.RiskSelf, Applies: recovery.AppliesRestore},
			change: func(context.Context, string, json.RawMessage) (*ownChange, error) {
				return &ownChange{apply: s.recovery.Restore}, nil
			}},
		{Setting: Setting{Key: "model_profiles.tiers", Title: "Agent presets (the model profiles' tiers)", Actions: getSet,
			About: "the Agent presets: each model profile's named tiers, what task_plan's tier and the New Agent " +
				"form's presets run on (launcher, model, effort) and when to use each. An attached supervisor tries " +
				"\"supervisor-<tier>\" for the worker's tier, then \"supervisor\", then \"simple\". Get lists every profile's tiers. Set adds, " +
				"changes or removes one tier, in every profile unless profiles names some (a switch then keeps it)",
			Value: settings.ModelTiersValue},
			get: s.getModelTiers,
			set: s.setModelTiers},
		{Setting: Setting{Key: admissionSettingsKey, Title: "Execution Agent admission gate", Actions: getSet,
			About: "the lines an execution Agent's start is checked against on every computer: enabled, load_per_core, min_memory_bytes, " +
				"max_claude_procs (and the hub machine's own hub_* lines, per-machine overrides), and the per-direction cap. " +
				"direction_cap_by_project wins over direction_cap and the code default. launcher_groups (none by default) caps " +
				"running tasks across launchers that share one budget, on every computer: each {name, launchers (exact launcher names), " +
				"cap}, a launcher in one group at most; a task held by a full group stays queued until it has room. " +
				"Get first and send the whole object",
			Value: "the full AdmissionSettings JSON object from get; a nil pointer keeps the code default, every set line must be positive"},
			get: s.getAdmission,
			set: s.setAdmission},
	}
	return append(out, s.registrySettings()...)
}

func (s *Service) toolPersonaSettings(ctx context.Context, call ToolCall, args json.RawMessage) proto.ToolResult {
	return s.settingsTool.Tool(ctx, call, args)
}

func (s *Service) newSettingsTool() *settings.Domain[Settings] {
	return settings.New(settings.Dependencies[Settings]{
		Hub: settingsHub{s}, Launchers: s.manageLaunchers, Connections: settingsConnections{s}, Registry: settingsRegistry{s},
		Owners:    []settings.Owner{s.toolPolicy, s.mcpSources, s.hookRules, s.legoBundle},
		Directory: settingsDirectory{s}, Language: s.lang, Now: time.Now,
		Preferences: s.profileStore, Logf: func(format string, args ...any) { s.logf(format, args...) },
		ValidatePreference: func(v Settings) error {
			if proto.IsExternalLauncher(v.Launcher) {
				return i18n.Err("external-adapter.purpose_unsupported")
			}
			return nil
		},
	})
}

// fromMainConversation: the main conversation itself makes the call, on the computer it runs on. The computer new
// conversations start on (assistant.machine) can be another by then.
func (s *Service) fromMainConversation(ctx context.Context, call ToolCall) bool {
	cfg := s.settings(ctx)
	return call.SessionID != "" && call.SessionID == cfg.Main && s.sameMachine(call.MachineID, cfg.mainRouteMachine())
}

func (s *Service) manageLaunchers(ctx context.Context, call ToolCall, raw json.RawMessage) proto.ToolResult {
	if !s.fromMainConversation(ctx, call) {
		return proto.TextResult("main_conversation_required", true)
	}
	return s.catalog.ManageLaunchers(ctx, call, raw, s.launcherControl(), s.lang(ctx))
}

func (s *Service) launcherControl() models.LauncherControl {
	return models.LauncherControl{
		Approve: s.waitPreparedCard, Random: randomHex, Main: s.mainLauncherNow, Lock: &s.models.mu, ImportPreview: s.importPreview, Import: s.importAliases,
		Validate: s.validateLauncher, Seal: s.sealKeyReferences, Save: s.saveLauncher, Delete: s.deleteLauncher,
		Taken: func(ctx context.Context, list []storedLauncher, name string) bool {
			return slices.ContainsFunc(s.launcherViewsFrom(ctx, s.zshrcLaunchers(ctx, false), list), func(v LauncherView) bool { return v.Name == name })
		},
	}
}

type settingsHub struct{ s *Service }

func (h settingsHub) List(ctx context.Context) ([]Setting, error) {
	var res struct {
		Settings []Setting `json:"settings"`
	}
	err := h.s.appCall(ctx, AppSettings, SettingsList, map[string]any{}, &res)
	return res.Settings, err
}

func (h settingsHub) Tool(ctx context.Context, call ToolCall, args json.RawMessage) proto.ToolResult {
	return h.s.appTool(ctx, AppSettings, call, args)
}

type settingsConnections struct{ s *Service }

func (settingsConnections) Key() string { return peera2a.ConnectionKey }

func (c settingsConnections) Manage(ctx context.Context, machine, session string, args json.RawMessage) proto.ToolResult {
	return c.s.peerA2A.Manage(ctx, machine, session, args)
}

func (c settingsConnections) ListHint(ctx context.Context, call ToolCall, args json.RawMessage) string {
	if c.s.isMain(ctx, call.SessionID) && devicewire.SourcePermissionFrom(ctx).Matches(call.SessionID, call.Name, args) {
		return "\n" + prompts.ConnectionSettings()
	}
	return ""
}

type settingsRegistry struct{ s *Service }

func (r settingsRegistry) Authorize(ctx context.Context, call ToolCall, key, action string) error {
	if key == standingAuthorizationsKey && action == "set" {
		if !r.s.fromMainConversation(ctx, call) {
			return errors.New("only the main conversation may change standing authorizations")
		}
	}
	return nil
}

func (r settingsRegistry) Entries() []settings.Entry {
	own := r.s.ownSettings()
	out := make([]settings.Entry, 0, len(own))
	for _, entry := range own {
		out = append(out, settings.Entry{
			Setting: entry.Setting, Get: entry.get, NoCurrent: entry.noCurrent, Meta: entry.meta,
			Title:   func(l i18n.Lang) string { return settingTitle(l, entry) },
			Prepare: entry.prepare,
		})
	}
	botmux, _ := r.s.physicalDevices().(settings.BotmuxSwitch) // the devices' own, not the fleet's view (logical_devices.go)
	out = append(out, r.s.modelConfig.Entries()...)
	return append(out, settings.Owned{Machines: r.s.devices, Botmux: botmux, Display: r.s.agentsDisplay, Knowledge: r.s.knowledge,
		Resources: settings.Resources{Read: r.s.resourceDefinitions, Write: r.s.putResourceDefinitions}}.Entries()...)
}

type settingsDirectory struct{ s *Service }

func (d settingsDirectory) Render(ctx context.Context, call ToolCall, q settings.Query, entries []Setting, now time.Time) (string, error) {
	if d.s.isMain(ctx, call.SessionID) {
		entries = append(entries, models.LauncherSetting())
	}
	query := settingslist.Query{Window: q.Window, Prefix: q.Prefix}
	return query.Render(entries, d.s.readViews.Bind(ctx, d.s.canonical(call.MachineID)+"\x00"+call.SessionID, "settings", q.Prefix), now)
}

// settingCardWait is how long a change's approval card waits for the user before it expires (and changes nothing).
var settingCardWait = 15 * time.Minute

func (o ownSetting) prepare(ctx context.Context, action string, value json.RawMessage) (*settings.Change, error) {
	var change *ownChange
	var err error
	switch {
	case action == "set" && o.set != nil:
		change, err = o.set(ctx, value)
	case action != "set" && o.change != nil && slices.Contains(o.Actions, action):
		change, err = o.change(ctx, action, value)
	default:
		return nil, fmt.Errorf("%s does not take %q (it takes %s)", o.Key, action, strings.Join(o.Actions, ", "))
	}
	if err != nil {
		return nil, err
	}
	return &settings.Change{Summary: change.summary, Card: change.card, Apply: change.apply}, nil
}

func settingTitle(l i18n.Lang, o ownSetting) string {
	if o.cardTitle != nil {
		return o.cardTitle(l)
	}
	if k, ok := settingTitles[o.Key]; ok {
		return i18n.T(l, "assistant-settings_tool."+k)
	}
	return o.Title
}

func orNone(s string) string { return settings.OrNone(s) }

// settingTitles are the settings' titles for the card the user approves on, in this file's namespace (Title stays
// what the assistant reads).
var settingTitles = map[string]string{standingAuthorizationsKey: "title_standing_authorizations", "assistant.notes": "title_notes", "assistant.main_tasks_quiet": "title_main_tasks_quiet",
	"assistant.idle_release_minutes":      "title_idle_release_minutes",
	"assistant.task_workspace_preference": "title_task_workspace_preference",
	"assistant.launcher":                  "title_launcher",
	"assistant.delivery_gate":             "title_delivery_gate",
	"assistant.review_sample_percent":     "title_review_sample_percent", "assistant.briefing_waits": "title_briefing_waits",
	"assistant.interject_background": "title_interject_background", "assistant.claude_interactive": "title_claude_interactive", "assistant.agent_tasks": "title_agent_tasks", "assistant.close_ended_terminals": "title_close_ended_terminals", "assistant.inbox_signals": "title_inbox_signals", "inbox.todo_forward.enabled": "title_inbox_todo_forward", "assistant.supervision_batch_minutes": "title_supervision_batch_minutes", "model_profiles.tiers": "title_model_tiers",
	"assistant.load_all_tools":                "title_load_all_tools",
	"assistant.meeting_transcription_default": "title_meeting_transcription_default",
	"assistant.main_background_folded":        "title_main_background_folded",
	"assistant.main_compact_window":           "title_main_compact_window",
	admissionSettingsKey:                      "title_admission"}

// clipped is a value as the card shows it, in l.
func clipped(l i18n.Lang, s string) string { return settings.Clipped(l, s) }

func (s *Service) setIdleReleaseMinutes(ctx context.Context, raw json.RawMessage) (*ownChange, error) {
	var value int
	if err := json.Unmarshal(raw, &value); err != nil || value < minIdleReleaseMinutes || value > maxIdleReleaseMinutes {
		return nil, i18n.Err("assistant-settings_tool.bad_idle_release_minutes")
	}
	before := s.settings(ctx).idleReleaseMinutes()
	if value == before {
		return &ownChange{summary: i18n.T(i18n.En, "assistant-settings_tool.idle_release_unchanged")}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_idle_release_minutes", i18n.Args{"before": before, "after": value})
	}, apply: func(ctx context.Context) (string, error) {
		if _, err := s.updateSettings(ctx, func(v *Settings) error { v.IdleReleaseMinutes = &value; return nil }); err != nil {
			return "", err
		}
		s.settingsChanged(ctx)
		return i18n.T(i18n.En, "assistant-settings_tool.idle_release_saved"), nil
	}}, nil
}

func (s *Service) setNotes(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	var text string
	if err := json.Unmarshal(v, &text); err != nil {
		return nil, errors.New("value must be a string")
	}
	text = strings.TrimSpace(text)
	before := s.notes(ctx)
	if text == before {
		return &ownChange{summary: "About me is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_notes", i18n.Args{"before": clipped(l, before), "after": clipped(l, text)})
	},
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error { v.Notes = &text; return nil }); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			s.refreshInstructions(ctx)
			return "About me updated.", nil
		}}, nil
}

// setBoolSetting changes one of the assistant's on/off settings: v is the new value, current reads it, unchanged is
// the summary when v is what it already is, card the approval card's text (before → after, each "on" or "off" in the
// card's language), field where Settings keeps it, and applied the tool's answer once it is (a format of the value).
func (s *Service) setBoolSetting(ctx context.Context, v json.RawMessage, current func(context.Context) bool, unchanged string,
	card func(l i18n.Lang, before, after string) string, field func(*Settings) **bool, applied string) (*ownChange, error) {
	var on bool
	if err := json.Unmarshal(v, &on); err != nil {
		return nil, errors.New("value must be true or false")
	}
	before := current(ctx)
	if on == before {
		return &ownChange{summary: unchanged}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	word := map[bool]string{true: "assistant-settings_tool.on", false: "assistant-settings_tool.off"}
	return &ownChange{cardText: func(l i18n.Lang) string { return card(l, i18n.T(l, word[before]), i18n.T(l, word[on])) },
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error { *field(v) = &on; return nil }); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			return fmt.Sprintf(applied, on), nil
		}}, nil
}

func (s *Service) setMainTasksQuiet(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.mainTasksQuiet, "assistant.main_tasks_quiet is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_main_tasks_quiet", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.MainTasksQuiet },
		"assistant.main_tasks_quiet is %v for tasks opened from now on (existing ones keep theirs).")
}

func (s *Service) setTaskWorkspacePreference(ctx context.Context, raw json.RawMessage) (*ownChange, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || !validWorkspacePreference(value) {
		return nil, fmt.Errorf("value must be prefer-existing or prefer-new")
	}
	before := s.settings(ctx).taskWorkspacePreference()
	if before == value {
		return &ownChange{summary: "assistant.task_workspace_preference is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, fmt.Errorf("no database on this manager")
	}
	return &ownChange{
		cardText: func(l i18n.Lang) string {
			return i18n.T(l, "assistant-settings_tool.change_task_workspace_preference", i18n.Args{"before": before, "after": value})
		},
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error { v.TaskWorkspacePreference = value; return nil }); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			return "assistant.task_workspace_preference is " + value + " for new task plans", nil
		},
	}, nil
}

func (s *Service) setMainBackgroundFolded(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.mainBackgroundFolded, "assistant.main_background_folded is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_main_background_folded", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.MainBackgroundFolded },
		"assistant.main_background_folded is %v; the apps redraw the main conversation with it.")
}

func (s *Service) setDeliveryGate(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	var gate string
	if err := json.Unmarshal(v, &gate); err != nil || !slices.Contains(deliveryGates, gate) {
		return nil, errors.New("value must be off, merged or live")
	}
	before := s.deliveryGate(ctx)
	if gate == before {
		return &ownChange{summary: "assistant.delivery_gate is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	name := func(l i18n.Lang, tier string) string { return i18n.T(l, "assistant-settings_tool.delivery_gate_"+tier) }
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_delivery_gate", i18n.Args{"before": name(l, before), "after": name(l, gate)})
	},
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error {
				v.DeliveryGate = &gate
				v.DoneNeedsDelivery = nil
				return nil
			}); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			return fmt.Sprintf("assistant.delivery_gate is %s from the next judgment and review on.", gate), nil
		}}, nil
}

func (s *Service) setReviewSamplePercent(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	var pct int
	if err := json.Unmarshal(v, &pct); err != nil || pct < 0 || pct > 100 {
		return nil, errors.New("value must be a whole number, 0–100")
	}
	before := s.settings(ctx).reviewSamplePercent()
	if pct == before {
		return &ownChange{summary: "assistant.review_sample_percent is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_review_sample_percent", i18n.Args{"before": before, "after": pct})
	},
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error { v.ReviewSamplePercent = &pct; return nil }); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			return fmt.Sprintf("assistant.review_sample_percent is %d from the next judgment on.", pct), nil
		}}, nil
}

func (s *Service) setInterjectBackground(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.interjectBackground, "assistant.interject_background is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_interject_background", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.InterjectBackground },
		"assistant.interject_background is %v from the next message on.")
}

func (s *Service) setClaudeInteractive(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.claudeInteractive, "assistant.claude_interactive is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_claude_interactive", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.ClaudeInteractive },
		"assistant.claude_interactive is %v from each conversation's next start on.")
}

func (s *Service) setAgentTasks(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.agentTasks, "assistant.agent_tasks is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_agent_tasks", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.AgentTasks },
		"assistant.agent_tasks is %v from the next start, turn end and report on (to-dos made before keep what they have).")
}

func (s *Service) setCloseEndedTerminals(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.closeEndedTerminals, "assistant.close_ended_terminals is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_close_ended_terminals", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.CloseEndedTerminals },
		"assistant.close_ended_terminals is %v for Agents that end from now on (terminals already left open stay).")
}

func (s *Service) setInboxSignals(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.inboxWorkerDeliveryOn, "assistant.inbox_signals is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_inbox_signals", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.InboxSignals },
		"assistant.inbox_signals is %v from the next new comment on.")
}

func (s *Service) setInboxTodoForward(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	return s.setBoolSetting(ctx, v, s.inboxTodoForwardOn, "inbox.todo_forward.enabled is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_inbox_todo_forward", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.InboxTodoForward },
		"inbox.todo_forward.enabled is %v from the next Inbox round on.")
}

// launchers are the launchers of the assistant's machine, as the apps list them.
func (s *Service) launchers(ctx context.Context) ([]proto.Launcher, error) {
	machine := s.settings(ctx).MachineID
	if _, ok := s.device(ctx, machine); !ok {
		return nil, errors.New("the assistant's machine is not configured")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.assistantLaunchers(cctx, machine)
}

func (s *Service) getLauncher(ctx context.Context) (string, error) {
	ls, err := s.launchers(ctx)
	return recovery.LauncherText(s.launcherNow(ctx), ls, err), nil
}

// setLauncher writes the launcher into Model configuration › Main chat, inheriting its own default model and effort.
func (s *Service) setLauncher(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	before := s.launcherNow(ctx)
	ls, err := s.launchers(ctx)
	name, err := recovery.PickLauncher(v, before, ls, err)
	if err != nil {
		return nil, err
	}
	if name == "" {
		return &ownChange{summary: "assistant.launcher is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	providers := s.modelProviders(ctx)
	p, err := s.modelPurpose(ctx, "assistant", providers)
	if err != nil {
		return nil, err
	}
	provider, _ := json.Marshal("launcher." + name)
	binding, err := patchModel(p.Override, modelPatch{Provider: provider})
	if err != nil {
		return nil, err
	}
	base, _, err := s.modelBaseline(ctx, p)
	if err != nil {
		return nil, err
	}
	if err := s.validateModel(ctx, p, mergeModel(base, binding), providers); err != nil {
		return nil, err
	}
	rec := modelRecord{Revision: p.Revision, Binding: binding}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_launcher", i18n.Args{"before": before, "after": name})
	},
		apply: func(ctx context.Context) (string, error) { // checked live first, then on probation (recovery)
			save := func(ctx context.Context) error { return s.saveModel(ctx, "assistant", rec) }
			if err := s.recovery.Change(ctx, "assistant.launcher", recovery.Target{Launcher: name}, save); err != nil {
				return "", err
			}
			return "New Persona conversations start with " + name + ".", nil
		}}, nil
}

// newRecovery keeps the main conversation from locking itself out (recovery): it checks a change of its setup live,
// keeps the change on probation and rolls it back to the last known good setup, and serves the way back.
func (s *Service) newRecovery() *recovery.Domain {
	d := recovery.New(recovery.Dependencies{Store: storeOf[recovery.Store](s), Logf: s.logf, Language: s.lang, Now: time.Now,
		Binding: func(ctx context.Context, id string) (ModelBinding, int64, error) {
			r, err := s.modelRecord(ctx, id)
			return r.Binding, r.Revision, err
		},
		SetBinding: func(ctx context.Context, id string, revision int64, b ModelBinding) error {
			return s.saveModel(ctx, id, modelRecord{Revision: revision, Binding: b})
		},
		Resolved: s.resolveModel, Machine: func(ctx context.Context) string { return s.settings(ctx).MachineID }, SetMachine: s.setMachine,
		MachineName: s.machineName, ProbeTimeout: healthCheckTimeout,
		Notice: func(ctx context.Context, text string) error {
			_, err := s.appendFeed(ctx, s.settings(ctx).Main, feedNotice, "", noticeBody{Text: text})
			return err
		},
		Online: func(ctx context.Context, id string) bool {
			d, ok := s.device(ctx, id)
			return ok && (d.Online || d.Reachable)
		},
		Fits: func(ctx context.Context, machine, launcher string) (bool, error) {
			fit, err := s.mainChatFit(ctx, machine, launcher)
			return fit == mainChatGone, err
		},
		Probe: func(ctx context.Context, machine, launcher, model string) (bool, string, string) {
			r := s.catalog.CheckModel(ctx, machine, launcher, model)
			return r.OK, r.Status, r.Error
		}})
	d.Register(s.handle, userOnly)
	return d
}

func (s *Service) connectionCaller(ctx context.Context, machine, session string) (proto.Session, string, error) {
	if !s.fromMainConversation(ctx, ToolCall{MachineID: machine, SessionID: session}) || s.isLeaderSession(machine, session) || s.isWorkMachine(machine) || s.conversationAvailable(ctx, machine, session) != nil {
		return proto.Session{}, "", nil
	}
	_, guest, err := s.guestOf(ctx, machine, session)
	if err != nil || guest {
		return proto.Session{}, "", err
	}
	row, found, err := s.sessionNow(ctx, machine, session)
	if err != nil || !found || !row.Assistant || row.SessionID != session || row.IsSubagent || row.Archived || row.Starting || row.ReadOnlyReason != "" || row.ParentSessionID != "" || row.ParentThreadID != "" {
		return proto.Session{}, "", err
	}
	in := s.ownerInputs.Latest(s.ownerInputRef(machine, session))
	if !in.ByOwner || in.RelayOf != 0 {
		return row, "", nil
	}
	if proof := devicewire.SourcePermissionFrom(ctx); proof.Valid() {
		if !s.turnCtx.Direct(session, in.ClientMsgID) {
			return row, "", nil
		}
		items, read := s.lastTurnItems(ctx, machine, session)
		if !read || !peera2a.AppliedCall(items, in.ClientMsgID, proof) {
			return row, "", nil
		}
	}
	return row, in.ClientMsgID, nil
}
