// How a machine's session list is kept from what the hub sends (AGENTS/protocol/protocol.md "Session deltas", the same rules as the
// app's SessionPatch). An older hub sends the whole list every time; a hub with sessions_delta sends it once on
// connect, then the sessions that changed (whole) and the ids that went, and leaves the Codex history out of both —
// the page has that from GET /api/v1/sessions.
import { sessionFromSnapshot } from "./session-entity";
import type { Session } from "./types";

export const SESSIONS_DELTA_FEATURE = "sessions_delta";

/** A delta over `base`: changed sessions replace theirs in place, new ones go after, gone ones go. */
export function applySessionDelta(base: Session[], upsert: Session[], remove: string[]): Session[] {
  const delta = new SessionDelta();
  delta.add(upsert, remove);
  return delta.apply(base);
}

/** Combine writes in wire order. Removing a row cancels its pending
 * insertion. Recreating it puts it after the surviving base and additions. */
export class SessionDelta {
  private removed = new Set<string>();
  private changed = new Map<string, Session>();

  add(upsert: Session[], remove: string[]) {
    for (const id of remove) {
      this.removed.add(id);
      this.changed.delete(id);
    }
    for (const row of upsert) this.changed.set(row.session_id, row);
  }

  apply(base: Session[]): Session[] {
    if (!this.removed.size && !this.changed.size) return base;
    const out: Session[] = [];
    const retained = new Set<string>();
    for (const row of base) {
      const id = row.session_id;
      if (this.removed.has(id)) continue;
      const next = this.changed.get(id);
      out.push(next ? sessionFromSnapshot(row, next) : row);
      retained.add(id);
    }
    for (const [id, row] of this.changed) if (!retained.has(id)) out.push(row);
    return out.length === base.length && out.every((row, i) => row === base[i]) ? base : out;
  }
}

const bySession = new WeakMap<Session[], Map<string, Session>>();
export function sessionRow(rows: Session[] | undefined, id: string) {
  if (!rows?.length) return;
  let index = bySession.get(rows);
  if (!index) {
    index = new Map(rows.map((row) => [row.session_id, row]));
    bySession.set(rows, index);
  }
  return index.get(id);
}

/** A whole list from the hub. From a delta hub it has no Codex history: the history the page already has stays. */
export function sessionSnapshot(list: Session[], over: Session[], deltaHub: boolean): Session[] {
  const previous = new Map(over.map((row) => [row.session_id, row]));
  const rows = list.map((row) => sessionFromSnapshot(previous.get(row.session_id), row));
  if (deltaHub) {
    const ids = new Set(list.map((s) => s.session_id));
    rows.push(...over.filter((s) => isCodexHistory(s) && !ids.has(s.session_id)));
  }
  return rows.length === over.length && rows.every((row, i) => row === over[i]) ? over : rows;
}

/**
 * The list from GET /api/v1/sessions over what the page has. While a delta hub's socket is connected, what it pushed
 * is newer than this answer can be (the request went out before): only the Codex history comes from it, the history
 * the page has included. No push carries it, so this answer is the only way its state moves (seen, gone offline,
 * #2425). Otherwise the answer is the whole truth.
 */
export function sessionRefreshed(rest: Session[], over: Session[], connectedToDeltaHub: boolean): Session[] {
  if (!connectedToDeltaHub) return rest;
  const ids = new Set(over.map((s) => s.session_id));
  const fresh = new Map(rest.filter(isCodexHistory).map((s) => [s.session_id, s]));
  const history = rest.filter((s) => isCodexHistory(s) && !ids.has(s.session_id));
  // History that is gone from the machine goes, the rest is the hub's copy; the pushed sessions stay as pushed.
  const kept: Session[] = [];
  for (const s of over) {
    if (!isCodexHistory(s)) kept.push(s);
    else {
      const row = fresh.get(s.session_id);
      if (row) kept.push(sessionFromSnapshot(s, row));
    }
  }
  const rows = [...kept, ...history];
  return rows.length === over.length && rows.every((row, i) => row === over[i]) ? over : rows;
}

/** A Codex session known only from its rollout on the machine (`source_kind: codex_history`). */
export function isCodexHistory(s: Session): boolean {
  return s.source_kind === "codex_history";
}
