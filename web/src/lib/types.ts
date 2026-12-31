import type * as Core from "./core-wire";
import type { HarnessCapabilities, SlashCommand } from "./harness-caps-wire";
import type { DecisionRefWire, InteractionRefWire } from "./request-state-wire";
import type { SessionSummaryStateWire, WorkflowProgressWire } from "./session-state-wire";
import type { UsageCard } from "./tokens";
import type { TranscriptReceipt, DecisionResumedWire } from "./continuity-wire";
import type { TranscriptPayloadWire, ItemsEventWire, ItemsPageWire, SessionTextPatch } from "./transcript-wire";
import type { ItemFacets, SessionFacets } from "./turn-model-wire";
// The hub's wire types (AGENTS/protocol/protocol.md). Only the fields the web client reads.

/** The client normalizes older peers and narrows open values used in rendering. */
type WebView<Wire, View> = Omit<Wire, keyof View> & View;

export type { BackgroundTaskItem, BackgroundTaskSnapshot, ContextPolicy, ContextTelemetry, LaunchBinding, LegacyLaunchContext, ModelContextCapability, NativeObservation, TurnPhase } from "./turn-model-wire";
export type { DecisionState, InteractionResolvedWire } from "./request-state-wire";
export type { UserInputIndex, UserInputPosition } from "./continuity-wire";
export type { SessionModelPickWire as ModelPick, SessionSummaryStateWire } from "./session-state-wire";
export type { TodoConversationRef } from "./todo-view-wire";
export type { ItemFragment, ItemPageFragment, ItemsEventWire, SessionTextDeltaWire, SessionTextPatch, TurnBoundaryWire } from "./transcript-wire";

export interface BrowserLoginState {
  password_login_enabled: boolean;
  connection_password_enabled: boolean;
}

export interface BrowserCredential {
  id: string;
  token: string;
}

export type AgentState = "needs_you" | "working" | "unread" | "idle" | "offline" | "unknown";

export type TodoLaunchState = "waiting_prerequisites" | "queued" | "starting" | "unconfirmed";

/** herdr as the machine's node found it: `available` when its server answers, its socket is there or its command is. */
export interface DetectedEngine {
  id: string;
  name: string;
  available: boolean;
  version?: string;
}

export interface Machine {
  id: string;
  /** The manager it belongs to (AGENTS/protocol/protocol.md "Per-manager routing"); none: the default one. */
  manager?: string;
  name: string;
  online: boolean;
  error?: string;
  hostname?: string;
  os?: string;
  claude_version?: string;
  ultracode_start?: { agent: string; requires?: string };
  herdr_version?: string;
  node_version?: string;
  node_mismatch?: boolean;
  deploying?: boolean;
  can_deploy?: boolean;
  can_create_dir?: boolean;
  deploy_reason?: string;
  deploy_phase?: "waiting_idle" | "transferring" | "pending_reload" | "restarting" | "confirming";
  deploy_active_agents?: number;
  deploy_error?: string;
  system?: { name?: string; model?: string; cpu?: string; cores?: number; memory?: number };
  /** What its node found of the built-in herdr (only herdr is listed), empty while offline. */
  engines?: DetectedEngine[];
  kind?: string;
  arch?: string;
  home?: string;
  last_seen?: string;
  /** Interconnected hubs: the hub that owns this computer, and the way there. */
  hub_id?: string;
  hub_name?: string;
  machine_uid?: string;
  route?: { via: string; hops: number; rtt_ms?: number };
  /** Operating it through Cua Driver (the hub's extension cua): only while the extension is on and it is a Mac. */
  computer?: {
    enabled: boolean; installed?: boolean; daemon?: boolean; ready?: boolean; accessibility?: string; screen_recording?: string;
    desktop?: string; screen_sharing?: boolean; note?: string;
  };
  /** ego lite (the hub's extension ego): only while the extension is on and it is a Mac. */
  browser?: import("./browser").MachineBrowser;
  /** feature machine_trust (AGENTS/protocol/protocol.md "Computer trust"): "pending" while unconfirmed, "work" for work computers, "personal" or omitted = confirmed personal. */
  trust?: "pending" | "work" | "personal";
  /** What `error` is about, for words of our own: node_service_down / link_offline / never_connected / node_outdated. */
  error_code?: string;
  /** Switching this ssh computer to Persona Link (#10662): set by a manager that can, for its ssh computers and for an
   *  hour after a switch ended; absent from older hubs, which then offer nothing. */
  link_switch?: MachineLinkSwitch;
}

/** Where switching an ssh computer to Persona Link stands (`proto.MachineLinkSwitch`): `available`, a switch can start
 *  now, else `reason` says why not; `phase`, the current or last switch's ("" none), and a failed one's `error`, with
 *  `rollback_unconfirmed` when the computer could not be shown to be back on SSH. Reasons and errors are codes the
 *  apps put in their own words (lib/link-switch.ts). */
export interface MachineLinkSwitch {
  available: boolean;
  reason?: string;
  phase?: "" | "checking" | "installing" | "connecting" | "rolling_back" | "succeeded" | "failed";
  error?: string;
  rollback_unconfirmed?: boolean;
  /** when `phase` last changed (the hub's clock) */
  at?: string;
}

/** hello.attachment_upload permits sequential attachment parts on the file route. */
export interface AttachmentUpload {
  max_bytes: number;
  chunk_bytes: number;
}

export interface UploadProgress {
  received: number;
  next: string;
}

/** The hubs of this hub's interconnected group, from the signed-in hello. */
export interface MeshHub {
  hub_id: string;
  name: string;
  online?: boolean;
  self?: boolean;
  endpoints?: string[];
}

/** A plan or task list a folded call wrote (the hub keeps it with the fold, transcript.foldTaskSnapshots): `replace:
 *  "todo"` is a TodoWrite's whole list. */
interface FoldTaskSnapshotView {
  entries: { id: string; subject?: string; description?: string; status?: string }[];
}

type FoldTaskSnapshot = WebView<Core.FoldTaskSnapshotWire, FoldTaskSnapshotView>;

interface SubagentView {
  running?: boolean;
  started_at?: string;
  updated_at?: string;
  /** Its latest tool call: what it is doing now while it runs (newer nodes). */
  last_tool?: { id?: string; name: string; summary: string };
}

export type Subagent = WebView<Core.SubagentWire, SubagentView>;

/** Session.pending_switch (#5035). `agent` is set on a switch to the other engine (feature `engine_switch`, #5054):
 *  "claude" or "codex", the engine the next message moves the conversation to. */
interface PendingSwitchView {
  at?: string;
}

type PendingSwitch = WebView<Core.PendingSwitchWire, PendingSwitchView>;

/** One earlier stretch of a conversation that moved between Claude Code and Codex (Session.engine_history, #5054): the
 *  session that ran it, its engine ("claude" / "codex"), and when the conversation was switched away from it. */
export type EngineLeg = Core.EngineLegWire;

export type { SlashCommand, SlashCommandCatalog } from "./harness-caps-wire";

export interface MentionSkill {
  id: string;
  name: string;
  description?: string;
  source: string;
}

export interface SkillCatalog {
  catalog_version: number;
  commands?: SlashCommand[];
  skills: MentionSkill[];
  complete: boolean;
}

interface SessionCapabilitiesView {
  harness?: HarnessCapabilities;
  takeover?: { running: boolean; can_resume: boolean; reason?: string; released_desktop?: boolean };
  read?: boolean;
  send?: boolean;
  interrupt?: boolean;
  approve?: boolean;
  terminal?: boolean;
  attach?: boolean;
}

export type SessionCapabilities = WebView<Core.SessionCapabilitiesWire, SessionCapabilitiesView>;

/** A session's work state: working, blocked on a named precondition, or done. */
interface WorkStateView {
  phase: "working" | "blocked" | "done" | "";
  /** What a blocked one waits on: user (a decision), agent, external (a deploy, CI, a time), transient (a model error). */
  on?: "user" | "agent" | "external" | "transient";
  agent?: { machine_id: string; session_id: string; label?: string };
  link?: { url: string; expires_at?: string };
  artifacts?: { kind: string; ref: string }[];
  /** What the agent said of its own work as the turn ended (lib/closeout.ts). A turn the hub could not call finished
   *  (the closeout says merged and it is not) carries it with an empty `phase`. */
  closeout?: Closeout;
}

export type WorkState = WebView<Core.WorkStateWire, WorkStateView>;

/** An agent's closeout: its own claim of where the work stands. `merged` and
 *  `deployed` are "yes" or "no", absent when not said; `checked` is what the hub found when it looked itself, absent
 *  where it could not tell. Session lists leave out `did` and `verified`. */
interface CloseoutView {
  status: "done" | "not_done" | "blocked" | (string & {});
  checked?: { merged?: string; deployed?: string };
}

export type Closeout = WebView<Core.CloseoutWire, CloseoutView>;


/** A port an agent's processes listen on that answers HTTP: its dev server. */
export type Port = Core.PortWire;

/** A complete row or a compact list projection, including rows from older peers. */
interface SessionView extends Partial<Omit<SessionSummaryStateWire, "state" | "workflow_progress">> {
  /** Optional canonical session state, including diagnostics and any active interactive child terminal. */
  facets?: SessionFacets;
  state?: AgentState;
  capabilities?: SessionCapabilities;
  /** A switch of this running Claude Code Agent to another launcher (feature `launcher_switch`, #5035) that its next
   *  message carries out: the launcher, the model and effort picked (absent: the launcher's default, the effort it runs
   *  with now). `launcher` above stays the one it runs on until then (AGENTS/protocol/protocol.md "Switching a running Agent
   *  to another provider"). */
  pending_switch?: PendingSwitch;
  input_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
  reasoning_tokens?: number;
  /** Structured context window occupancy split with exact/estimated honesty marker (proto.ContextBreakdown, #12542). */
  context_breakdown?: ContextBreakdown;
  service_tiers?: { id: string; name: string; description?: string }[];
  started_by_persona?: boolean;
  updated_at?: string;
  /** The refusal fallback still active in this session, as Claude Code recorded it (#2289). */
  model_fallback?: ModelRefusal;
  /** "Back to the configured model" was asked and no newer reply has come yet (#2528): the next start asks for `to`. Not
   *  proof the configured model runs. */
  model_restore?: ModelRestore;
  /** Where it stands in its work: set by the hub once it triaged a stopped turn. */
  work?: WorkState;
  /** In a Persona chat, the owner's messages that could not go in and that the assistant keeps and sends again by
   *  itself, oldest first (#10194, lib/undelivered.ts); in an Agent's chat, the ones held while its computer was away
   *  (#10661, `computer` set on each). Drawn as the owner's bubbles marked not delivered. */
  undelivered?: UndeliveredMessage[];
  subagents?: Subagent[];
  loop?: LoopInfo;
  /** The goal it works toward until it holds (Claude Code's /goal, a Codex thread goal). */
  goal?: GoalInfo;
  /** Its own task list (Claude Code's TodoWrite / TaskCreate): how far along it is. */
  plan?: PlanInfo;
  background?: BackgroundTask[];
  /** Recent shell / Monitor outcomes from the last day; absent on older hubs and omitted from list summaries. */
  background_ended?: BackgroundTask[];
  /** Newest running workflow, compact metadata only (no agents, phases or tools). */
  workflow_progress?: Workflow;
  /** How it folds under `folded_under`: `"worker"` for an Agent of a host tab whose lead (its first pane) is
   *  `folded_under` (#5180, a Claude Code agent team's teammate): it is in the lead's Team panel, not a card in its chat.
   *  `"side"` for a side session (#7944, `parent_agent_id`, with `sessions_side_fold`): it is in its topmost parent's
   *  Side sessions panel (lib/side-fold.ts). */
  folded_as?: "worker" | "side";
  /** On a session other sessions fold under: how many, and how many of them work or need the user (by their own state). */
  children?: SessionChildren;
  /** The conversation's earlier stretches, oldest first, when it moved between Claude Code and Codex (feature
   *  `engine_switch`, #5054): only the session running it now has them, and the sessions they name are not listed on
   *  their own (one conversation, one row); their transcripts stay readable (AGENTS/protocol/protocol.md "Switching a
   *  running Agent to another engine"). A session can be named more than once, each time for another stretch. */
  engine_history?: EngineLeg[];
  /** Claude Code workflow runs it launched in the last day, newest first (#2935); older hubs leave it out. */
  workflows?: Workflow[];
  /** The user-defined labels of an assistant conversation, newest
   *  write first's provenance aside; omitted when it carries none. An older hub never sends it. */
  tags?: string[];
  /** The HTTP ports its processes listen on: closing it would stop those servers, and they are
   *  the dev servers a preview offers. */
  ports?: Port[];
  /** An assistant conversation's runtime as it runs ("agentsdk"; absent: the CLI, #2455). */
  runtime?: string;
  /** Why an assistant conversation asked to run on the Agent SDK runs on the CLI instead. */
  runtime_fallback?: string;
  /** The last compaction the user asked for in an assistant conversation (POST …/compact, #1727). */
  compaction?: Compaction;
}

export type Session = WebView<Omit<Core.SessionWire, "started_by_jarvis">, SessionView>;

/** The query-free session inventory. Legacy full lists omit both coverage keys. */
export interface SessionInventory {
  sessions: Session[];
  complete?: boolean;
  unlisted_machines?: string[];
}

/** Structured context window occupancy split with exact/estimated honesty marker (proto.ContextBreakdown, #12542).
 *  Omitted categories are unavailable; explicit 0 means genuinely zero. */
interface ContextBreakdownView {
  source: "exact" | "estimated";
}

export type ContextBreakdown = WebView<Core.ContextBreakdownWire, ContextBreakdownView>;

/** A compaction the user asked for (proto.Compaction): running, done or failed (`error` says why). */
interface CompactionView {
  state: "running" | "done" | "failed";
}

export type Compaction = WebView<Core.CompactionWire, CompactionView>;

/** Where the context was compacted (proto.Compact): "manual" (/compact) or "auto", the size before it. `notes`: the
 *  notices of the compaction folded into it here (lib/compaction.ts), never from the hub. */
interface CompactInfo extends Core.CompactWire {
  notes?: string[];
}

/** A goal the agent keeps working toward until it holds (proto.GoalInfo). */
interface GoalInfoView {
  updated_at?: string;
}

export type GoalInfo = WebView<Core.GoalInfoWire, GoalInfoView>;

/** An agent's own task list, counted (proto.PlanInfo): done of total items, and the one in progress. */
interface PlanInfoView {
  at?: string;
}

type PlanInfo = WebView<Core.PlanInfoWire, PlanInfoView>;

/** A /loop: Claude re-runs a prompt on its own, scheduling each wakeup ("wakeup") or by cron ("cron"). */
interface LoopInfoView {
  next_at?: string;
}

export type LoopInfo = WebView<Core.LoopInfoWire, LoopInfoView>;

/** A command or subagent running in the background until it reports back. */
interface BackgroundTaskView {
  started_at?: string;
}

export type BackgroundTask = WebView<Core.BackgroundTaskWire, BackgroundTaskView>;

type OptionalWorkflowFields = "agents_started" | "agents_done" | "agents_running" | "started_at" | "updated_at";

/** A Claude Code workflow run (the Workflow tool, proto.Workflow; AGENTS/protocol/protocol.md "workflows"). */
export type Workflow = WebView<Core.WorkflowWire, Partial<Pick<WorkflowProgressWire, OptionalWorkflowFields>> & {
  phase_stats?: WorkflowPhaseStats[];
  agents?: WorkflowAgent[];
}>;

/** One phase's counts (proto.WorkflowPhaseStats); `failed` only from hubs with #5511. */
export type WorkflowPhaseStats = Core.WorkflowPhaseStatsWire;

/** One agent of a workflow run; its conversation reads like a subagent's (session_id "<parent>@<id>"). */
interface WorkflowAgentView {
  /** running | done | stopped (it had not come back when the run ended) | failed (#5511); older hubs leave it out. */
  status?: string;
  started_at?: string;
  updated_at?: string;
  /** Its latest tool call, kept after its last words. */
  latest_tool?: { name: string; summary?: string };
}

export type WorkflowAgent = WebView<Core.WorkflowAgentWire, WorkflowAgentView>;

/** What a background task's notice says (proto.TaskNote). */
interface TaskNoteView {
  status: string;
  title?: string;
}

export type TaskNote = WebView<Core.TaskNoteWire, TaskNoteView>;

/** A picture folded into a run of work (proto.Fold.images): the turn-image strip shows it without opening the fold. */
interface FoldImageView {
  source: "read" | "screenshot" | "browser" | "mcp" | "tool";
}

export type FoldImage = WebView<Core.FoldImageWire, FoldImageView>;

/** A file a folded run's successful edits changed (proto.FoldChange): its lines added and removed as the chat counts an
 *  edit's diff; `exact` false when an edit's text was clipped for good. A fold from a node that counts them always has
 *  the list (empty when nothing was edited); one without it leaves the run's edits unknown. */
type FoldChange = Core.FoldChangeWire;

/** A web page a folded run used (AGENTS/protocol/protocol.md "Folded work", #9132): one it opened or a search result. */
export type FoldSource = Core.FoldSourceWire;

/** What model requests used (proto.TokenUsage): tokens by kind, `in` without the cache; `cache_write_1h` is the part of
 *  `cache_write` written for an hour; `fast`: Claude Code's fast speed. Entries with the same `id` (and model) are one
 *  report, counted once. */
export type TokenUsage = Core.TokenUsageWire;

export type TurnTelemetry = Core.TurnTelemetryWire;

interface ToolOutcomeView {
  persisted?: { path: string; size?: number };
  files?: { path: string; adds?: number; dels?: number; created?: boolean }[];
  git?: {
    commit?: { sha: string; branch?: string; kind?: string };
    push?: { branch?: string };
    pr?: { number?: number; url?: string; action?: string };
    branch?: { ref?: string; action?: string };
  };
  read?: { start?: number; lines?: number; total?: number; unchanged?: boolean };
}

export type ToolOutcome = WebView<Core.ToolOutcomeWire, ToolOutcomeView>;

interface FoldActivityView {
  latest?: { kind: string; tool?: string; label?: string };
}

export type FoldActivity = WebView<Core.FoldActivityWire, FoldActivityView>;

interface ItemView extends Omit<TranscriptPayloadWire, "stored"> {
  /** Legacy history may have only the completeness flag, without a source locator. */
  stored?: Pick<Core.StoredItemWire, "complete"> & Partial<Core.StoredItemWire>;
  receipt?: TranscriptReceipt;
  ts?: string;
  role: "user" | "assistant" | "system";
  kind: "text" | "thinking" | "tool_use" | "tool_result" | "notice" | "image" | "fold" | "recap" | "turn_duration" | "visualization";
  facets?: ItemFacets;
  tool_input?: Record<string, unknown>;
  /** The runtime's own outcome, when the node recorded one (AGENTS/protocol/protocol.md "Tool outcomes"). */
  outcome?: ToolOutcome;
  task?: TaskNote;
  fold?: WebView<Core.FoldWire, {
    errors?: number;
    until?: string;
    through_id?: string;
    tool_names?: string[];
    images?: FoldImage[];
    tasks?: FoldTaskSnapshot[];
    latest_thinking?: Item;
    changes?: FoldChange[] | null;
    usage?: TokenUsage[];
    sources?: FoldSource[];
    activity?: FoldActivity;
  }>;
  image?: Omit<Core.ImageWire, "data"> & { data?: string };
  /** A Codex visualize marker (kind "visualization"): a self-contained HTML fragment on the node, fetched through the
   *  session visualization route. `mode` is "wide" or absent; the bytes are never carried here. */
  visualization?: Core.VisualizationWire;
  /** This notice is where the context was compacted (Claude Code's compact_boundary). */
  compact?: CompactInfo;
  /** A notice for a Claude Code model_refusal_* record (#2289), kept as recorded. */
  model_refusal?: ModelRefusal;
  /** The tokens of the model requests this item stands for, one entry per model and speed (proto.Item.Usage, #5426):
   *  a Claude Code request's on its first item, a Codex turn's total on its turn_duration item, a finished subagent's on
   *  its result or notice. Absent from older nodes. lib/turn-usage.ts sums an exchange's into its usage. */
  usage?: TokenUsage[];
  /** Foreground execution, attached to the input that started the turn. */
  turn_telemetry?: TurnTelemetry;
  /** A message Persona typed in for the model (a task's notice, a scheduled run…), not by you (lib/injected.ts). */
  injected?: Injected;
  /** Display provenance, independent of the model-facing role. Unknown kinds remain non-user sources. */
  source?: MessageSource;
  /** What Persona stamped on the turn this item starts (the TurnLedger): "shown" or "archived". Absent for a turn that was
   *  not stamped (a transcript from before the ledger, or a turn still running); readers then derive it from the tools. */
  turn_visibility?: "shown" | "archived";
  /** Client-only promotion evidence transferred from a removed Fold.supervision_user during an overlapping merge. */
  supervisionUser?: boolean;
}

export type Item = WebView<Core.ItemWire, ItemView>;

/** A Claude Code model_refusal_* record (server proto.ModelRefusal) as the hub gives it: its known fields, values as
 *  recorded (unknown ones included), and `text`, the refusal's own words. Never the record's line (#2528). */
export type ModelRefusal = Core.ModelRefusalWire;

/** A pending "back to the configured model" (server proto.ModelRestore): "next_start" — the idle headless process was
 *  closed (or none ran), so the next start asks for `to`. */
interface ModelRestoreView {
  state: "next_start" | (string & {});
}

type ModelRestore = WebView<Core.ModelRestoreWire, ModelRestoreView>;

/** Message provenance supplied by the assistant, not a group-chat member or a model role. */
interface MessageSourceView {
  kind: "conversation" | "patrol" | "followup" | "supervision" | "rollover" | (string & {});
}

export type MessageOrigin = Core.MessageOriginWire & {
  kind: "user" | "agent" | "schedule" | "supervision";
  transport: "direct" | "relay";
  visibility: "normal" | "internal";
  notify: "normal" | "silent";
};

export type MessageSource = WebView<Core.MessageSourceWire, MessageSourceView>;

/** What a message Persona wrote for the model is (AGENTS/protocol/protocol.md "Messages injected by Persona"). */
interface InjectedView extends Pick<DecisionResumedWire, "decisions"> {
  kind: "task_notice" | "followup" | "system" | (string & {});
  /** Supervision without a level is legacy triage; other injections remain informational. */
  level?: "info" | "triage" | "user";
}

export type Injected = WebView<Core.InjectedWire, InjectedView>;

interface DecodedItems {
  items: Item[];
  /** Local decoder rejected a row. No cursor in this batch is safe to commit. */
  invalidRows?: boolean;
}
export type ItemsPage = Omit<ItemsPageWire, "items"> & DecodedItems;
export type ItemsEvent = Omit<ItemsEventWire, "type" | "items"> & DecodedItems;

interface QuestionView {
  multi_select?: boolean;
  /** Missing or null for a question asked in free text (Codex request_user_input; a Go nil slice, #1573). */
  options?: { label: string; description?: string; action?: "defer" | (string & {}) }[] | null;
}

export type Question = WebView<Core.QuestionWire, QuestionView>;

export interface DialogOption {
  key: string;
  label: string;
  detail?: string;
  kind?: string;
  /** Ticked at the computer (a multi-select box), or an answered question's pick. */
  checked?: boolean;
  /** What is typed into the free-text field (kind "type_something"). */
  text?: string;
}

/** A terminal dialog as the hub reads it. A multi-select question (multi) is sent whole by its submit row ("Submit",
 *  or "Next" when another question follows); steps are the questions of its tab bar, review the tab that submits them. */
export interface ScreenDialog {
  header?: string;
  question?: string;
  detail?: string;
  options?: DialogOption[];
  rev?: string;
  multi?: boolean;
  question_dismissible?: boolean;
  submit?: string;
  steps?: { label: string; done: boolean }[];
  review?: boolean;
  incomplete?: boolean;
  /** A shell command's permission prompt (#5266): the command, the agent's words for it, the boxed warning as Claude
   *  Code words it and what it is about (risk "delete"), the countdown sentence, what it does when it runs out
   *  (deadline_action "deny" / "allow") and when (deadline_at, RFC 3339, the hub's clock). A hub before #5265 sends none. */
  command?: string;
  description?: string;
  warning?: string;
  risk?: string;
  deadline?: string;
  deadline_action?: string;
  deadline_at?: string;
}

/** What an MCP server asks for: a form (`requested_schema`, a JSON Schema subset) or a link to open (`url`). */
interface ElicitationView {
  mode: "form" | "url" | (string & {});
  message?: string;
  requested_schema?: Record<string, unknown>;
}

type Elicitation = WebView<Core.ElicitationWire, ElicitationView>;

/** Session.children: the sessions folded under one, counted by their own state (AGENTS/protocol/protocol.md "Session hierarchy"). */
type SessionChildren = Core.SessionChildrenWire;

/** The hub feature that says it has git/review (lib/session-review.ts). Here, not there, so the chat's check for it
 *  keeps session-review.ts off the first screen. */
export const REVIEW_FEATURE = "git_review";

interface ConnectionApprovalView {
  choices?: { hint: string; created: string; digest: string }[];
}

export type ConnectionApproval = WebView<Core.ConnectionApprovalWire, ConnectionApprovalView>;

interface InteractionView extends Omit<InteractionRefWire, "kind" | "created_at" | "expires_at" | "folded_as"> {
  connection?: ConnectionApproval;
  expires_at?: string;
  kind: "question" | "plan" | "permission" | "screen" | "elicitation";
  created_at?: string;
  questions?: Question[];
  tool_input?: Record<string, unknown>;
  /** Script asks opt into Markdown for their summary or question; absent and unknown values stay plain (#10857). */
  format?: "markdown" | (string & {});
  dialog?: ScreenDialog;
  /** Session.folded_as of the card's session (#5180): `"worker"` when a lead's worker asks, `"side"` when a side
   *  session does (#7944). */
  folded_as?: "worker" | "side";
  elicitation?: Elicitation;
  /** What a permission card needs filled in before it is approved (a password): such a card is never approved in one tap. */
  fields?: { key: string; label: string; secret?: boolean }[];
  always_scope?: "none" | "named" | "tool" | "directory" | "commands" | "saved" | (string & {});
  hook_route?: "ask_owner" | "ask_supervisor" | (string & {});
  /** Hub push-grading urgency ("P0" | "P1" | "P2"): absent defaults to P0. */
  push_level?: "P0" | "P1" | "P2" | (string & {});
  /** What the assistant filled in when it left the question to the user. */
  delegate?: Delegate;
}

export type Interaction = WebView<Core.InteractionWire, InteractionView>;

/** The assistant's context on a question it left to the user (Interaction.delegate). */
export type Delegate = Core.DelegateWire;

export interface TierContextReceipt {
  profile: string;
  tier: string;
  context_policy: import("./turn-model-wire").ContextPolicy;
}

export interface Launcher {
  speed?: string;
  context_policy?: import("./turn-model-wire").ContextPolicy;
  model_context_policies?: Record<string, import("./turn-model-wire").ContextPolicy>;
  harness?: HarnessCapabilities;
  name: string;
  /** A verified separate runtime channel, independent of ordinary Assistant support. */
  assistant?: boolean;
  /** A Persona-managed provider's name for people, any language (#5029), or a runtime's name for a provider it runs
   *  (#8261); absent for an rc alias or from an older hub. Show it through lib/provider-names.ts. */
  display_name?: string;
  model?: string;
  /** What it starts when not Claude Code ("codex"); agent_type: what the hub's machine config says it runs. */
  agent?: string;
  agent_type?: string;
  /** A Codex launcher the computer starts with no first message too; absent from an older computer, whose Codex
   *  starts need one. */
  prompt_optional?: boolean;
  /** The permission modes a start on a runtime's provider of another agent takes (#8261): its own approval
   *  (`default`, sent as no mode) and, where it has one, Full access. Such a launcher's start also takes only the efforts
   *  its model lists (lib/launcher-models.ts `effortChoices`). Absent: Claude Code's five, or none. */
  permission_modes?: string[];
  /** A Codex launcher the computer starts in a shell pane the user picked (Run agent here), keeping that pane when the
   *  start fails (#5504); absent from an older computer, where Run agent here offers Claude Code only. */
  run_here?: boolean;
  /** Where it starts the session when not in a terminal: "codex_app" (`codex-app`, the Codex App, #5726);
   *  lib/desktop-start.ts. Absent for every other one. */
  source?: string;
  /** How its last check or start went on the computer the list is for (GET /machines/{mid}/launchers,
   *  docs/server/launcher-health.md); absent: never checked, a failure too old to count, or an older hub. */
  health?: LauncherHealth;
}

/** Result of an explicit launcher check. Older nodes omit the diagnostic kind. */
export interface LauncherCheck {
  ok: boolean;
  kind?: string;
  error?: string;
}

/** A launcher's health record on one computer (#1643). */
interface LauncherHealth {
  /** ok | failing | repairing | blocked */
  state: string;
  /** Optional diagnostic shared with LauncherCheck. Unknown kinds are valid. */
  kind?: string;
  /** The redacted raw text of the failure. */
  error?: string;
  checked_at?: string;
}

/** The owner of the screen as their assistant knows them (GET /assistant `owner`, lib/owner.ts). `name` is in effect ("" for none) and
 *  `chosen` says whether one was ever saved in the app; `hue` is one they share with their assistant on every screen. */
export interface AssistantOwner {
  name: string;
  /** Where the person works, "" when they said none; a manager from before it sends none. */
  team?: string;
  /** A data URL; left out when there is none. */
  photo?: string;
  /** A data URL, "" for the selected look. Absent on managers without assistant photos. */
  assistant_photo?: string;
  hue: string;
  chosen: boolean;
}

export interface AssistantInfo {
  /** The manager that answered, including the default whose request carried no manager header. */
  manager?: string;
  /** Left out by a manager from before it. */
  owner?: AssistantOwner;
  machine_id: string;
  main_machine_id?: string;
  launcher?: string;
  cwd?: string;
  main?: string;
  timezone?: string;
  notes?: string;
  notes_effective?: string;
  /** "Fold background rounds" in effect (#4314); absent from an older hub, which means on. */
  main_background_folded?: boolean;
  conversations: Session[];
}

/** What the main chat runs on: its launcher, model and effort ("" for the launcher's default) and its computer. */
export interface MainModelSnapshot {
  launcher: string;
  model: string;
  effort: string;
  machine_id: string;
}

/** GET /assistant/recovery: the main chat's setup now, the last one it answered on (`at`: when), a change not yet
 *  confirmed to work (`probation`), and whether POST /assistant/recovery/revert has a setup to go back to. */
export interface MainRecovery {
  current: MainModelSnapshot;
  last_known_good: (MainModelSnapshot & { at: string }) | null;
  probation: { key: string; since: string } | null;
  can_revert: boolean;
}

export interface MetricPoint {
  t: number;
  cpu?: number;
  load?: number;
  mem?: number;
  /** Network history, bytes per second. */
  rx?: number;
  tx?: number;
  gap?: boolean;
}

export interface MachineMetrics {
  machine_id: string;
  online: boolean;
  system?: Machine["system"];
  latest?: { t: number; cpu?: number; load?: number; mem_used?: number; mem_total?: number; net_rx?: number; net_tx?: number; disk_used?: number; disk_total?: number; battery_percent?: number; battery_charging?: boolean; temp_c?: number };
  points: MetricPoint[];
  /** Its tokens: absent from an older hub, or when its node never reported usage. */
  usage?: UsageCard;
}

/** What a working Claude's status line says right now (hub `live` push, feature `session_live`; AGENTS/protocol/protocol.md
 *  "Live status"): read off its pane about once a second while someone watches. Absent fields: the line did not say. */
export type SessionLive = Core.SessionLiveWire;

/** The hub's `live` push: `live` null or absent means the turn is over (or it is no longer read). */
export interface LiveEvent {
  type: "live";
  machine_id: string;
  session_id: string;
  live?: SessionLive | null;
}

/** One of Session.undelivered: an owner's message kept after it could not go in (proto.UndeliveredMessage). */
interface UndeliveredMessageView {
  /** waiting: sent again by itself; failed: it gave up (Retry / Delete). */
  state: "waiting" | "failed";
}

export type UndeliveredMessage = WebView<Core.UndeliveredMessageWire, UndeliveredMessageView>;

export interface KnowledgeStoreStatus {
  mode: "local" | "remote" | "";
  mounted: boolean;
  git_repo: boolean;
  branch: string;
  sync: string;
  documents: number;
  chunks: number;
  revision: string;
}

/** One of the owner's standing rules (GET /assistant/knowledge/rules): the sentence, "global", "dispatch" or "repo:<id>", since
 *  when, and the owner's words or answers behind it. */
export interface KnowledgeRule {
  page: string;
  rule: string;
  applies_to: string;
  since?: string;
  until?: string;
  quotes?: string[];
  disputed?: string[];
}

/** The rules in force, and those ended or past their date, which can be restored. */
export interface KnowledgeRules {
  rules: KnowledgeRule[];
  ended: KnowledgeRule[];
  cleared_disputed?: string[];
}

/** One knowledge page as the app reader displays it (GET /assistant/knowledge/page?ref=…). */
export interface KnowledgePage {
  ref: string;
  title: string;
  summary?: string;
  domain?: string;
  category?: string;
  kind?: string;
  last_confirmed?: string;
  text: string;
}

/** Causal position of a complete live-text observation. */
export interface LiveAnchor extends Required<Pick<SessionTextPatch, "turn" | "rev">> {
  nativeInputID?: SessionTextPatch["native_input_id"];
  clientMessageID?: SessionTextPatch["client_msg_id"];
  inputSeq?: SessionTextPatch["input_seq"];
}

/** Tagged live observations. An absent phase uses the existing answer stream. */
export type LiveTextPhase = "thinking";

/** Optional presentation data published by the node's model catalog. */
export interface ModelCatalogEntry {
  speeds?: string[];
  family?: string;
  secondary?: boolean;
  variants?: Record<string, string>;
  series?: { key: string; label: string; version: number[]; rank?: number };
}

export interface TaskConditions {
  watches?: ConditionWatch[];
  leases?: ResourceLease[];
}

export interface ConditionWatch {
  id: string;
  kind: string;
  state: string;
  observation?: string;
  state_hash?: string;
  deadline: string;
}

export interface ResourceLease {
  id: string;
  key: string;
  mode: string;
  state: string;
  session_id: string;
  todo_id?: string;
  expires_at?: string;
  position?: number;
  fence?: number;
}

export type { ExecutionPause } from "./supervision";

export type * from "./channel-types";

export type * from "./a2a-types";

// ---- external decisions (server/internal/assistant/decisions types.go): what a source asks the owner to decide ----

export interface DecisionAction {
  id: string;
  label: string;
  style?: "primary" | "secondary" | "danger" | "quiet";
  /** answer: the pick is the owner's answer to a question Persona queued itself (source persona.internal). */
  on_pick: "relay_main" | "snooze" | "dismiss" | "answer";
  confirm?: boolean;
  snooze_seconds?: number;
}

export interface DecisionCard {
  source_label?: string;
  category?: string;
  risk_level?: "" | "low" | "medium" | "high";
  title: string;
  summary?: string;
  facts?: { k: string; v: string }[];
  deep_link?: string;
  recommend?: string;
  actions: DecisionAction[];
}

export interface ExternalDecision extends DecisionRefWire {
  card: DecisionCard;
  action_id?: string;
  custom_text?: string;
  note?: string;
  snooze_until?: string;
  resolved_at?: string;
  outcome_summary?: string;
  evidence?: { kind?: string; note: string; url?: string }[];
  closed_at?: string;
  withdraw_resolution?: string;
  resume_status?: string;
  resume_target?: string;
  resumed_at?: string;
  created_at: string;
  updated_at: string;
  /** The shared chat this decision belongs to (lib/rooms.ts). */
  room_id?: string;
}

/** A person of a shared chat and their assistant (assistantwire.RoomPerson). `look` is one of the eight faces ("" and anything else
 *  unknown: the butler). Both photos are hashes for the room's photo route. */
export interface RoomPerson {
  human_mention?: string;
  away?: boolean;
  side: string;
  name: string;
  assistant: string;
  hue: string;
  look?: string;
  photo?: string;
  assistant_photo?: string;
  /** Their team, in their own words. */
  team?: string;
  /** Out of the group: they stay here, because the lines they wrote show who wrote them. */
  left?: boolean;
}

/** A chat shared with a colleague (assistantwire.RoomRow): the row of kind "room". A state a newer version writes is kept. */
export interface RoomPrompt { line: string; text: string; if_yes?: string; at: string }

export interface RoomRow {
  attachments?: boolean;
  tasks_ready?: boolean;
  active_tasks?: number;
  calls?: boolean;
  prompts?: RoomPrompt[];
  paused?: string;
  id: string;
  state: "invited" | "comparing" | "open" | "closed";
  /** My side. */
  me: string;
  /** A group's name; a chat of two has none. */
  name?: string;
  /** The side that keeps the room; a manager from before groups says none. */
  host?: string;
  /** A chat of two: the other side's version knows groups. */
  groups?: boolean;
  /** The room's sides, me first and then in the host's order; who left a group stays. */
  people: RoomPerson[];
  /** The four words, while comparing. */
  words?: string[];
  /** The sides whose owner said that the words are the same. */
  agreed?: string[];
  closed_by?: "me" | "them";
  expires_at?: string;
  /** The owner's choice for this room. An open room advertises the inherited mode separately. */
  permission_mode?: string;
  default_permission_mode?: string;
  /** My assistant's conversation for this chat, once it is there. */
  session?: { machine_id: string; session_id: string };
  /** Grows with every change of what its lines say. */
  rev: number;
  /** The last line, else when it opened. */
  at: string;
  /** Lines of others after what I have seen. */
  unread: number;
  last_read_seq?: number;
  /** What an assistant is at: thinking, checking, writing, asking. */
  now?: { side: string; doing: string; answers?: string }[];
  away_since?: string;
  muted?: boolean;
}

/** One side's answer to a question (assistantwire.RoomAskAnswer); `person`: its owner said so. */
export interface RoomAnswer {
  side: string;
  yes: boolean;
  note?: string;
  person?: boolean;
  at: string;
}

/** What holds of a question (assistantwire.RoomAskState): the newest answer of each side asked that has answered, the sides
 *  that have not, whether it is over, and whether everybody said yes to something that then holds. */
export interface RoomAskState {
  answers: RoomAnswer[];
  missing: string[];
  over: boolean;
  agreed: boolean;
}

/** What was agreed last in a group, with the cards that came of it (assistantwire.RoomTop). */
export interface RoomTop {
  /** The line that asked. */
  ask: string;
  text: string;
  at: string;
  /** Those still open, oldest first. */
  cards: { card: string; title: string; state: string; side: string }[];
  done: number;
  all: number;
}

export interface RoomAttachment { name: string; mime: string; size: number }
export interface RoomTaskActor { side: string; kind: "assistant" | "human" }
export interface RoomTaskLink { label: string; url: string }
export interface RoomTaskStep {
  /** Owner detail only. Never copied into a public move. */
  local_todo_id?: string;
  step_id: string;
  version: number;
  public_title: string;
  state: "waiting" | "working" | "blocked" | "done" | "withdrawn" | (string & {});
}
export interface RoomTaskAction {
  op: "create" | "join" | "handoff" | "wait_human" | "block" | "cancel" | "done" | "update" | "step" | (string & {});
  room_task_id: string;
  answers?: string;
  text?: string;
  links?: RoomTaskLink[];
  if_rev?: number;
  if_updated_seq?: number;
  title?: string;
  goal?: string;
  acceptance?: string;
  to?: RoomTaskActor;
  human_reply?: string;
  step_id?: string;
  step?: RoomTaskStep;
}
export interface RoomTaskStepView extends RoomTaskStep { side: string; updated_seq: number }
export interface RoomTaskSummary {
  /** Local delivery and call state, independent of the shared goal. */
  sync_status?: "synced" | "syncing" | "failed";
  last_synced_at?: string;
  delivery_error?: string;
  exchange_line_id?: string;
  exchange_repeated?: boolean;
  exchange_stopped?: boolean;
  room_task_id: string;
  creator_side: string;
  title: string;
  goal: string;
  acceptance: string;
  state: "open" | "in_progress" | "waiting_peer" | "waiting_human" | "blocked" | "done" | "cancelled" | (string & {});
  next_actor?: RoomTaskActor;
  next_action?: string;
  rev: number;
  updated_seq: number;
  steps: RoomTaskStepView[];
  result?: string;
  read_only?: boolean;
}
export interface RoomTaskPage { as_of_seq: number; next?: number; more: boolean; complete: boolean }
export interface RoomTaskList extends RoomTaskPage { tasks: RoomTaskSummary[] }
export interface RoomTaskDetail extends RoomTaskPage { task: RoomTaskSummary; history: RoomLine[] }
export type RoomExchangeAction = "stop_exchange" | "resume_exchange";

/** An active group in the reaction row for one message. */
export interface ReactionGroup { emoji: string; actors: string[] }

/** One line of a shared chat as its owner reads it (assistantwire.RoomLineView). `kind` is said, task, event or ask, or one a
 *  newer version writes. `held` says why a line of ours has not left: five_seconds, for_assistant, private or secret. */
export interface RoomLine {
  reply_to?: string;
  human_mentions?: string[];
  room_task?: RoomTaskSummary;
  exchange_repeated?: boolean;
  exchange_stopped?: boolean;
  id: string;
  seq?: number;
  kind: string;
  side: string;
  assistant?: boolean;
  at: string;
  body: Record<string, unknown> & { answers?: string; attachments?: RoomAttachment[]; outcome?: string; room_task_id?: string };
  held?: string;
  leaves_at?: string;
  todo_id?: string;
  /** On a line that asks: what holds of its question. */
  ask?: RoomAskState;
}

/** The hub supplies one ordered cursor per answering manager. */
export interface TodoRows {
  manager: string;
  base?: string;
  revision: string;
  order: string[];
}

export type EntityReferenceKind = "todo" | "agent" | "decision" | "plan";

export interface EntityReferenceQuery {
  kind: EntityReferenceKind;
  raw: string;
  machine?: string;
}

export interface EntityReferenceCandidate {
  kind: EntityReferenceKind;
  id: string;
  machine_id?: string;
  machine_name?: string;
  title?: string;
  status?: string;
  archived?: boolean;
  offline?: boolean;
  done?: boolean;
  conversation_id?: string;
  todo_id?: string;
  todo_ids?: string[];
  updated_at?: string;
}

export interface EntityReferenceResult {
  kind: EntityReferenceKind;
  raw: string;
  machine?: string;
  status: "unique" | "ambiguous" | "not_found";
  complete: boolean;
  match?: EntityReferenceCandidate;
  candidates?: EntityReferenceCandidate[];
}

export interface EntityReferencesResolveResponse {
  results: EntityReferenceResult[];
}

/** The browser preferences every app follows (GET / PUT /api/v1/ui/prefs and the `ui_prefs` event, feature
 *  `ui_prefs_v1`; server/internal/assistantwire/ui_prefs.go). A field left out is not set: each app uses its default. */
export interface UIPrefs {
  theme?: "system" | "light" | "dark";
  terminal?: { font_size?: number; cursor_style?: string; cursor_blink?: boolean; wrap?: boolean; appearance?: string; key_bar?: boolean };
  layout?: { sidebar_collapsed?: boolean; sidebar_width?: number; panel_width?: number };
  diff?: { mode?: string; whitespace?: boolean; code_wrap?: boolean };
  lists?: { todos_grouping?: string; machines_view?: string };
  model_favorites?: { agent?: UIModelFavorite[]; assistant?: UIModelFavorite[] };
}

export interface UIModelFavorite {
  uid: string;
  provider: string;
  model: string;
  effort?: string;
  fast?: boolean;
  speed?: string;
}

/** The stored document: revision 0 and no prefs until one is saved. */
export interface UIPrefsDoc {
  revision: number;
  prefs: UIPrefs;
  updated_at?: string;
}

/** Settings › Wiring (server/internal/assistantwire/wiring.go): what the owner's Agents have wired up, read only, under
 *  hello feature `settings_wiring_v1`. Null and unobserved values are not zero. */
export type WiringSection = "tools" | "hooks" | "inbox";

export interface WiringLink { type: "brick" | "section" | "inbox" | "node"; id?: string }

export interface WiringNodeRef { id: string; name: string; last_observed_at?: string }

export type AndroidState = "ready" | "locked" | "unauthorized" | "unplugged" | "missing_adb" | "missing_runtime" | (string & {});

export interface MachineAndroid {
  enabled: boolean;
  ready: boolean;
  state?: AndroidState;
  model?: string;
  connection?: string;
  locked?: boolean;
  authorized?: boolean;
  note?: string;
}

export interface WiringAndroidStatus {
  source_id: string;
  machines: string[];
  statuses: Record<string, MachineAndroid>;
}

export interface WiringActivation {
  activation_state: "active" | "inactive" | "awaiting_approval" | "definition_changed";
  active_revision?: number;
  pending_revision?: number;
  paused?: boolean;
}

export interface WiringCounts { total: number; exceptions: number; regular: number; inactive: number }

/** One row of any collection; the facts of its `kind` are beside the common ones. */
export interface WiringRow {
  id: string;
  kind: "tool_source" | "hook" | "inbox_rule" | "channel_plugin" | "inbox_connector" | "http_ingest" | "role" | "node";
  title: string;
  name?: string;
  summary?: string;
  enabled: boolean;
  paused?: boolean;
  pausable?: boolean;
  state: string;
  origin?: string;
  author?: string;
  exception_reason?: string;
  partition?: "exception" | "regular" | "inactive";
  links?: WiringLink[];
  activation_state?: WiringActivation["activation_state"];
  active_revision?: number;
  pending_revision?: number;
  coverage?: "observed" | "partial" | "unobserved";
  last_observed_at?: string;
  rule_id?: string;
  eager_bytes?: number;
  // tool_source
  server_id?: string;
  transport?: "builtin" | "connector" | "extension" | "stdio" | "script" | "streamable-http" | "streamable_http" | "";
  run_on?: "manager" | "computers";
  machines?: string[];
  machine_scope?: "source_machine" | "all";
  configurable_by_machine?: boolean;
  health?: string;
  secret_isolated?: boolean;
  eager?: number;
  lazy?: number;
  off?: number;
  ask?: number;
  overrides?: number;
  // hook
  event?: string;
  plane?: "node" | "manager";
  mode?: "gate" | "observe";
  handler?: "declarative" | "command" | "http" | "extension" | "agent";
  action?: string;
  closed?: boolean; // stopped by the breaker, and still refusing what it matches
  hits_since_start?: number;
  runs_since_start?: number;
  blocked_since_start?: number;
  last_hit_at?: string;
  counter_window?: "since_start" | "retained";
  // inbox_rule
  sources?: string[];
  group?: "gate" | "consume";
  delivered?: number;
  waiting?: number;
  uncertain?: number;
  failed?: number;
  gated?: number;
  // ways in
  class?: "chat_plugins" | "connectors" | "http_push";
  source?: string;
  toggle?: WiringToggle;
  trust_self_reported?: boolean;
  rules_count?: number;
  direct_main?: boolean;
  received?: number;
  last_event_at?: string;
  // role / node
  lazy_count?: number;
  overflow_count?: number;
  online?: boolean;
}

export interface WiringToggle { extension: string; point: string; id: string }

export interface WiringList {
  name: "sources" | "hooks" | "flows" | "roles" | "nodes" | "channels" | "repositories";
  counts: WiringCounts;
  exceptions?: WiringRow[];
  items?: WiringRow[];
  page: number;
  total_pages: number;
  has_more: boolean;
  next_cursor?: string;
  reset?: boolean;
}

export interface WiringRole {
  kind: string;
  role: string;
  launcher?: string;
  scope: "discovery";
  eager_bytes: number;
  lazy_count: number;
  budget_bytes?: number;
  budget_kind?: "agy_declarations";
  budget_applies: boolean;
  overflow: string[];
  overflow_count: number;
  token_status: "unobserved" | "estimated" | "observed";
  server_summaries: WiringRow[];
}

export interface WiringFlowSnapshot { since: string; received: number; muted: number; waiting: number; delivered: number; attention: number; unrouted: number }

export interface WiringRunSummary {
  rule_id: string;
  item_id: string;
  version: string;
  run_id?: string;
  state: "pending" | "running" | "delivered" | "failed" | "uncertain" | "skipped";
  reason?: string;
  outcome?: string;
  ref?: string;
  error?: string;
  not_before: string;
  created_at: string;
  finished_at?: string;
}

export interface WiringInbox {
  flow?: WiringFlowSnapshot;
  window: "24h";
  uncertain_open?: number;
  next_flush_at?: string;
  settled_days: number;
  attention_days: number;
  source?: string;
  groups: { class: NonNullable<WiringRow["class"]>; count: number; attention?: number }[];
  channels?: WiringRow[];
  flows: WiringRow[];
  coverage: { flow: "observed" | "unobserved"; channels: "observed" | "unobserved" };
}

export interface Wiring {
  section: WiringSection;
  revision: string;
  policy_revision: number;
  declaration_revision: string;
  started_at: string;
  floor: string[];
  kernel_invariants: string[];
  capabilities: { dry_run: boolean; global_hook_pause: boolean; hook_pause_scope?: ("manager" | "extensions" | "computers")[]; inbox_retry: boolean };
  alerts: {
    tripped_hooks: number | null;
    offline_nodes: number | null;
    uncertain_inbox: number | null;
    overflow_roles: number | null;
    all_hooks_paused: boolean | null;
    awaiting_approval: number | null;
    definition_changed: number | null;
  };
  exceptions: { kind: string; count: number; links: WiringLink[] }[];
  launchers: { name: string; capability: string; capability_status: "confirmed" | "absent" | "unobserved"; observed_at?: string }[];
  nodes: { total: number; online: number; offline: number; offline_list: WiringNodeRef[] };
  rules: { coverage: "observed" | "unobserved" };
  config_error?: string;
  policy?: WiringActivation;
  tools?: { kind: string; role?: string; role_options: { kind: string }[]; roles: WiringRole[] };
  hooks?: { phase: string; phase_counts: Record<string, number> };
  inbox?: WiringInbox;
  list: WiringList;
}

export interface WiringTool { name: string; exposure: "eager" | "lazy" | "off"; approval: "allow" | "ask"; floor?: boolean; override?: boolean; overflow?: boolean; bytes?: number }

export interface WiringBrick {
  row: WiringRow;
  tools?: { kind: string; items: WiringTool[]; total: number; folded_lazy_count: number; page: number; total_pages: number };
  hook?: { event: string; plane: string; mode: string; origin_file: string; raw_declaration: string; declaration_truncated?: boolean; recent: WiringTraceRow[] };
  flow?: { runs: WiringRunSummary[] };
}

export interface WiringTraceRow {
  seq: number;
  at: string;
  domain: "tool" | "hook" | "inbox" | "a2a" | "wiring";
  source_id?: string;
  event: string;
  plane: string;
  policy_revision?: number;
  stage: string;
  rule_id?: string;
  brick_id?: string;
  session?: string;
  causation_id?: string;
  invocation_id?: string;
  receipt_id?: string;
  duration_ms?: number;
  outcome: string;
}

export interface WiringTrace {
  items: WiringTraceRow[];
  next_cursor?: string;
  coverage: {
    started_at: string;
    ring_wrapped: boolean;
    restarted: boolean;
    offline_nodes: WiringNodeRef[];
    offline_count: number;
    earliest_seq: number;
    newest_seq: number;
    resnapshot_required: boolean;
    unobserved: string[];
  };
}

export type WiringPauseRequest =
  | {
    target: "hook" | "source" | "all_hooks";
    id?: string;
    paused: boolean;
    machine_id?: never;
    enabled?: never;
  }
  | {
    target: "source_machine";
    id: string;
    machine_id: string;
    enabled: boolean;
    paused?: never;
  };

export interface WiringPauseResult {
  target: string;
  id?: string;
  paused: boolean;
  activation_state?: string;
  all_hooks_paused: boolean;
  machines?: string[];
}

export interface WiringSourceReloadResult { id: string; tools: string[] }

export interface WiringValidationIssue { path: string; issue: string; expected?: string; example?: string }

export interface WiringValidationReport { key: string; valid: boolean; issues: WiringValidationIssue[] }

export type WiringPreflightRequest = { mcp_import: unknown } | { lego_bundle: unknown };

export interface WiringDryRunRequest {
  event?: string;
  rule_id?: string;
  tool_name?: string;
  tool_kind?: string;
  command?: string;
  path?: string;
  cwd?: string;
  role?: string;
  harness?: string;
  signal_kind?: string;
  mcp_import?: unknown;
  lego_bundle?: unknown;
}

export interface WiringDryRun {
  event: string;
  plane: string;
  matches: { id: string; rule_id: string; title: string; order: number; handler: string; action?: string; failure_policy?: string; would_execute_handler?: string; paused?: boolean }[];
  evaluated: number;
  invalid: string[];
  all_hooks_paused: boolean;
  unobserved: string[];
  executed: false;
  validation?: WiringValidationReport;
  preview?: unknown;
}
