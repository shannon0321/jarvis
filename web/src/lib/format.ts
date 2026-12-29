import type { AgentState, Interaction, Session, SessionCapabilities } from "./types";
import { formatDate, formatRelative, t } from "../i18n";
import { resumeProgram, sessionAgentName } from "./agent-kind";
import { harnessCapabilities } from "./harness-capabilities";
import { isCodexHistory } from "./sessions-delta";
import { readableSessionTitle } from "./session-title";

// Missing session metadata is not permission to write. A native row (no source_kind) that carries capabilities is held
// to them, as every other source is: a stopped Agent's row says read and terminal only (#4754). A native row without
// them (every row from an older node) keeps its existing behavior: it may do everything.
export function sessionCan(s: Session | undefined, operation: keyof SessionCapabilities): boolean {
  if (!s || s.deleted) return false;
  if (operation === "attach") return Boolean(s.source_kind && s.capabilities?.attach === true && !s.attached);
  if (operation === "close") return s.capabilities?.close ?? sessionCan(s, "terminal");
  if (!s.source_kind && !s.capabilities) return true;
  const c = s.capabilities;
  if (operation === "send" && c?.terminal && c.resume_by !== undefined && (s.status === "offline" || s.status === "interrupted")) {
    return c.send === true && c.resume_by.includes("owner");
  }
  return c?.[operation] === true;
}

/** Rename (#6294): the node's `capabilities.rename` where it says (a runtime's session, which has no terminal), else as
 *  before: a row that can send and is the user's own Agent or a Persona conversation (no other source). */
export function sessionCanRename(s: Session | undefined): boolean {
  if (!s) return false;
  const said = s.capabilities?.rename;
  if (typeof said === "boolean") return said;
  return sessionCan(s, "send") && (Boolean(s.assistant) || !s.source_kind);
}

/** A read-only terminal after an owner stop can still be restarted explicitly.
 * A sendable exit can also wake by message, subject to the node's actor list. */
export function terminalRestart(s: Session | undefined): "manual" | "message" | undefined {
  if (!s || s.assistant || s.starting || s.archived || s.deleted || s.agent_surface === "desktop") return;
  if (s.status !== "offline" && s.status !== "interrupted") return;
  const c = s.capabilities;
  if (!c?.terminal) return;
  if (!c.send) {
    const restart = c.harness ? c.harness.resumable_when_started : !s.source_kind || isCodexHistory(s);
    return c.read && restart ? "manual" : undefined;
  }
  if (!s.pane_id && sessionCan(s, "send") && harnessCapabilities(s).resumable_when_started) return "message";
}

export function isStoppedAgent(s: Session | undefined): boolean {
  return terminalRestart(s) === "manual";
}

/** A script request explicitly outside a session has no session-source approval
 *  policy. A nonempty session id still requires its real session metadata. */
type AnswerTarget = Pick<Interaction, "session_id"> & Partial<Pick<Interaction, "kind" | "tool_name">>;

export function interactionCanAnswer(ix: AnswerTarget, session: Session | undefined): boolean {
  return ix.session_id === "" || sessionCan(session, "approve");
}

/** Why this page can't answer a card (#7497), as iOS (#6868) and Android (`approvalBlockedReason`) say it: null when it
 *  can; "attach" when linking the session live would let it (a Codex thread Persona hasn't joined yet); else "computer",
 *  an unknown session included. */
export function answerBlock(ix: AnswerTarget, session: Session | undefined): "attach" | "computer" | null {
  if (interactionCanAnswer(ix, session)) return null;
  return sessionCan(session, "attach") ? "attach" : "computer";
}

// The node writes some reasons with their own "View only: " in Chinese, which the subtitle adds already (#7803;
// Android's READ_ONLY_PREFIX).
const NODE_READ_ONLY_PREFIX = "仅查看："; // i18n-ignore: the node's prefix it strips

export function sourceSubtitle(s?: Session): string {
  if (!s?.source_kind) return "";
  const label = s.source_kind === "codex_app_server" ? t("lib-format.source_codex_live") : s.source_kind === "codex_history" ? t("lib-format.source_codex_history") : s.source_kind === "identity_conflict" ? t("lib-format.source_identity_conflict")
    : s.source_kind === "claude_bg" ? t("lib-format.source_claude_background")
    // Claude outside Persona's terminals
    : s.source_kind === "claude_cli" ? t("lib-format.source_claude_terminal")
    // an agent runtime's session (AGENTS/integrations/runtimes.md): its own name, else its agent's ("Claude Code"), never
    // a raw id (#8142)
    : s.source_kind === "runtime" ? s.agent_label || sessionAgentName(s)
    : s.source_kind;
  const detail = s.source_kind !== "identity_conflict" && s.agent_name ? ` · ${s.agent_name}` : "";
  if (sessionCan(s, "send")) return label + detail;
  const given = s.read_only_reason ?? "";
  const reason = (given.startsWith(NODE_READ_ONLY_PREFIX) ? given.slice(NODE_READ_ONLY_PREFIX.length) : given).trim();
  return t("lib-format.read_only", { source: label + detail, reason: reason || t("lib-format.read_only_default_reason") });
}

/** The command that resumes the session in a terminal; none ("") for a runtime's session, which its runtime keeps: a
 *  runtime's provider may have no such command, an id of the runtime's making is no Claude session's, and a Claude Code
 *  conversation a runtime runs would get a second writer (#8142). */
export function resumeCommand(s: Session): string {
  if (s.source_kind === "runtime") return "";
  const command = resumeProgram(s); // only the CLIs with a resume command of their own have one
  if (!command) return "";
  const resume = `${command} ${s.source_thread_id || s.session_id}`;
  // Without a folder `cd  && …` would resume in the home folder instead.
  return s.cwd ? `cd ${shellPath(s.cwd)} && ${resume}` : resume;
}

/** A path as one shell word: as is when it is plain, else single-quoted (as the Mac's resumeLine does), so a space,
 * `;` or `$(…)` in it stays part of the path. A leading `~` / `~/` stays outside the quotes so it still expands. */
export function shellPath(path: string): string {
  const home = path === "~" ? "~" : path.startsWith("~/") ? "~/" : "";
  const rest = path.slice(home.length);
  return !rest || /^[\w@%+=:,./-]+$/.test(rest) ? path : `${home}'${rest.replace(/'/g, `'\\''`)}'`;
}

export function sessionMenuActions(s: Session): string[] {
  return [
    ...(sessionCan(s, "attach") ? ["attach"] : []),
    ...(stateOf(s) === "working" && sessionCan(s, "interrupt") ? ["stop"] : []),
    ...(sessionCan(s, "terminal") && resumeCommand(s) ? ["resume"] : []),
    ...(!s.assistant && s.status !== "offline" && stateOf(s) !== "offline" && sessionCan(s, "close") ? ["close"] : []),
  ];
}

// "Delete chat" closes an idle Agent where possible and takes it out of the list until used again. The transcript stays:
// the statuses the hub keeps out of the lists (hub/deleted_sessions.go stillDeleted), not the assistant's (they archive)
// and not one still starting (issue #801). Idle (finished and seen) too: it stays hidden until it works again.
const DELETABLE_STATUSES = new Set(["offline", "done", "idle", "unknown", "interrupted"]);

export function sessionDeletable(s: Session): boolean {
  return !s.assistant && !s.archived && DELETABLE_STATUSES.has(s.status) && !s.starting &&
    !s.pending_interactions && !s.background_working && !s.background_waiting && !s.queued?.length &&
    !s.undelivered?.some((message) => message.computer);
}

// AGENTS/protocol/agent-states.md: needs you → unread → awaiting reply (seen, awaiting the user's reply, #5096) → working →
// just finished (done before anybody looked, #9751) → idle → unknown → offline
const RANK: Record<AgentState, number> = { needs_you: 0, unread: 1, working: 3, idle: 5, unknown: 6, offline: 7 };

// A seen agent awaiting the user's reply ranks between unread and working, a just finished one between working and the
// seen ones. The comparator has no mutes: a muted one ranks so here too (the sidebar's By Status sections and folds go
// by lib/agent-groups.ts awaitsReply and justFinished).
function rankOf(s: Session): number {
  const st = stateOf(s);
  if (st === "idle" && s.awaits_reply) return 2;
  if (st === "idle" && s.work?.just_finished) return 4;
  return RANK[st];
}

/** An idle stop retires the process but preserves the foreground result. Controls still use the process status. */
export function turnStatus(s: Session): Session["status"] {
  return s.status === "offline" && s.capabilities?.stop_cause === "idle" && !s.turn_error ? "idle" : s.status;
}

export function stateOf(s: Session): AgentState {
  if (s.state) return s.state;
  const status = turnStatus(s);
  if (status === "offline" || status === "interrupted") return "offline";
  if (status === "working") return "working";
  if (status === "blocked" || (s.pending_interactions ?? 0) > 0) return "needs_you";
  return "idle";
}

export function stateColor(st: AgentState): string {
  switch (st) {
    case "needs_you":
      return "var(--status-needs)";
    case "working":
      return "var(--status-working)";
    case "unread":
      return "var(--status-unread)";
    case "offline":
      return "var(--status-offline)";
    default:
      return "var(--status-idle)";
  }
}

export function byAttention(a: Session, b: Session): number {
  const d = rankOf(a) - rankOf(b);
  if (d) return d;
  const ta = stateOf(a) === "working" ? a.state_since || a.updated_at : a.updated_at;
  const tb = stateOf(b) === "working" ? b.state_since || b.updated_at : b.updated_at;
  return (tb ?? "").localeCompare(ta ?? "") || a.session_id.localeCompare(b.session_id) || a.machine_id.localeCompare(b.machine_id);
}

/** Why it waits for you, in its host's words, while it needs you; a reason left over from before
 *  (offline, seen) stays out. */
export function attentionReason(s: Session): string | undefined {
  const reason = s.attention_reason?.trim();
  return reason && stateOf(s) === "needs_you" ? reason : undefined;
}

/** A failure notice without a leading warning sign: the page draws its own. */
export function failureText(reason: string): string {
  return reason.trim().replace(/^[\u26A0\uFE0F\s]+/u, "").trim();
}

/** Why the host stopped the session's turn on an error it will not retry by itself (failure_reason), while the
 *  session is not working (iOS listPreview, FailureNote); undefined otherwise. */
export function failureReason(s: Session | undefined): string | undefined {
  if (!s?.failure_reason || stateOf(s) === "working") return undefined;
  return failureText(s.failure_reason) || undefined;
}

/** "Open in Lark": the session's place outside Persona, a web (https) link only (iOS externalLink). */
export function externalLink(s?: Pick<Session, "external_url">): string | undefined {
  const raw = s?.external_url?.trim();
  if (!raw) return undefined;
  try {
    return new URL(raw).protocol === "https:" ? raw : undefined;
  } catch {
    return undefined;
  }
}

type SessionNameFields = Pick<Session, "title" | "cwd" | "assistant" | "slot_name" | "slot_id" | "tab_id" | "space_kind" | "host" | "title_manual" | "title_source" | "goal" | "todo">;

export function herdrTabName(s: SessionNameFields): string {
  const kind = s.space_kind || s.host;
  if (s.assistant || !(s.slot_id || s.tab_id) || (kind && kind !== "herdr")) return "";
  return s.slot_name?.trim() || "";
}

// Keep the terminal prompt recognizer in sync with server/internal/proto/session_name.go.
const SHELL_PROMPT_TITLE = /^[A-Za-z0-9_][A-Za-z0-9_.-]*@[A-Za-z0-9_][A-Za-z0-9_.-]*:(?:[ \t]+[^\r\n]+|[~/][^\r\n]*)$/;

function sessionName(s: SessionNameFields): string {
  const title = readableSessionTitle(s);
  if (title || !s.title?.trim()) return title;
  return s.goal?.objective?.trim() || s.todo?.title.trim() || "";
}

export function sessionDisplayTab(s: SessionNameFields, preferTab = false): string {
  const title = sessionName(s);
  return preferTab || !title || SHELL_PROMPT_TITLE.test(title) ? herdrTabName(s) : "";
}

/** Whether the owner has an Agent in a terminal tab go by the tab's name (lib/agents-display.ts says so once the hub did). */
let byTab = false;
export const nameByTab = (on: boolean) => { byTab = on; };

/** An Agent's title, the sidebar's. What stays on the screen passes useHerdrTabName(), to be drawn again when the owner changes that. */
export function sessionTitle(s: SessionNameFields, preferTab = byTab): string {
  const title = sessionName(s);
  if (preferTab || !title || SHELL_PROMPT_TITLE.test(title)) {
    const tab = herdrTabName(s);
    if (tab) return tab;
  }
  return title || repositoryOfTree(s.cwd ?? "") || baseName(s.cwd) || t("lib-format.untitled_session");
}

export function sessionTitleDetail(s: SessionNameFields, preferTab: boolean): string {
  const tab = preferTab ? herdrTabName(s) : "";
  const title = sessionName(s);
  return tab && tab !== title ? title : "";
}

/** A display prefix keeps eight hex digits after a runtime prefix, when present. */
export function sessionIdPrefix(id: string): string {
  return /^[^-]+-[0-9a-f]{8}/i.exec(id)?.[0] ?? id.slice(0, 8);
}

// A path from a Windows computer: a drive letter or a UNC share. Only there is a backslash a separator; in any other
// path it is a character of a name.
export const WINDOWS_PATH = /^[A-Za-z]:[\\/]|^\\\\|^\/\/[^\\/]+[\\/]/;

export function baseName(p?: string): string {
  if (!p) return "";
  const parts = pathSlashes(p).replace(/\/+$/, "").split("/");
  return parts[parts.length - 1] || p;
}

/** Remote Windows paths use either separator. A backslash inside a POSIX filename stays literal. */
export function pathSlashes(path: string): string {
  return WINDOWS_PATH.test(path) ? path.replaceAll("\\", "/") : path;
}

/** `<home>/.herdr/worktrees/<repository>/<tree>`, `<repository>/.claude/worktrees/<tree>`, `<repository>/.worktrees/<tree>` and
 *  `<folder>/.worktrees/<repository>/<tree>`: whatever is below has a made-up name. */
const TREES = /^(.*)\/\.(worktrees|claude\/worktrees|herdr\/worktrees)\/([^/]+)(\/.+)?$/;
/** The name of the repository a folder is a working tree of, by where such trees are kept: git says it itself (`repo_root`) for
 *  as long as the tree is there, and nothing once it has been deleted. Undefined for any other folder. */
export function repositoryOfTree(path: string): string | undefined {
  const at = TREES.exec(pathSlashes(path).replace(/\/+$/, ""));
  if (!at) return undefined;
  const [, above, kept, first, below] = at;
  return kept === "herdr/worktrees" || kept === "worktrees" && below ? first : baseName(above);
}

export function tabLabel(s: Session): string {
  const n = s.slot_name?.trim();
  if (!n) return s.slot_index ? `#${s.slot_index}` : "";
  return /^\d+$/.test(n) ? `#${n}` : n;
}

export function shortPath(p?: string): string {
  if (!p) return "";
  return p.replace(/^\/(Users|home|data\d*\/home)\/[^/]+/, "~");
}

/** `style` "narrow" is for a crowded row's end ("13m ago" in English; Chinese reads the same in every style). */
export function ago(at?: string | number, now = Date.now(), style: Intl.RelativeTimeFormatStyle = "long"): string {
  if (!at) return "";
  const ts = typeof at === "number" ? new Date(at).getTime() : Date.parse(at);
  if (!Number.isFinite(ts) || !Number.isFinite(now) || ts < 86400_000) return "";
  const s = Math.round((now - ts) / 1000);
  const opts: Intl.RelativeTimeFormatOptions = { numeric: "auto", style };
  // "Just now" rather than Intl's "now" for under a minute
  if (s < 45) return t("lib-format.just_now");
  // Rounded, a unit steps up once it reaches the next one: 59.5 minutes is "1 hour ago", not "60 minutes ago".
  const minutes = Math.round(s / 60);
  if (minutes < 60) return formatRelative(-minutes, "minute", opts);
  const hours = Math.round(s / 3600);
  if (hours < 24) return formatRelative(-hours, "hour", opts);
  // Days by the local calendar, not by 24 h spans: yesterday morning seen late tonight is yesterday, not the day before yesterday (#4281).
  // At least 1: 23.5 hours ago within one calendar day still reads as "yesterday", not "today".
  const days = Math.max(1, calendarDays(ts, now));
  if (days < 7) return formatRelative(-days, "day", opts);
  return formatDate(ts, { year: yearUnless(ts, now), month: "numeric", day: "numeric" });
}

/** The year is written only when it is not this one. */
const yearUnless = (at: Date | number | string, now: Date | number) => (new Date(at).getFullYear() === new Date(now).getFullYear() ? undefined : "numeric" as const);

/** How many local midnights lie between `from` and `to` (rounded: a DST day is 23 or 25 hours). */
function calendarDays(from: number, to: number): number {
  const midnight = (ms: number) => {
    const d = new Date(ms);
    d.setHours(0, 0, 0, 0);
    return d.getTime();
  };
  return Math.round((midnight(to) - midnight(from)) / 86400_000);
}

export function duration(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return t("lib-format.seconds", { s });
  const m = Math.floor(s / 60);
  if (m < 60) return s % 60 ? t("lib-format.minutes_seconds", { m, s: s % 60 }) : t("lib-format.minutes", { m });
  const h = Math.floor(m / 60);
  return m % 60 ? t("lib-format.hours_minutes", { h, m: m % 60 }) : t("lib-format.hours", { h });
}

// For a running timer in a list: minutes are enough once past one.
export function shortDuration(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return t("lib-format.seconds", { s });
  const m = Math.floor(s / 60);
  if (m < 60) return t("lib-format.minutes", { m });
  return m % 60 ? t("lib-format.hours_minutes", { h: Math.floor(m / 60), m: m % 60 }) : t("lib-format.hours", { h: m / 60 });
}

/** For how long, in one unit: "44 分钟", "3 小时", "2 天". */
export function restedFor(ms: number): string {
  const m = Math.floor(ms / 60_000);
  if (m < 1) return t("lib-format.just_now");
  if (m < 60) return t("lib-format.minutes", { m });
  return m < 1440 ? t("lib-format.hours", { h: Math.floor(m / 60) }) : t("lib-format.days", { count: Math.floor(m / 1440) });
}

export function clock(at?: string | number): string {
  if (at == null || at === "") return "";
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  const today = new Date();
  const hm = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  if (d.toDateString() === today.toDateString()) return hm;
  return t("lib-format.date_time", { date: formatDate(d, { year: yearUnless(at, today), month: "short", day: "numeric" }), time: hm });
}

/** A timestamp suitable for markup or the wire, absent if the date is outside the browser's range. */
export function isoTime(at: Date | number | string): string | undefined {
  const date = at instanceof Date ? at : new Date(at);
  return Number.isFinite(date.getTime()) ? date.toISOString() : undefined;
}

/** "512 B", "1.5 KB", "250 MB". The unit and the decimal follow the figure as it is shown, after rounding, as the
 *  machine pages' bytesBin does: 1023.5 KB is "1.0 MB", not "1024 KB"; 99.95 KB is "100 KB", not "100.0 KB" (#9969). */
export function bytes(n?: number): string {
  if (n === undefined || !Number.isFinite(n)) return "—";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1023.5 && i < u.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n >= 99.95 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
}

/**
 * A random (v4) UUID. crypto.randomUUID only exists in a secure context (HTTPS, localhost): a hub opened over plain
 * http gets one from getRandomValues, which is everywhere. The hub takes only UUIDs as op ids (X-Persona-Op-Id, #1651).
 */
export function uuid(): string {
  if (typeof crypto.randomUUID === "function") return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

/** Whether s is a UUID as the hub checks op ids. */
export function isUUID(s: string): boolean {
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(s);
}
