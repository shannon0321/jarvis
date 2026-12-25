// The assistant's scheduled tasks (AGENTS/protocol/protocol.md `/assistant/tasks`): the wire types,
// how a task is said in words (the iOS app's AssistantScheduleText, except that a daily rule's time is 24-hour here, as
// its next run is; iOS still writes it in 12-hour time, #7499), what the editor checks, and the body it saves.
// Pure functions of their arguments (`now` passed in), so they are tested without a DOM.
import { formatDate, t } from "../i18n";
import { sessionIdPrefix, sessionTitle } from "./format";
import { launcherTitle, type Named } from "./provider-names";
import type { Route } from "./router";
import { splitComposerDraft } from "./skill-mentions";
import type { Session } from "./types";

export type Repeat = "once" | "daily" | "interval" | "cron";

/** With "asked", direct Agent runs notify on a report or final reply. */
export type Push = "" | "asked";

/** "When done, put it in the Inbox": "" nothing, "every" a row after every run. */
export type InboxMode = "" | "every";

/** The hub feature that says it takes Task.inbox; without it the editor leaves the setting out. */
export const TASK_INBOX_FEATURE = "task_inbox";

/** The hub feature that says it takes Task.push; without it the editor leaves the setting out. */
export const TASK_PUSH_FEATURE = "task_push";

/** The hub feature that says it runs cron tasks (repeat "cron", Task.cron, GET /assistant/tasks/cron). */
export const TASK_CRON_FEATURE = "task_cron";

/** The hub feature that lets scheduled tasks bind directly to a coding Agent (reuse_agent / new_agent). */
export const TASK_AGENT_TARGET_FEATURE = "task_agent_target";

export type TargetMode = "assistant" | "reuse_agent" | "new_agent";

export type AgentBusyPolicy = "skip" | "queue";

export interface AgentTarget {
  mode: "reuse_agent" | "new_agent";
  machine_id: string;
  session_id?: string;
  cwd?: string;
  launcher?: string;
  model?: string;
  effort?: string;
  tier?: string;
  if_busy?: AgentBusyPolicy;
  // View-only enrichment filled by the hub:
  machine_name?: string;
  session_title?: string;
  session_agent?: string;
  session_state?: string;
}

/** A new cron task's expression: 09:00 on weekdays. */
const DEFAULT_CRON = "0 9 * * 1-5";

/** The editor's quick picks for "Cron". */
export const CRON_EXAMPLES = [
  { cron: "*/30 9-18 * * 1-5", label: t("lib-routines.cron_example_work_hours") },
  { cron: "0 9 * * 1-5", label: t("lib-routines.cron_example_weekdays") },
  { cron: "0 10 1 * *", label: t("lib-routines.cron_example_monthly") },
];

/** GET /assistant/tasks/cron: the expression as the hub stores it, in words ("" when it has none), the user's time zone and the next runs. */
export interface CronPreview {
  cron: string;
  text: string;
  timezone: string;
  next_runs: string[] | null;
}

export interface TaskExecution {
  machine_id: string;
  launcher: string;
  agent?: string;
  model?: string;
  effort?: string;
  runtime?: string;
  cwd?: string;
  permission_mode?: string;
  fingerprint?: string;
}

export interface Task {
  id: string;
  title: string;
  /** The task's mark in the list (TaskIcon), set by a template, the assistant's scheduling tools or a default routine;
   *  absent, or one this page does not know, shows its repeat (taskMark). */
  icon?: string;
  prompt: string;
  /** The task owns explicit picker selections. Unmarked prompt text stays literal. */
  prompt_selections?: boolean;
  repeat: Repeat;
  fresh_each_run?: boolean;
  state_note?: { text: string; revision: number; updated_at: string };
  /** once: when; interval: the next run. */
  at?: string;
  /** daily: "HH:MM" in the user's time zone. */
  time?: string;
  /** daily: 1 = Monday … 7 = Sunday; empty = every day. */
  weekdays?: number[] | null;
  every_minutes?: number;
  /** cron: "minute hour day-of-month month day-of-week" (or @daily…) in the user's time zone. */
  cron?: string;
  /** cron, from the hub: the expression in words in the app's language ("" when it has none) and its next runs. */
  cron_text?: string;
  next_runs?: string[] | null;
  enabled: boolean;
  machine_id?: string;
  /** A conversation runs go into ("Continue the original chat"); empty = the task's own one. */
  session_id?: string;
  launcher?: string;
  model?: string;
  model_revision?: number;
  execution_machine_id?: string;
  cwd?: string;
  execution?: TaskExecution;
  execution_error?: string;
  run_execution?: TaskExecution;
  permission_mode?: string;
  effort?: string;
  /** "Push when done" (hubs with task_push). Assistant routines use ordinary turn delivery. */
  push?: Push;
  /** "When done, put it in the Inbox" (hubs with the task_inbox feature); independent of push. */
  inbox?: InboxMode;
  /** Optional end time (RFC 3339). After it, a daily or interval task turns itself off. Ignored for once; omitted when unset. */
  until?: string;
  created_by?: string;
  created_at?: string;
  last_run?: string;
  last_session_id?: string;
  last_status?: string;
  last_error?: string;
  next_run?: string;
  /** Its run that is starting, running or waiting to be retried. */
  active_run?: Run;
  /** Permission for this manager's viewer to select or cancel a schedule skip. */
  can_skip_next?: boolean;
  /** The exact occurrence selected to skip by the owner. */
  skip_next_at?: string;
  /** Distinguishes two successive skip requests for the same occurrence. */
  skip_next_token?: string;
  run_machine_id?: string;
  run_session_id?: string;
  run_launcher?: string;
  /** Direct coding-Agent execution target (reuse_agent / new_agent); absent/null runs in an Assistant chat. */
  agent_target?: AgentTarget | null;
}

export interface Run {
  conversation?: "source" | "resumed" | "new";
  conversation_reason?: string;
  target_mode?: "reuse_agent" | "new_agent";
  compatibility_fallback?: "legacy_task_execution";
  execution?: TaskExecution;
  id: string;
  kind: string;
  ref_id: string;
  title: string;
  due: string;
  at: string;
  /** Already "ok" while the run is going: `phase` says whether that is its outcome. */
  status: string;
  /** Where a run that has not ended stands; absent once `status` is its outcome. */
  phase?: string;
  /** When this failed run goes once more by itself. */
  retry_at?: string;
  error?: string;
  manual?: boolean;
  owner_skipped?: boolean;
  machine_id?: string;
  session_id?: string;
}

/** Where a run went: its computer and conversation, as the run, the task or the hub's answer to "Run now" names them. */
export type RunPlace = Pick<Run, "machine_id" | "session_id">;

/** The page of the conversation a run went into. Main when the run names none; Main's own address leads there too. */
export function runRoute({ machine_id: mid, session_id: sid }: RunPlace): Route {
  return mid && sid ? { name: "session", mid, sid } : { name: "persona" };
}

/** Monday … Sunday, short (the editor's day buttons, "every Mon, Wed"). */
export const DAY_NAMES = t("lib-routines.day_names").split(",");
export const WORKDAYS = [1, 2, 3, 4, 5];
export const WEEKEND = [6, 7];
const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/;
export const MIN_EVERY = 5;
export const MAX_EVERY = 7 * 24 * 60;
/** Quick picks for "Interval". */
export const INTERVALS = [15, 30, 60, 120, 360, 1440];

const GO_ZERO = Date.parse("0001-01-01T00:00:00Z");

/** A time the hub sent, or null: empty, unparsable, or Go's zero time ("0001-01-01T00:00:00Z"). */
export function parseTime(iso?: string | null): Date | null {
  if (!iso) return null;
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return null;
  const d = new Date(t);
  return d.getUTCFullYear() < 2000 ? null : d;
}

/** Monday = 1 … Sunday = 7. */
function isoDay(d: Date): number {
  return ((d.getDay() + 6) % 7) + 1;
}

function startOfDay(d: Date): number {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
}

/** Calendar days from `now` to `d` (negative: before). */
function daysBetween(now: Date, d: Date): number {
  return Math.round((startOfDay(d) - startOfDay(now)) / 86_400_000);
}

/** 1…7, unique, sorted; all seven (or none) is []: every day. */
export function normalizeDays(days?: number[] | null): number[] {
  const s = [...new Set((days ?? []).filter((d) => Number.isInteger(d) && d >= 1 && d <= 7))].sort((a, b) => a - b);
  return s.length === 7 ? [] : s;
}

/** "Every day" / "Weekdays" / "Weekends" / "Every Mon, Wed, Fri". */
export function repeatsLabel(days?: number[] | null): string {
  const d = normalizeDays(days);
  if (d.length === 0) return t("lib-routines.every_day");
  if (d.join() === WORKDAYS.join()) return t("lib-routines.workdays");
  if (d.join() === WEEKEND.join()) return t("lib-routines.weekend");
  return t("lib-routines.weekly", { days: d.map((x) => DAY_NAMES[x - 1]).join(t("lib-routines.day_separator")) });
}

/** "17:05": the one way this page writes a time of day, 24-hour in every language, as its next and last runs, Up next,
 *  the run history and the hub's cron words do; a daily rule written in 12-hour time beside a 24-hour next run made the
 *  same moment read two ways on one card. */
function clock(h: number, m: number): string {
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}`;
}

/** A daily task's "HH:MM" as hm() writes a moment: "09:00", "21:30"; anything that is not HH:MM as it came. */
export function clockLabel(hhmm?: string): string {
  if (!hhmm || !HHMM.test(hhmm)) return hhmm ?? "";
  const [h, m] = hhmm.split(":").map(Number);
  return clock(h, m);
}

/** "Every 30 minutes" / "Every 2 hours" / "Every 1 hour 30 minutes" / "Every day" / "Every 2 days". */
export function everyLabel(minutes: number): string {
  if (minutes < 60) return t("lib-routines.every_minutes", { count: minutes });
  if (minutes % 1440 === 0) return minutes === 1440 ? t("lib-routines.every_day") : t("lib-routines.every_days", { count: minutes / 1440 });
  const h = Math.floor(minutes / 60), m = minutes % 60;
  return m ? t("lib-routines.every_hours_minutes", { hours: h, minutes: m }) : t("lib-routines.every_hours", { count: h });
}

/** "17:05", always 24-hour (clock). */
export function hm(d: Date): string {
  return clock(d.getHours(), d.getMinutes());
}

/** The day part of a moment: "Today" / "Tomorrow" / "Yesterday" / "Wed" (within a week) / "Nov 2". */
export function dayLabel(d: Date, now: Date): string {
  const n = daysBetween(now, d);
  if (n === 0) return t("lib-routines.today");
  if (n === 1) return t("lib-routines.tomorrow");
  if (n === -1) return t("lib-routines.yesterday");
  if (Math.abs(n) < 7) return t("lib-routines.weekday", { day: DAY_NAMES[isoDay(d) - 1] });
  return formatDate(d, { month: "short", day: "numeric" });
}

/** "Today 15:30" / "Tomorrow 09:00" / "Wed 09:00" / "Nov 2 09:00". */
export function momentLabel(d: Date, now: Date): string {
  return `${dayLabel(d, now)} ${hm(d)}`;
}

/** A future moment, roughly: "Right away" / "in 25 minutes" / "in 2 hours" / "in 1 hour 30 minutes" / "in 3 days"; "Past due" in the past. */
export function untilLabel(d: Date, now: Date): string {
  const s = (d.getTime() - now.getTime()) / 1000;
  if (s < 60) return s < -60 ? t("lib-routines.past_due") : t("lib-routines.right_away");
  if (s < 3600) return t("lib-routines.in_minutes", { count: Math.floor(s / 60) });
  if (s < 86400) {
    const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60);
    return h < 3 && m >= 10 ? t("lib-routines.in_hours_minutes", { hours: h, minutes: m }) : t("lib-routines.in_hours", { count: h });
  }
  return t("lib-routines.in_days", { count: Math.max(daysBetween(now, d), 1) });
}

/** Its title, the first line of the visible prompt, or a label for its schedule type. */
export function taskTitle(task: Pick<Task, "title" | "prompt" | "prompt_selections" | "repeat">): string {
  if (task.title?.trim()) return task.title.trim();
  const prompt = task.prompt ?? "";
  const text = task.prompt_selections ? splitComposerDraft(prompt, true).text : prompt;
  const first = text.split("\n").find((l) => l.trim()) ?? "";
  return first.trim() || (task.repeat === "once" ? t("lib-routines.scheduled_follow_up") : t("lib-routines.scheduled_task"));
}

/** The rule in words: "Every weekday at 09:00" / "Every 30 minutes" / "Once · New chat" / "0 10 1 * * · At 10:00, on day 1 of the month"
 *  (a cron task's expression first, so a one-line row always shows it). */
export function ruleText(task: Task): string {
  if (task.repeat === "interval") return everyLabel(task.every_minutes ?? 0);
  if (task.repeat === "cron") {
    const cron = task.cron ?? "";
    return task.cron_text ? t("lib-routines.rule_cron_text", { text: task.cron_text, cron }) : t("lib-routines.rule_cron", { cron });
  }
  if (task.repeat === "once") {
    if (task.agent_target) return t("lib-routines.once_agent");
    return task.session_id ? t("lib-routines.once_same_chat") : t("lib-routines.once_new_chat");
  }
  const d = normalizeDays(task.weekdays);
  const days = d.length === 0 ? t("lib-routines.every_day") : d.join() === WORKDAYS.join() ? t("lib-routines.every_workday") : d.join() === WEEKEND.join() ? t("lib-routines.every_weekend") : repeatsLabel(d);
  return t("lib-routines.rule_daily", { days, time: clockLabel(task.time) });
}

/** When it runs next, or null when it is switched off or does not run again. */
export function nextRun(t: Task): Date | null {
  return t.enabled ? parseTime(t.next_run ?? t.at) : null;
}

export type SkipNextTarget = { at: string; time: Date } & ({ cancel: false; token?: never } | { cancel: true; token: string });

/** Keep the server's timestamp intact for the compare-and-write request, including its fractional seconds. */
export function skipNextTarget(task: Task): SkipNextTarget | undefined {
  if (!task.enabled || task.repeat === "once") return;
  const at = task.skip_next_at || task.next_run;
  const time = parseTime(at);
  if (!at || !time) return;
  if (task.skip_next_at) {
    if (task.skip_next_token) return { cancel: true, at, time, token: task.skip_next_token };
    return;
  }
  if (task.can_skip_next === true) return { cancel: false, at, time };
}

/** "Next Today 09:00 · in 2 hours" / "Will skip Today 09:00" / "Off" / "". */
export function nextText(task: Task, now: Date): string {
  if (!task.enabled) return t("lib-routines.off");
  const skipped = parseTime(task.skip_next_at);
  if (skipped) return t("lib-routines.skip_next_pending", { when: momentLabel(skipped, now) });
  const n = nextRun(task);
  return n ? t("lib-routines.next", { moment: momentLabel(n, now), until: untilLabel(n, now) }) : "";
}

export type RunOutcome = "running" | "ok" | "skipped" | "failed";

/** How a run went, or that it is still going. */
export function runOutcome(r: Pick<Run, "status" | "phase">): RunOutcome {
  if (r.phase) return "running";
  return r.status === "ok" || r.status === "skipped" ? r.status : "failed";
}

const OUTCOME_WORDS: Record<RunOutcome, string> = {
  running: t("lib-routines.status_running"),
  ok: t("lib-routines.status_ran"),
  skipped: t("lib-routines.status_skipped"),
  failed: t("lib-routines.status_failed"),
};

/** The run going on now, else the last one, in a few words with why it did not go through: "Running since Today 09:00",
 *  "Last Today 09:03 · Failed · Retries Today 09:06". Null when it never ran. */
export function lastRunText(task: Task, now: Date): { text: string; outcome: RunOutcome; reason: string } | null {
  const active = task.active_run;
  const since = active?.phase ? parseTime(active.at) : null;
  if (since) return { text: t("lib-routines.running_since", { moment: momentLabel(since, now) }), outcome: "running", reason: "" };
  const at = parseTime(task.last_run);
  if (!at) return null;
  const outcome = runOutcome({ status: task.last_status || "ok" });
  const last = t("lib-routines.last", { moment: momentLabel(at, now), status: OUTCOME_WORDS[outcome] });
  const retry = parseTime(active?.retry_at);
  return {
    text: retry ? t("lib-routines.last_retry", { last, moment: momentLabel(retry, now) }) : last,
    outcome,
    reason: outcome === "ok" ? "" : task.last_error ?? "",
  };
}

// ── what a run starts claude with ───────────────────────

export interface ModeOption {
  id: string;
  title: string;
  detail: string;
}

/** Besides "Default" (""): the hub's permission modes (proto.PermissionModes). */
export const PERMISSION_MODES: ModeOption[] = [
  // the same names as a conversation's own menu (session-actions.ts)
  { id: "acceptEdits", title: t("lib-session-actions.mode_accept_edits"), detail: t("lib-session-actions.mode_accept_edits_detail") },
  { id: "plan", title: t("lib-session-actions.mode_plan"), detail: t("lib-session-actions.mode_plan_detail") },
  { id: "auto", title: t("lib-session-actions.mode_auto"), detail: t("lib-session-actions.mode_auto_detail") },
  { id: "bypassPermissions", title: t("lib-session-actions.mode_bypass_permissions"), detail: t("lib-routines.bypass_detail") },
];

const EFFORTS: ModeOption[] = [
  ...["low", "medium", "high", "xhigh", "max"].map((id) => ({ id, title: t(`lib-session-actions.effort_${id}`), detail: t(`lib-session-actions.effort_${id}_detail`) })),
];

export const BYPASS = "bypassPermissions";

/** "Auto-edit" for a known mode, the raw value otherwise; "" for the default. */
function modeLabel(id?: string): string {
  if (!id || id === "default") return "";
  return PERMISSION_MODES.find((m) => m.id === id)?.title ?? id;
}

export function effortLabel(id?: string): string {
  if (!id) return "";
  return EFFORTS.find((e) => e.id === id)?.title ?? id;
}

type TaskLauncherName = Named & { agent?: string; agent_type?: string };

/** The same effective launcher/backend/model/effort line, with metadata from its execution computer. */
export function taskExecutionSummary(ex: Pick<TaskExecution, "launcher" | "agent" | "model" | "effort">, names: readonly TaskLauncherName[] | undefined, fallback: string): string {
  const title = launcherTitle(ex.launcher, names);
  const known = names?.find((l) => l.name === ex.launcher);
  const agent = ex.agent || known?.agent_type || known?.agent || (["claude", "codex"].includes(ex.launcher) ? ex.launcher : "");
  return [title || fallback, agent !== title ? agent : "", ex.model || fallback, ex.effort || fallback].filter(Boolean).join(" · ");
}

/** The effective execution context, or a legacy task's explicit settings; `danger` for "Allow all".
 *  The launcher by its display name from `names` (#5029). */
export function runsWith(task: Pick<Task, "launcher" | "model" | "permission_mode" | "effort" | "execution" | "agent_target">, names?: readonly TaskLauncherName[]): { text: string; danger: boolean } | null {
  if (task.agent_target) {
    if (task.agent_target.mode === "new_agent" && task.permission_mode === BYPASS) {
      return { text: modeLabel(task.permission_mode), danger: true };
    }
    return null;
  }
  const parts = (task.execution
    ? [taskExecutionSummary(task.execution, names, t(task.launcher ? "assistant-taskeditor.follow_launcher" : "assistant-taskeditor.follow_assistant")), modeLabel(task.permission_mode)]
    : [task.launcher && launcherTitle(task.launcher, names), modeLabel(task.permission_mode), task.effort ? t("lib-routines.effort", { effort: effortLabel(task.effort) }) : ""]).filter(Boolean);
  return parts.length ? { text: parts.join(" · "), danger: task.permission_mode === BYPASS } : null;
}

// ── direct coding-Agent target ──────────────────────────

export function taskTargetMode(task: Pick<Task, "agent_target">): TargetMode {
  return task.agent_target?.mode ?? "assistant";
}

export function withTargetMode(d: Task, mode: TargetMode, defaultMachine = ""): Task {
  if (mode === "assistant") {
    return { ...d, agent_target: null, push: undefined };
  }
  const prev = d.agent_target;
  const machine = prev?.machine_id || defaultMachine;
  const busy: AgentBusyPolicy = prev?.if_busy === "queue" ? "queue" : "skip";
  if (mode === "reuse_agent") {
    return {
      ...d,
      push: prev ? d.push : undefined,
      session_id: undefined,
      fresh_each_run: false,
      permission_mode: undefined,
      agent_target: {
        mode: "reuse_agent",
        machine_id: machine,
        session_id: prev?.mode === "reuse_agent" ? prev.session_id ?? "" : "",
        if_busy: busy,
      },
    };
  }
  return {
    ...d,
    push: prev ? d.push : undefined,
    session_id: undefined,
    agent_target: {
      mode: "new_agent",
      machine_id: machine,
      cwd: prev?.cwd ?? "",
      launcher: prev?.launcher ?? "",
      model: prev?.model ?? "",
      effort: prev?.effort ?? "",
      tier: prev?.tier ?? "",
      if_busy: busy,
    },
  };
}

export function sameAgentTarget(a?: AgentTarget | null, b?: AgentTarget | null): boolean {
  if (!a && !b) return true;
  if (!a || !b) return false;
  if (a.mode !== b.mode) return false;
  if ((a.machine_id ?? "").trim() !== (b.machine_id ?? "").trim()) return false;
  if ((a.if_busy ?? "skip") !== (b.if_busy ?? "skip")) return false;
  if (a.mode === "reuse_agent") {
    return (a.session_id ?? "").trim() === (b.session_id ?? "").trim();
  }
  return (a.cwd ?? "").trim() === (b.cwd ?? "").trim()
    && (a.launcher ?? "").trim() === (b.launcher ?? "").trim()
    && (a.model ?? "").trim() === (b.model ?? "").trim()
    && (a.effort ?? "").trim() === (b.effort ?? "").trim()
    && (a.tier ?? "").trim() === (b.tier ?? "").trim();
}

export function cleanAgentTarget(target?: AgentTarget | null): Record<string, unknown> | null {
  if (!target) return null;
  const out: Record<string, unknown> = {
    mode: target.mode,
    machine_id: (target.machine_id ?? "").trim(),
    if_busy: target.if_busy === "queue" ? "queue" : "skip",
  };
  if (target.mode === "reuse_agent") {
    out.session_id = (target.session_id ?? "").trim();
    return out;
  }
  out.cwd = (target.cwd ?? "").trim();
  if (target.launcher?.trim()) out.launcher = target.launcher.trim();
  if (target.model?.trim()) out.model = target.model.trim();
  if (target.effort?.trim()) out.effort = target.effort.trim();
  if (target.tier?.trim()) out.tier = target.tier.trim();
  return out;
}

export function taskBoundAgent(
  task: Pick<Task, "agent_target" | "run_machine_id" | "run_session_id" | "repeat" | "fresh_each_run">,
): { mid: string; sid: string } | null {
  const at = task.agent_target;
  if (!at) return null;
  if (at.mode === "reuse_agent") {
    return at.machine_id && at.session_id ? { mid: at.machine_id, sid: at.session_id } : null;
  }
  if (!taskStartsFresh(task) && task.run_session_id) {
    const mid = task.run_machine_id || at.machine_id;
    return mid ? { mid, sid: task.run_session_id } : null;
  }
  return null;
}

function shortAgentPath(cwd?: string): string {
  const s = (cwd ?? "").trim();
  if (!s) return "";
  const parts = s.replace(/\/+$/, "").split("/").filter(Boolean);
  return parts.length <= 2 ? s : `…/${parts.slice(-2).join("/")}`;
}

export function agentTargetLabel(
  task: Pick<Task, "agent_target" | "repeat" | "fresh_each_run" | "run_machine_id" | "run_session_id">,
  machines?: readonly { id: string; name?: string }[],
  sessions?: readonly Pick<Session, "machine_id" | "session_id" | "title" | "cwd">[],
): string {
  const at = task.agent_target;
  if (!at) return "";
  const machine = machines?.find((m) => m.id === at.machine_id)?.name || at.machine_name || at.machine_id;
  if (at.mode === "reuse_agent") {
    const live = sessions?.find((s) => s.machine_id === at.machine_id && s.session_id === at.session_id);
    const agent = live ? sessionTitle(live) : at.session_title?.trim() || (at.session_id ? sessionIdPrefix(at.session_id) : "Agent");
    return t("lib-routines.target_reuse_summary", { machine, agent });
  }
  const place = [machine, shortAgentPath(at.cwd)].filter(Boolean).join(" / ");
  if (taskStartsFresh(task)) {
    return t("lib-routines.target_fresh_summary", { place });
  }
  if (task.run_session_id) {
    const boundMid = task.run_machine_id || at.machine_id;
    const live = sessions?.find((s) => s.machine_id === boundMid && s.session_id === task.run_session_id);
    const agent = live ? sessionTitle(live) : at.session_title?.trim();
    if (agent) {
      return t("lib-routines.target_new_bound_summary", { machine, agent });
    }
  }
  return t("lib-routines.target_new_summary", { place });
}

// ── the editor ──────────────────────────────────────────

/** An enabled daily or interval task whose end time is more than a minute ago (the same grace as a one-off's `at`).
 *  Empty is fine, a disabled task may keep a past end time, and a one-off is not checked. */
function pastUntil(d: Task, now: Date): string | null {
  if (!d.enabled || d.repeat === "once") return null;
  const at = Date.parse(d.until ?? "");
  // Go's zero time is no end time; a year typed halfway (0202) is a past one
  if (!(at > GO_ZERO) || at >= now.getTime() - 60_000) return null;
  return t("lib-routines.error_until");
}

export function taskStartsFresh(task: Pick<Task, "repeat" | "fresh_each_run">): boolean {
  return task.repeat !== "once" && !!task.fresh_each_run;
}

/** Source chats retain their context, including legacy tasks whose launcher/effort fields were inert. */
export function taskExecutionNeedsOwnChat(d: Task, saved?: Task | null): boolean {
  if (!d.session_id || taskStartsFresh(d)) return false;
  const legacy = saved && saved.session_id === d.session_id && !saved.model && !saved.cwd && !saved.execution_machine_id &&
    !taskStartsFresh(saved) &&
    (["launcher", "effort"] as const).every((key) => (d[key] ?? "").trim() === (saved[key] ?? "").trim());
  return !!d.model?.trim() || !!d.execution_machine_id?.trim() || !!d.cwd ||
    (!legacy && !!(d.launcher?.trim() || d.effort?.trim()));
}

/** What the editor checks before saving (the hub checks the same and says why in Chinese): null = fine. */
export function validateTask(d: Task, now: Date, saved?: Task | null): string | null {
  if (d.repeat !== "once" && !d.title.trim()) return t("lib-routines.error_title");
  if (!d.prompt.trim()) return t("lib-routines.error_prompt");
  if (d.agent_target) {
    if (!(d.agent_target.machine_id ?? "").trim()) return t("lib-routines.error_target_machine");
    if (d.agent_target.mode === "reuse_agent" && !(d.agent_target.session_id ?? "").trim()) return t("lib-routines.error_target_session");
    if (d.agent_target.mode === "new_agent" && !(d.agent_target.cwd ?? "").trim()) return t("lib-routines.error_target_cwd");
  } else if (taskExecutionNeedsOwnChat(d, saved)) {
    return t("assistant-taskeditor.execution_own_chat");
  }
  switch (d.repeat) {
    case "daily":
      if (!HHMM.test(d.time ?? "")) return t("lib-routines.error_time");
      return pastUntil(d, now);
    case "interval": {
      const m = d.every_minutes ?? 0;
      if (!Number.isInteger(m) || m < MIN_EVERY || m > MAX_EVERY) return t("lib-routines.error_interval");
      return pastUntil(d, now);
    }
    case "cron":
      // the hub checks the expression itself (the editor shows its answer as you type)
      if (!(d.cron ?? "").trim()) return t("lib-routines.error_cron");
      return pastUntil(d, now);
    case "once": {
      const at = parseTime(d.at);
      if (!at) return t("lib-routines.error_at");
      if (d.enabled && at.getTime() < now.getTime() - 60_000) return t("lib-routines.error_past");
      return null;
    }
    default:
      return t("lib-routines.error_repeat");
  }
}

/** Whether two versions differ in anything the user edits (the hub's own fields and, outside its rule, the fields
 *  another rule uses don't count). */
export function sameTask(a: Task, b: Task): boolean {
  if (a.title.trim() !== b.title.trim() || a.prompt.trim() !== b.prompt.trim() || a.repeat !== b.repeat || a.enabled !== b.enabled) return false;
  if (!sameAgentTarget(a.agent_target, b.agent_target)) return false;
  if (a.agent_target && (a.push ?? "") !== (b.push ?? "")) return false;
  if (!a.agent_target) {
    if (Boolean(a.prompt_selections) !== Boolean(b.prompt_selections)) return false;
    if ((a.session_id ?? "") !== (b.session_id ?? "")) return false;
    for (const key of ["launcher", "model", "effort", "cwd", "execution_machine_id"] as const) {
      if (key === "cwd" ? (a.cwd ?? "") !== (b.cwd ?? "") : (a[key] ?? "").trim() !== (b[key] ?? "").trim()) return false;
    }
    if ((a.permission_mode ?? "") !== (b.permission_mode ?? "")) return false;
    if ((a.inbox ?? "") !== (b.inbox ?? "")) return false;
    if (a.repeat !== "once" && (
      !sameInstant(a.until, b.until) ||
      Boolean(a.fresh_each_run) !== Boolean(b.fresh_each_run) ||
      (a.state_note?.text ?? "") !== (b.state_note?.text ?? "")
    )) return false;
  } else {
    if (a.agent_target.mode === "new_agent" && (a.permission_mode ?? "") !== (b.permission_mode ?? "")) return false;
    if (a.repeat !== "once" && (
      !sameInstant(a.until, b.until) ||
      (a.agent_target.mode === "new_agent" && Boolean(a.fresh_each_run) !== Boolean(b.fresh_each_run))
    )) return false;
  }
  switch (a.repeat) {
    case "once":
      return parseTime(a.at)?.getTime() === parseTime(b.at)?.getTime();
    case "daily":
      return a.time === b.time && normalizeDays(a.weekdays).join() === normalizeDays(b.weekdays).join();
    case "interval":
      return a.every_minutes === b.every_minutes;
    case "cron":
      return (a.cron ?? "").trim() === (b.cron ?? "").trim();
  }
}

/** The same instant, with both missing (empty, unparsable, or Go's zero time) counting as the same. */
function sameInstant(a?: string | null, b?: string | null): boolean {
  return (parseTime(a)?.getTime() ?? null) === (parseTime(b)?.getTime() ?? null);
}

/** The `until` value for a save, or `undefined` when the key stays out of the body.
 *  A new daily or interval task sends an ISO time only when one is set. An update leaves the key out when the instant
 *  is unchanged; clearing a repeating task sends null; switching to once clears a stored end time and otherwise omits it. */
function untilBody(d: Task, saved?: Task | null): string | null | undefined {
  const draft = parseTime(d.until);
  if (!saved) return d.repeat === "once" || !draft ? undefined : draft.toISOString();
  if (d.repeat === "once") return parseTime(saved.until) ? null : undefined;
  if (sameInstant(d.until, saved.until)) return undefined;
  return draft ? draft.toISOString() : null;
}

/** The hub uses the same sparse settings and destination to preview references and to save the task. */
export function taskInputSettings(d: Task, saved?: Task | null): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (!d.agent_target) {
    for (const key of ["launcher", "model", "effort", "cwd", "execution_machine_id"] as const) {
      const value = key === "cwd" ? d.cwd ?? "" : (d[key] ?? "").trim();
      const previous = key === "cwd" ? saved?.cwd ?? "" : (saved?.[key] ?? "").trim();
      if (value !== previous) body[key] = value;
    }
    if (Object.keys(body).length) body.model_revision = saved?.model_revision ?? 0;
  }
  body.repeat = d.repeat;
  // Presence distinguishes a deliberate rule change from an old client's repeat echo.
  body.cron = d.repeat === "cron" ? (d.cron ?? "").trim() : "";
  body.session_id = d.agent_target ? "" : d.session_id ?? "";
  const push = d.agent_target ? d.push ?? "" : "";
  if (push !== (saved?.push ?? "")) body.push = push;
  if (d.repeat !== "once" && Boolean(d.fresh_each_run) !== Boolean(saved?.fresh_each_run)) body.fresh_each_run = Boolean(d.fresh_each_run);
  return body;
}

/** The JSON for POST (no `saved`) or PUT. Execution overrides are sparse; empty explicitly restores inheritance.
 *  `push` goes only when changed from `saved`. `session_id` "" makes runs use the task's own conversation; `at` is left out when there is none (Go can't read "").
 *  `until` follows untilBody: omit to keep, null to clear. Changed state text includes the revision the editor started with. */
export function taskBody(d: Task, saved?: Task | null): Record<string, unknown> {
  const prompt = d.prompt.trim();
  // A hub that predates selected references rejects a missing prompt on both create and edit.
  const promptField = !d.agent_target && d.prompt_selections ? "structured_prompt" : "prompt";
  const body: Record<string, unknown> = {
    ...taskInputSettings(d, saved),
    title: d.title.trim(),
    [promptField]: prompt,
    enabled: d.enabled,
    time: d.repeat === "daily" ? d.time ?? "" : "",
    weekdays: d.repeat === "daily" ? normalizeDays(d.weekdays) : [],
    every_minutes: d.repeat === "interval" ? d.every_minutes ?? 0 : 0,
    permission_mode: d.agent_target?.mode === "reuse_agent" ? "" : d.permission_mode ?? "",
  };
  if (d.agent_target) {
    if (!saved || !sameAgentTarget(d.agent_target, saved.agent_target)) {
      body.agent_target = cleanAgentTarget(d.agent_target);
    }
  } else if (saved?.agent_target) {
    body.agent_target = null;
  }
  const at = d.repeat === "daily" || d.repeat === "cron" ? null : parseTime(d.at);
  if (at) body.at = at.toISOString();
  const until = untilBody(d, saved);
  if (until !== undefined) body.until = until;
  // Only when changed: an older hub never receives the optional setting.
  if (!d.agent_target && (d.inbox ?? "") !== (saved?.inbox ?? "")) body.inbox = d.inbox ?? "";
  if (d.icon && d.icon !== saved?.icon) body.icon = d.icon;
  if (!d.agent_target && d.repeat !== "once") {
    if ((d.state_note?.text ?? "") !== (saved?.state_note?.text ?? "")) {
      body.state_text = d.state_note?.text ?? "";
      if (saved) body.state_revision = saved.state_note?.revision ?? 0;
    }
  }
  return body;
}

/** "Until Today 18:00" for a repeating task that has an end time; "" for a one-off or when none is set (the row renders nothing). */
export function untilText(task: Pick<Task, "repeat" | "until">, now: Date): string {
  if (task.repeat === "once") return "";
  const d = parseTime(task.until);
  return d ? t("assistant-routines.until", { when: momentLabel(d, now) }) : "";
}

/** The next whole hour after `now` (a new one-off's time). */
export function nextHour(now: Date): Date {
  const d = new Date(now.getTime() + 3_600_000);
  d.setMinutes(0, 0, 0);
  return d;
}

/** A Date as an <input type="datetime-local"> value, in local time: "2026-11-02T15:30". */
export function toLocalInput(d: Date | null): string {
  if (!d) return "";
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** An <input type="datetime-local"> value back to a Date (local time); null when empty or malformed. */
export function fromLocalInput(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(s);
  if (!m) return null;
  const d = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5]);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** Switching the rule keeps the editor valid: "Once" gets the next whole hour when it has no future time, "Interval" 30 minutes
 *  when it has none, "Every day" 09:00 when it has no time, "Cron" 09:00 on weekdays when it has no expression. */
export function withRepeat(d: Task, r: Repeat, now: Date): Task {
  const t: Task = { ...d, repeat: r };
  if (r === "once" && (parseTime(t.at)?.getTime() ?? 0) < now.getTime()) t.at = nextHour(now).toISOString();
  if (r === "interval" && (t.every_minutes ?? 0) < MIN_EVERY) t.every_minutes = 30;
  if (r === "daily" && !HHMM.test(t.time ?? "")) t.time = "09:00";
  if (r === "cron" && !(t.cron ?? "").trim()) t.cron = DEFAULT_CRON;
  return t;
}

// ── new tasks ───────────────────────────────────────────

/** The marks a task may carry (the hub's schedule icons): a morning, an evening, a report, a meeting, a review of
 *  to-dos, a check. */
const TASK_ICONS = ["sun", "moon", "read", "chat", "todo", "search"] as const;
export type TaskIcon = (typeof TASK_ICONS)[number];

/** A task's mark in the list: the icon it carries, else its repeat. */
export function taskMark(task: Pick<Task, "icon" | "repeat">): TaskIcon | "bell" | "loop" | "clock" {
  const icon = TASK_ICONS.find((name) => name === task.icon);
  if (icon) return icon;
  return task.repeat === "once" ? "bell" : task.repeat === "interval" ? "loop" : "clock";
}

export interface Template {
  key: string;
  title: string;
  icon: TaskIcon;
  prompt: string;
  /** The task owns explicit picker selections. Unmarked prompt text stays literal. */
  prompt_selections?: boolean;
  repeat: Repeat;
  time?: string;
  weekdays?: number[];
  every_minutes?: number;
}

/** The + menu's starting points (the iOS app's AssistantRoutineTemplate). */
export const TEMPLATES: Template[] = [
  {
    key: "meeting",
    title: t("lib-routines.template_meeting_title"),
    icon: "chat",
    prompt:
      t("lib-routines.template_meeting_prompt"),
    repeat: "daily",
    time: "08:45",
    weekdays: WORKDAYS,
  },
  {
    key: "weekly",
    title: t("lib-routines.template_weekly_title"),
    icon: "read",
    prompt:
      t("lib-routines.template_weekly_prompt"),
    repeat: "daily",
    time: "17:00",
    weekdays: [5],
  },
  {
    key: "patrol",
    title: t("lib-routines.template_patrol_title"),
    icon: "search",
    prompt: t("lib-routines.template_patrol_prompt"),
    repeat: "interval",
    every_minutes: 30,
  },
  {
    key: "wrapup",
    title: t("lib-routines.template_wrapup_title"),
    icon: "todo",
    prompt: t("lib-routines.template_wrapup_prompt"),
    repeat: "daily",
    time: "18:30",
    weekdays: WORKDAYS,
  },
];

/** A blank task: every workday at 09:00. */
export function blankTask(): Task {
  return { id: "", title: "", prompt: "", repeat: "daily", time: "09:00", weekdays: WORKDAYS, every_minutes: 30, enabled: true };
}

export function fromTemplate(t: Template): Task {
  return { ...blankTask(), title: t.title, icon: t.icon, prompt: t.prompt, repeat: t.repeat, time: t.time ?? "09:00", weekdays: t.weekdays ?? [], every_minutes: t.every_minutes ?? 30 };
}

// ── lists ───────────────────────────────────────────────

/** Every day / every N minutes in the hub's order; one-offs soonest first. */
export function splitTasks(tasks: Task[]): { repeating: Task[]; oneOff: Task[] } {
  const oneOff = tasks.filter((t) => t.repeat === "once");
  const time = (t: Task) => nextRun(t)?.getTime() ?? parseTime(t.at)?.getTime() ?? Number.MAX_SAFE_INTEGER;
  return { repeating: tasks.filter((t) => t.repeat !== "once"), oneOff: oneOff.sort((a, b) => time(a) - time(b)) };
}

export interface Upcoming {
  id: string;
  at: Date;
  title: string;
  detail: string;
  repeating: boolean;
}

/** What Persona will do on its own next, soonest first; what is switched off is not coming up. */
export function upcoming(tasks: Task[], limit = 3): Upcoming[] {
  const out: Upcoming[] = [];
  for (const task of tasks) {
    const at = nextRun(task);
    if (!at || parseTime(task.skip_next_at)) continue;
    out.push({
      id: task.id,
      at,
      title: taskTitle(task),
      repeating: task.repeat !== "once",
      detail: task.repeat === "once"
        ? (task.agent_target ? t("lib-routines.follow_up_agent") : task.session_id ? t("lib-routines.follow_up_same_chat") : t("lib-routines.follow_up_new_chat"))
        : ruleText(task),
    });
  }
  return out.sort((a, b) => a.at.getTime() - b.at.getTime()).slice(0, limit);
}

// ── runs ────────────────────────────────────────────────

export function runStatusWord(r: Pick<Run, "status" | "phase" | "owner_skipped">): string {
  const outcome = runOutcome(r);
  return outcome === "skipped" && r.owner_skipped ? t("lib-routines.status_owner_skipped") : OUTCOME_WORDS[outcome];
}

/** "Running" / "Run manually" / the error / "On time" / "21 seconds late" / "3 minutes late" / "2 hours late". */
export function runDetail(r: Run): string {
  let detail: string;
  if (r.phase) detail = runStatusWord(r);
  else if (r.status !== "ok") detail = r.owner_skipped ? runStatusWord(r) : r.error || runStatusWord(r);
  else if (r.manual) detail = t("lib-routines.run_manual");
  else {
    const at = parseTime(r.at), due = parseTime(r.due);
    if (!at || !due) detail = runStatusWord(r);
    else {
      const late = (at.getTime() - due.getTime()) / 1000;
      if (late < 5) detail = t("lib-routines.run_on_time");
      else if (late < 120) detail = t("lib-routines.late_seconds", { count: Math.round(late) });
      else if (late < 7200) detail = t("lib-routines.late_minutes", { count: Math.floor(late / 60) });
      else detail = t("lib-routines.late_hours", { count: Math.floor(late / 3600) });
    }
  }
  if (r.compatibility_fallback === "legacy_task_execution") return `${detail} · ${t("lib-routines.run_legacy_fallback")}`;
  return detail;
}

/** Newest first, one group per day ("Today", "Yesterday", "Wed", "Nov 2"). */
export function runDays(runs: Run[], now: Date): { day: string; runs: Run[] }[] {
  const out: { day: string; runs: Run[] }[] = [];
  const sorted = runs
    .map((r) => ({ r, at: parseTime(r.at) }))
    .sort((a, b) => (b.at?.getTime() ?? 0) - (a.at?.getTime() ?? 0));
  for (const { r, at } of sorted) {
    const day = at ? dayLabel(at, now) : t("lib-routines.earlier");
    if (out.length && out[out.length - 1].day === day) out[out.length - 1].runs.push(r);
    else out.push({ day, runs: [r] });
  }
  return out;
}

export type TaskChat = { sid: string; mid?: string; at?: string };

/** The conversations a task's runs went into (#2824), one entry each, at most `n`, with when a run last went into
 *  it: its own conversation first when it has one, then the runs' (newest first, as the hub lists them). The
 *  conversation it came from ("Continue the original chat") is the user's own and stays out, and so is any the caller knows is the
 *  user's (`mine`: the main one, one the hub says the user opened), since `session_id` may have been cleared since
 *  runs went into it. */
export function taskConversations(task: Task, runs: readonly Run[], n = 3, mine: (sid: string) => boolean = () => false): TaskChat[] {
  const out: TaskChat[] = [];
  const add = (sid?: string, mid?: string, at?: string) => {
    if (!sid || sid === task.session_id || (sid !== task.run_session_id && mine(sid))) return;
    const had = out.find((c) => c.sid === sid);
    if (!had) return void out.push({ sid, mid, at });
    had.mid ||= mid;
    had.at ||= at;
  };
  add(task.run_session_id, task.run_machine_id);
  for (const r of runs) if (r.ref_id === task.id) add(r.session_id, r.machine_id, r.at);
  if (out[0] && !out[0].at && out[0].sid === task.last_session_id) out[0].at = task.last_run;
  return out.slice(0, n);
}
