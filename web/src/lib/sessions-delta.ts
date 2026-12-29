// A delta peer sends a live snapshot and keeps sending known IDs when they become
// on-demand history. A legacy peer sends the complete inventory on each change.
import { sessionFromSnapshot } from "./session-entity";
import type { Session } from "./types";

export const SESSIONS_DELTA_FEATURE = "sessions_delta";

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
    return mergedRows(out, base, (owner, prior) => this.changed.has(owner.session_id) && !this.changed.has(prior.session_id));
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

/** All surviving rows on one machine participate, including owners outside the update. */
export function aliasOwners(rows: Session[]) {
  const owners = new Map<string, Session | null>();
  for (const row of rows) {
    // A partial upsert cannot retire a waiting address. Its exact row has to
    // leave through a removal or a snapshot before another row can claim it.
    if (row.awaiting_first_message) owners.set(row.session_id, null);
    if (!row.aliases) continue;
    for (const id of row.aliases) {
      if (id === row.session_id) continue;
      const owner = owners.get(id);
      owners.set(id, owner === undefined || owner?.session_id === row.session_id ? row : null);
    }
  }
  return owners;
}

function mergedRows(rows: Session[], previous: Session[], supersedes: (owner: Session, prior: Session) => boolean) {
  const owners = aliasOwners(rows);
  if (owners.size) rows = rows.filter((row) => {
    const owner = owners.get(row.session_id);
    return !owner || !supersedes(owner, row);
  });
  return rows.length === previous.length && rows.every((row, i) => row === previous[i]) ? previous : rows;
}

/** An older source declared its inventory through source_kind. Explicit false is authoritative. */
function onDemand(row: Session) {
  return row.on_demand ?? isCodexHistory(row);
}

/** A delta snapshot covers live rows. Keep the on-demand rows already fetched for this machine. */
export function sessionSnapshot(list: Session[], over: Session[], deltaHub: boolean): Session[] {
  const previous = new Map(over.map((row) => [row.session_id, row]));
  const rows = list.map((row) => sessionFromSnapshot(previous.get(row.session_id), row));
  if (deltaHub) {
    for (const row of list) previous.delete(row.session_id);
    for (const row of previous.values()) if (onDemand(row)) rows.push(row);
  }
  return mergedRows(rows, over, (owner, prior) => deltaHub && !previous.has(owner.session_id) && previous.has(prior.session_id));
}

/** Merge only the part of GET that the socket does not own. A later push wins even
 * when it moved a row into history or explicitly deleted it during the request. */
export function sessionRefreshed(rest: Session[], over: Session[], deltaHub: boolean, complete = true, pushed?: ReadonlySet<string>): Session[] {
  if (!deltaHub && complete) return rest;
  const accepts = (row: Session) => !deltaHub || onDemand(row) && !pushed?.has(row.session_id);
  const fresh = new Map(rest.filter(accepts).map((row) => [row.session_id, row]));
  const rows: Session[] = [];
  for (const row of over) {
    const next = fresh.get(row.session_id);
    if (!accepts(row)) rows.push(row);
    else if (next) rows.push(sessionFromSnapshot(row, next));
    else if (!complete) rows.push(row);
  }
  for (const row of fresh.values()) if (!sessionRow(over, row.session_id)) rows.push(row);
  // A push takes precedence over GET, and GET over a retained partial-list row.
  return mergedRows(rows, over, (owner, prior) => accepts(prior) &&
    (!accepts(owner) || fresh.has(owner.session_id) && !fresh.has(prior.session_id)));
}

/** A Codex session known only from its rollout on the machine (`source_kind: codex_history`). */
export function isCodexHistory(s: Session): boolean {
  return s.source_kind === "codex_history";
}
