// The page's row tables (rows/tables.ts) on its own socket, requests, clock and tab. Pushed rows are in the tables at
// once; what is worked out from them hears of it once per frame, however many frames of rows came meanwhile.
import { t } from "../../i18n";
import { api, credentialOwner } from "../api";
import { RowTables, type RawRow, type SetName } from "./tables";
import { decodeHelloRows, decodeRowsFrame, decodeRowsPage, type RowKind } from "./wire";

const KINDS: readonly RowKind[] = ["session", "todo", "decision", "pairing", "room", "reaction"];
/** Past this many the request names none and takes every set. */
const NAMED_SETS_MOST = 64;
/** A hidden tab runs no animation frames. */
const FLUSH_FALLBACK_MS = 100;

/** The rows of one set that changed, came or went since the last call; `ids` empty: the set is there now, with none. */
export interface RowsChange { scope: string; ids: ReadonlySet<string> }

const listeners = new Map<string, Set<(changes: readonly RowsChange[]) => void>>();
const modeListeners = new Set<() => void>();
/** The sets whose rows the page's lists have heard of. A kind whose last owner went stays here: it is known to be empty. */
const delivered = new Map<string, Set<string>>();
const waiters = new Set<() => void>();
let pending = new Map<string, Map<string, Set<string>>>();
let flushFrame: number | undefined;
let flushTimer: ReturnType<typeof setTimeout> | undefined;
let owner: string | undefined;

/** Tells what follows the rows of the changes still waiting for the next frame, now. */
export function flushRows(): void {
  if (flushFrame !== undefined) cancelAnimationFrame(flushFrame);
  clearTimeout(flushTimer);
  flushFrame = flushTimer = undefined;
  const changes = pending;
  pending = new Map();
  for (const [kind, scopes] of changes) {
    const held = new Set(tables.of(kind).map(({ scope }) => scope));
    delivered.set(kind, held);
    const said = [...scopes].map(([scope, ids]) => ({ scope, ids }));
    listeners.get(kind)?.forEach((listener) => listener(said));
  }
  waiters.forEach((waiter) => waiter());
}

function changed({ kind, scope }: SetName, ids: readonly string[]): void {
  let scopes = pending.get(kind);
  if (!scopes) pending.set(kind, scopes = new Map());
  const known = scopes.get(scope);
  if (known) for (const id of ids) known.add(id);
  else scopes.set(scope, new Set(ids));
  if (flushTimer !== undefined) return;
  flushTimer = setTimeout(flushRows, FLUSH_FALLBACK_MS);
  if (typeof requestAnimationFrame === "function") flushFrame = requestAnimationFrame(flushRows);
}

const shown = () => typeof document === "undefined" || document.visibilityState !== "hidden";

const tables = new RowTables(KINDS, {
  async read(sets, signal) {
    const asked = credentialOwner();
    const query = new URLSearchParams();
    if (sets.length <= NAMED_SETS_MOST) for (const { kind, scope } of sets) query.append("set", `${kind}/${scope}`);
    const page = decodeRowsPage(await api<unknown>(`/rows${query.size ? `?${query}` : ""}`, { signal }));
    // Another login's rows never reach this one's tables.
    if (!page || asked !== credentialOwner() || asked !== owner) throw new Error(t("paged-agents.invalid_page"));
    return page;
  },
  after(ms, run) {
    const timer = setTimeout(run, ms);
    return () => clearTimeout(timer);
  },
  visible: shown,
  changed,
  mode: modeChanged,
  cold: modeChanged,
}, Date.now);

function modeChanged(): void {
  modeListeners.forEach((listener) => listener());
  waiters.forEach((waiter) => waiter());
}

if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => { if (tables.waiting && shown()) tables.resume(); });
}

/** The hello's `rows`: which lists come as rows from now on, and how the page's copy stands to the hub's. */
export function rowsHello(value: unknown): void {
  const now = credentialOwner();
  if (owner !== now) resetRows();
  owner = now;
  tables.hello(decodeHelloRows(value));
}

export function rowsFrame(msg: Record<string, unknown>): void {
  if (owner !== credentialOwner()) return;
  const frame = decodeRowsFrame(msg);
  if (frame) tables.frame(frame);
  // A frame without a set is only a mark in the stream; one with a set that cannot be read leaves the set in doubt.
  else if (typeof msg.kind === "string" && msg.kind && typeof msg.scope === "string" && msg.scope) tables.unreadable(msg.kind, msg.scope);
}

export function resetRows(): void {
  const held = KINDS.flatMap((kind) => tables.of(kind).map(({ scope, rows }) => ({ kind, scope, ids: [...rows.keys()] })));
  owner = undefined;
  tables.reset();
  pending = new Map();
  for (const { kind, scope, ids } of held) changed({ kind, scope }, ids);
  flushRows();
  delivered.clear();
  modeChanged();
}

/** Whether this login's hello has said which lists come as rows. Between logins nothing is read in their place. */
export const rowsAnswered = (): boolean => owner !== undefined;

/** Whether the hub pushes this list's rows: nothing reads the list by request then, but once on a cold page. */
export const rowsOn = (kind: RowKind): boolean => tables.on(kind);
/** Whether the page holds the kind's rows. */
export const rowsLoaded = (kind: RowKind): boolean => tables.on(kind) && delivered.has(kind);
/** Whether it holds this set: until its owner has reported, a row the set lacks is not known to be gone. */
export const setLoaded = (kind: RowKind, scope: string): boolean => tables.on(kind) && Boolean(delivered.get(kind)?.has(scope));
/** Whether the page gave up waiting for the kind's first rows and read the list by request. */
export const rowsCold = (kind: RowKind): boolean => tables.isCold(kind) && !rowsLoaded(kind);
export const rowSets = (kind: RowKind): readonly { scope: string; rows: ReadonlyMap<string, RawRow> }[] => tables.of(kind);
export const rawRow = (kind: RowKind, scope: string, id: string): RawRow | undefined => tables.row(kind, scope, id);

export function onRowsChange(kind: RowKind, listener: (changes: readonly RowsChange[]) => void): () => void {
  let set = listeners.get(kind);
  if (!set) listeners.set(kind, set = new Set());
  const kept = set.add(listener);
  return () => void kept.delete(listener);
}
/** Runs when kinds start or stop coming as rows, and when the page stops waiting for the first of one (rowsCold). */
export function onRowsMode(listener: () => void): () => void {
  modeListeners.add(listener);
  return () => void modeListeners.delete(listener);
}

/** Settles once the kind's rows are here, or are not coming: its list is read by request then. */
export function rowsSettled(kind: RowKind): Promise<void> {
  const settled = () => !rowsOn(kind) || rowsLoaded(kind) || rowsCold(kind);
  if (settled()) return Promise.resolve();
  return new Promise((resolve) => {
    const waiter = () => {
      if (!settled()) return;
      waiters.delete(waiter);
      resolve();
    };
    waiters.add(waiter);
  });
}
