// The runtime sessions the hub pushed, decoded once, in the lists' order, and the selections the lists make of them. One
// table serves every list, count and lookup: a list is a query over it (session-query.ts), worked out again only when a
// row it takes, or would have taken, changed.
import { compareListIds, newerFirst, rowTime, sessionTuple, type RowTime } from "../session-identity";
import { decodeSessionRow } from "../session-row-decoder";
import { sameValue, stableValue } from "../stable-lines";
import type { ListCounts } from "../session-list";
import type { Session } from "../types";
import { isSessionFacts, sessionCounts, type Listed, type SessionQuery } from "./session-query";
import { onRowsChange, onRowsMode, rawRow, rowsLoaded, setLoaded, type RowsChange } from "./store";

interface Entry extends Listed { id: string; row: Session; at: RowTime }
interface RowChange { id: string; before?: Entry; after?: Entry }

const JOURNAL = 32;
const SELECTIONS_KEPT = 96;

const entries = new Map<string, Entry>();
let ordered: Entry[] | undefined = [];
let version = 0;
let journal: { version: number; changes: readonly RowChange[] }[] = [];
const selections = new Map<string, Selection>();
const listeners = new Set<() => void>();
/** How many rows the selections looked at: what the tests hold the work to. */
export const sessionRowsWork = { matched: 0, derived: 0 };

/** The rows one query takes, newest first. The same object until a change touches it. */
export class Selection {
  private counted?: ListCounts;
  private byId?: Map<string, Session>;
  readonly rows: readonly Session[];
  constructor(readonly query: SessionQuery, private taken: readonly Entry[], readonly at: number) {
    this.rows = taken.map((entry) => entry.row);
  }
  get total(): number { return this.taken.length; }
  get counts(): ListCounts {
    if (!this.counted) {
      const { foldedSupervisor } = this.query;
      const folded = foldedSupervisor ? listed().reduce((n, entry) => n + Number(foldedSupervisor(entry)), 0) : 0;
      this.counted = sessionCounts(this.taken, this.query, folded, `rows.${this.at}`);
    }
    return this.counted;
  }
  get index(): ReadonlyMap<string, Session> { return this.byId ??= new Map(this.taken.map((entry) => [entry.id, entry.row])); }
}

const byActivity = (a: Entry, b: Entry) => newerFirst(a.at, b.at) || compareListIds(a.id, b.id);
const listed = (): readonly Entry[] => ordered ??= [...entries.values()].sort(byActivity);

function entryOf(mid: string, sid: string, before: Entry | undefined): Entry | undefined {
  const raw = rawRow("session", mid, sid);
  if (!raw || !isSessionFacts(raw.f)) return;
  const decoded = decodeSessionRow(raw.s, mid);
  if (!decoded) return;
  const row = stableValue(before?.row, decoded);
  if (before && row === before.row && sameValue(before.f, raw.f)) return before;
  return { id: before?.id ?? sessionTuple(mid, sid), machine: mid, row, f: raw.f, at: rowTime(row.updated_at) };
}

function take(changed: readonly RowsChange[]): void {
  const changes: RowChange[] = [];
  for (const { scope, ids } of changed) {
    for (const sid of ids) {
      const id = sessionTuple(scope, sid);
      const before = entries.get(id);
      const after = entryOf(scope, sid, before);
      if (after === before) continue;
      if (after) entries.set(id, after);
      else entries.delete(id);
      changes.push({ id, before, after });
    }
  }
  if (changes.length) {
    ordered = undefined;
    version++;
    journal.push({ version, changes });
    if (journal.length > JOURNAL) journal = journal.slice(-JOURNAL);
  }
  // A set that came with no rows changes no list, and still says its computer has none.
  listeners.forEach((listener) => listener());
}
onRowsChange("session", take);
onRowsMode(() => listeners.forEach((listener) => listener()));

/** What changed after `at`, each row once from what it was then to what it is; undefined when that is no longer known. */
export function sessionChanges(at: number): ReadonlyMap<string, RowChange> | undefined {
  if (at === version) return new Map();
  if (!journal.length || journal[0]!.version > at + 1) return;
  const out = new Map<string, RowChange>();
  for (const batch of journal) {
    if (batch.version <= at) continue;
    for (const change of batch.changes) out.set(change.id, { ...change, before: out.has(change.id) ? out.get(change.id)!.before : change.before });
  }
  return out;
}

const touches = (query: SessionQuery, entry: Entry | undefined) => {
  if (!entry) return false;
  sessionRowsWork.matched++;
  return query.matches(entry) || Boolean(query.foldedSupervisor?.(entry));
};

/** The rows `query` takes now. */
export function selectSessions(query: SessionQuery): Selection {
  const kept = selections.get(query.key);
  if (kept) {
    selections.delete(query.key); // the one used longest ago goes first
    const changes = seen.get(kept) === version ? undefined : sessionChanges(seen.get(kept)!);
    if (seen.get(kept) === version || changes && ![...changes.values()].some(({ before, after }) => touches(query, before) || touches(query, after))) {
      seen.set(kept, version);
      selections.set(query.key, kept);
      return kept;
    }
  }
  sessionRowsWork.derived++;
  const next = new Selection(query, listed().filter((entry) => { sessionRowsWork.matched++; return query.matches(entry); }), version);
  seen.set(next, version);
  selections.set(query.key, next);
  if (selections.size > SELECTIONS_KEPT) selections.delete(selections.keys().next().value!);
  return next;
}
/** The version each kept selection is known to hold for. */
const seen = new WeakMap<Selection, number>();

export const sessionsVersion = (): number => version;
/** The hub's rows of a session, a list's summary of it; undefined for one it did not push. */
export const pushedSession = (mid: string, sid: string): Session | undefined =>
  rowsLoaded("session") ? entries.get(sessionTuple(mid, sid))?.row : undefined;
/** Every pushed session, newest first. */
export const pushedSessions = (): readonly Session[] => allRows.at === version ? allRows.rows : (allRows = { at: version, rows: listed().map((entry) => entry.row) }).rows;
let allRows: { at: number; rows: readonly Session[] } = { at: 0, rows: [] };
/** Whether the computer has listed its sessions: until it has, one the page lacks is not known to be gone. */
export const computerListed = (mid: string): boolean => setLoaded("session", mid);

/** Runs after the pushed sessions changed, or the hub started or stopped pushing them. */
export function onPushedSessions(listener: () => void): () => void {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}
