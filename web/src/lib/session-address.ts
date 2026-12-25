import type { Session } from "./types";

export interface SessionStoreSlice {
  sessions: Record<string, Session[]>;
  sessionSummaries: Session[];
  taskRows?: Record<string, Session>;
}

/** Older work cards can carry a qualified session ID in place of a bare ID. */
export function decodeSessionAddress(machineId?: unknown, sessionId?: unknown): { machineId?: string; sessionId?: string } {
  const raw = typeof sessionId === "string" ? sessionId.trim() : "";
  const machineValue = typeof machineId === "string" ? machineId.trim() : "";
  if (!raw.includes("/")) return { machineId: machineValue || undefined, sessionId: raw || undefined };
  const [machine, session, extra] = raw.split("/");
  if (extra !== undefined || !machine.trim() || !session.trim()) return {};
  return { machineId: machine.trim(), sessionId: session.trim() };
}

function matchesSession(s: Session, sid: string): boolean {
  return s.session_id === sid || Boolean(s.aliases?.includes(sid));
}

function findInTaskRows(taskRows: Record<string, Session> | undefined, machineId: string | undefined, sessionId: string): Session | undefined {
  if (!taskRows) return undefined;
  if (machineId) {
    const direct = taskRows[`${machineId}/${sessionId}`];
    if (direct && (!direct.machine_id || direct.machine_id === machineId)) return direct;
  }
  const bySid = taskRows[sessionId];
  if (bySid && (!machineId || bySid.machine_id === machineId)) return bySid;
  for (const row of Object.values(taskRows)) {
    if (row && (!machineId || row.machine_id === machineId) && matchesSession(row, sessionId)) return row;
  }
  return undefined;
}

/** Resolves a peer session's live row and canonical `(mid, sid)` across `sessions`, `sessionSummaries`, and `taskRows`. */
export function resolveA2ASession(
  store: SessionStoreSlice,
  machineId: string | undefined,
  sessionId: string | undefined,
  fallbackMid?: string,
): { session?: Session; mid?: string; sid?: string } {
  ({ machineId, sessionId } = decodeSessionAddress(machineId, sessionId));
  if (!sessionId) return { mid: machineId || fallbackMid };
  if (machineId) {
    const onMachine =
      (store.sessions[machineId] ?? []).find((s) => matchesSession(s, sessionId)) ??
      store.sessionSummaries.find((s) => s.machine_id === machineId && matchesSession(s, sessionId)) ??
      findInTaskRows(store.taskRows, machineId, sessionId);
    if (onMachine) return { session: onMachine, mid: onMachine.machine_id || machineId, sid: onMachine.session_id };
    return { mid: machineId, sid: sessionId };
  }
  for (const [mid, list] of Object.entries(store.sessions)) {
    const hit = list.find((s) => matchesSession(s, sessionId));
    if (hit) return { session: hit, mid: hit.machine_id || mid, sid: hit.session_id };
  }
  const summary = store.sessionSummaries.find((s) => matchesSession(s, sessionId));
  if (summary) return { session: summary, mid: summary.machine_id, sid: summary.session_id };
  const taskRow = findInTaskRows(store.taskRows, undefined, sessionId);
  if (taskRow) return { session: taskRow, mid: taskRow.machine_id || machineId || fallbackMid, sid: taskRow.session_id };
  return { mid: machineId || fallbackMid, sid: sessionId };
}
