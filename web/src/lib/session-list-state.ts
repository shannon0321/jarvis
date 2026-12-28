import { removeStoredValue, storedValue, storeValue } from "./compatibility";
import { stateOf } from "./format";
import { timeMs } from "./times";
import type { Todo } from "./todos";
import type { AgentState, Session } from "./types";

/** Assistant chats belong to Persona. A decision only the owner can make also appears in Agents. The assistant's conversation of a
 *  chat shared with a colleague appears nowhere: its place is the chat (views/people/ChatLink.tsx). */
export function isAgentListRow(row: Session): boolean {
  return row.origin !== "room" && (!row.assistant || row.owner_needs_you === true);
}

export function sessionListState(row: Session, state = stateOf(row)): AgentState {
  return row.owner_needs_you ? "needs_you" : state;
}

const NORMAL_STOPS: ReadonlySet<string> = new Set(["user", "task_completed", "exit", "usage_limit"]);
const LOST_STOPS: ReadonlySet<string> = new Set(["restart", "resume_failed", "compact_failed", "transient_error"]);
const VIEWED_ALERTS_KEY = "persona.viewedInterrupted";
const MAX_VIEWED_ALERTS = 200;

export type SessionAlertState = "none" | "alert" | "interrupted";

interface SessionAlertContext {
  todos?: readonly Todo[];
  sessions?: readonly Session[] | Readonly<Record<string, readonly Session[]>>;
  sessionSummaries?: readonly Session[];
  taskRows?: Readonly<Record<string, Session>>;
  /** True when the page's seen outbox currently holds a seen receipt for this session. */
  seenHeld?: boolean;
  /** Locally recorded viewed timestamp (ms) for this session, overriding storage lookup when provided. */
  viewedStamp?: number;
  /** True when this session is currently open/selected in the UI. */
  active?: boolean;
}

const alertViewListeners = new Set<() => void>();
let cachedViewedRaw: string | null | undefined;
let cachedViewedMap = new Map<string, number>();

function alertViewKey(mid: string, sid: string): string {
  return `${mid}/${sid}`;
}

function readViewedRaw(): string | null {
  try {
    if (typeof localStorage === "undefined") return null;
    return storedValue(VIEWED_ALERTS_KEY);
  } catch {
    return null;
  }
}

function loadViewedMap(): Map<string, number> {
  const raw = readViewedRaw();
  if (raw === cachedViewedRaw) return cachedViewedMap;
  cachedViewedRaw = raw;
  const next = new Map<string, number>();
  if (raw) {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
          if (typeof v === "number" && Number.isFinite(v) && v > 0) next.set(k, v);
        }
      }
    } catch {
      // Ignore malformed browser storage.
    }
  }
  cachedViewedMap = next;
  return next;
}

function persistViewedMap(map: Map<string, number>) {
  while (map.size > MAX_VIEWED_ALERTS) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
  cachedViewedMap = map;
  if (!map.size) {
    try {
      if (typeof localStorage !== "undefined") removeStoredValue(VIEWED_ALERTS_KEY);
      cachedViewedRaw = null;
    } catch {
      cachedViewedRaw = null;
    }
  } else {
    const raw = JSON.stringify(Object.fromEntries(map));
    try {
      if (typeof localStorage !== "undefined") storeValue(VIEWED_ALERTS_KEY, raw);
      cachedViewedRaw = readViewedRaw();
    } catch {
      // Quota or blocked storage: keep the in-memory record for this tab.
    }
  }
  alertViewListeners.forEach((listener) => listener());
}

export function subscribeSessionAlertViews(listener: () => void): () => void {
  alertViewListeners.add(listener);
  return () => { alertViewListeners.delete(listener); };
}

export function sessionAlertViewedStamp(mid: string, sid: string): number {
  return loadViewedMap().get(alertViewKey(mid, sid)) ?? 0;
}

function alertEventStamp(s: Pick<Session, "completed_at" | "updated_at">): number {
  return Math.max(timeMs(s.completed_at), timeMs(s.updated_at));
}

/** Record that the owner opened/inspected an interrupted session at its current event watermark. */
export function markSessionAlertViewed(s: Pick<Session, "machine_id" | "session_id" | "completed_at" | "updated_at">) {
  const key = alertViewKey(s.machine_id, s.session_id);
  const stamp = Math.max(1, alertEventStamp(s));
  const current = loadViewedMap();
  if ((current.get(key) ?? 0) >= stamp) return;
  const next = new Map(current);
  next.delete(key);
  next.set(key, stamp);
  persistViewedMap(next);
}

/** Clear locally recorded viewed-interruption marks (for sign-out and tests). */
export function resetSessionAlertViews() {
  persistViewedMap(new Map());
}

/** Older inventories kept the task link after a successful turn but omitted its stop cause.
 * The Manager's completion watermark proves nothing about activity after that turn. */
function finishedTurn(s: Session): boolean {
  if (s.facets?.turn) return !s.facets.turn.open;
  if (s.work?.phase) return s.work.phase === "done";
  return !!s.completed_at && (!s.updated_at || Date.parse(s.completed_at) >= Date.parse(s.updated_at));
}

/** Whether a session stopped abnormally (as opposed to working, idle, or a normal/limit stop). */
export function sessionAbnormallyEnded(s: Session): boolean {
  const cause = s.capabilities?.stop_cause ?? "";
  if (s.archived || s.assistant || NORMAL_STOPS.has(cause)) return false;
  if (s.status === "interrupted") return true;
  const state = stateOf(s);
  if (state !== "offline" && state !== "idle" && state !== "unread") return false;
  if (s.turn_error) return s.turn_error_kind !== "usage_limit" && s.turn_error_kind !== "stopped";
  if (state !== "offline") return false;
  if (LOST_STOPS.has(cause) || s.facets?.turn?.open || s.work?.phase === "working") return true;
  return cause !== "idle" && !!s.todo && !finishedTurn(s);
}

export function isTodoClosed(todo: Todo): boolean {
  if (todo.done_at || todo.cancelled_at || todo.done_by === "cancelled") return true;
  const state = todo.supervision?.state;
  if (state === "cancelled") return true;
  return state === "accepted" && todo.kind !== "concern";
}

/** Busy as the manager counts it for archiving: working, starting, waiting for an answer, background work,
 *  running subagents or workflows. Awaiting the user's reply is not busy. */
export function isSessionArchiveBusy(s: Session): boolean {
  const st = stateOf(s);
  return Boolean(
    s.starting || s.status === "working" || s.status === "blocked" || st === "working" || st === "needs_you" ||
      s.background_working || s.background_waiting || (s.pending_interactions ?? 0) > 0 ||
      (s.background?.length ?? 0) > 0 || (s.background_count ?? 0) > 0 ||
      (s.running_subagents ?? 0) > 0 || s.subagents?.some((x) => x.running) ||
      (s.running_workflows ?? 0) > 0 || s.workflows?.some((x) => x.running),
  );
}

/** Whether an abnormally stopped session's linked task is already completed/closed. */
export function endedTaskDone(s: Session, todos?: readonly Todo[]): boolean {
  if (s.todo) {
    const todo = todos?.find((item) => item.id === s.todo!.id);
    if (todo) return isTodoClosed(todo);
  }
  return Boolean(s.completed_todo);
}

function forEachKnownSession(ctx: SessionAlertContext | undefined, visit: (row: Session) => boolean): boolean {
  if (!ctx) return false;
  if (ctx.sessions) {
    if (Array.isArray(ctx.sessions)) {
      for (const row of ctx.sessions) if (visit(row)) return true;
    } else {
      for (const list of Object.values(ctx.sessions)) {
        for (const row of list) if (visit(row)) return true;
      }
    }
  }
  if (ctx.sessionSummaries) {
    for (const row of ctx.sessionSummaries) if (visit(row)) return true;
  }
  if (ctx.taskRows) {
    for (const row of Object.values(ctx.taskRows)) if (visit(row)) return true;
  }
  return false;
}

function hasNewerSuccessor(s: Session, todoId: string, todo: Todo | undefined, ctx: SessionAlertContext | undefined): boolean {
  const selfAgent = todo?.agents?.find((a) => a.machine_id === s.machine_id && a.session_id === s.session_id);
  const isLeader = s.todo_role === "leader" || selfAgent?.source === "leader";
  const selfLinkedAt = timeMs(selfAgent?.linked_at);
  const selfUpdatedAt = timeMs(s.updated_at);

  const sessionsByKey = new Map<string, Session>();
  forEachKnownSession(ctx, (row) => {
    const key = alertViewKey(row.machine_id, row.session_id);
    const prev = sessionsByKey.get(key);
    if (!prev || timeMs(row.updated_at) >= timeMs(prev.updated_at)) sessionsByKey.set(key, row);
    return false;
  });

  if (todo?.agents?.length) {
    for (const a of todo.agents) {
      if (a.machine_id === s.machine_id && a.session_id === s.session_id) continue;
      if (a.dismissed_at || a.start_error) continue;
      if ((a.source === "leader") !== isLeader) continue;
      if (selfAgent?.released_at && !a.released_at) return true;
      const linkedAt = timeMs(a.linked_at);
      if (selfLinkedAt > 0 && linkedAt > selfLinkedAt) return true;
      if (selfUpdatedAt > 0 && linkedAt > selfUpdatedAt) return true;
      const other = sessionsByKey.get(alertViewKey(a.machine_id, a.session_id));
      if (other && !other.archived) {
        const otherState = stateOf(other);
        if (otherState === "working" || otherState === "needs_you") return true;
        if (selfUpdatedAt > 0 && timeMs(other.updated_at) > selfUpdatedAt) return true;
      }
    }
  }

  for (const other of sessionsByKey.values()) {
    if (other.machine_id === s.machine_id && other.session_id === s.session_id) continue;
    if (other.archived || other.todo?.id !== todoId) continue;
    if ((other.todo_role === "leader") !== isLeader) continue;
    const otherState = stateOf(other);
    if (otherState === "working" || otherState === "needs_you") return true;
    if (selfUpdatedAt > 0 && timeMs(other.updated_at) > selfUpdatedAt) return true;
  }

  return false;
}

/**
 * Strict 5-gate sidebar red-dot classification:
 * - "alert" (red dot) ONLY when:
 *   1. session ended abnormally,
 *   2. linked task is still open,
 *   3. no newer successor session is serving the same task,
 *   4. owner has not opened/viewed the session since it stopped, and
 *   5. stop cause is not "restart".
 * - "interrupted": ended abnormally, but failed one of gates 2–5 (demoted to neutral muted second line, no red dot).
 * - "none": not abnormally ended.
 */
export function sessionAlertState(s: Session, ctx?: SessionAlertContext): SessionAlertState {
  if (!sessionAbnormallyEnded(s)) return "none";

  // Gate 5: restart stops never raise a red dot.
  if ((s.capabilities?.stop_cause ?? "") === "restart") return "interrupted";

  // Gate 4: already opened/viewed since the stop.
  const eventAt = alertEventStamp(s);
  if (ctx?.active || ctx?.seenHeld) return "interrupted";
  const serverSeen = timeMs(s.seen_at);
  if (serverSeen > 0 && (eventAt <= 0 || serverSeen >= eventAt)) return "interrupted";
  const localViewed = ctx?.viewedStamp !== undefined ? ctx.viewedStamp : sessionAlertViewedStamp(s.machine_id, s.session_id);
  if (localViewed > 0 && (eventAt <= 0 || localViewed >= eventAt)) return "interrupted";

  // Gate 2: linked task must still be open.
  let todoId = s.todo?.id;
  let linkedTodo: Todo | undefined;
  if (todoId) {
    linkedTodo = ctx?.todos?.find((t) => t.id === todoId);
    if (linkedTodo) {
      if (isTodoClosed(linkedTodo)) return "interrupted";
      const selfAgent = linkedTodo.agents?.find((a) => a.machine_id === s.machine_id && a.session_id === s.session_id);
      if (selfAgent?.dismissed_at) return "interrupted";
    }
  } else {
    if (s.completed_todo?.id) return "interrupted";
    linkedTodo = ctx?.todos?.find((t) => !isTodoClosed(t) && (t.agents ?? []).some((a) =>
      a.machine_id === s.machine_id && a.session_id === s.session_id && !a.released_at && !a.dismissed_at));
    if (!linkedTodo) return "interrupted";
    todoId = linkedTodo.id;
  }

  // Gate 3: no newer successor session serving the same task.
  if (hasNewerSuccessor(s, todoId, linkedTodo, ctx)) return "interrupted";

  return "alert";
}

export function endedUnexpectedly(s: Session, ctx?: SessionAlertContext): boolean {
  return sessionAlertState(s, ctx) === "alert";
}
