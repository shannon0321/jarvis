// A short list each manager keeps for the owner (what waits on their decision, who asks to be paired), one copy per
// manager for every screen that shows it. The hub pushes its rows (lib/rows) and the page applies the passing of time
// itself; from a hub or manager that does not, the list is read by request: on a push, a return to the page, and every
// minute, which is also when that server's clock moves a row.
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { api, ApiError, credentialOwner, errorText, onCredentialChange } from "./api";
import { itemHeaders, shownManager } from "./manager-choice";
import type { RowKind } from "./rows/wire";
import { onRowsChange, onRowsMode, rowsAnswered, rowSets, rowsCold, rowsLoaded, rowsOn } from "./rows/store";
import type { RawRow } from "./rows/tables";

const POLL_MS = 60_000;
/** Longer than a browser's timer holds: it is set again then. */
const TIMER_MOST_MS = 2 ** 31 - 1;

export interface ManagerListOf<T extends object> {
  kind: RowKind;
  path: string;
  /** The key of the answer that holds the rows. */
  field: string;
  /** Only ever pushed: no route reads the list, so a hub or manager that pushes no rows of it has none. */
  pushed?: boolean;
  /** The window event that asks for a read by request. */
  event: string;
  decode: (row: RawRow) => T | undefined;
  compare: (a: T, b: T) => number;
  /** The row as it reads at `now` (null: it is over), and when that changes next by itself. */
  at: (row: T, now: number) => { row: T | null; next?: number };
}
/** `read`: the list was answered or refused; until then an empty one says nothing. */
interface Snapshot<T> { list: T[]; error?: string; read?: boolean }
interface Entry<T> { snapshot: Snapshot<T>; readers: number; asked: number; until: number; timer?: ReturnType<typeof setTimeout>; stop?: () => void }

export class ManagerList<T extends object> {
  private readonly none: Snapshot<T> = { list: [] };
  private entries = new Map<string, Entry<T>>();
  private listeners = new Map<string, Set<() => void>>();

  constructor(private of: ManagerListOf<T>) {
    onRowsChange(of.kind, (changes) => { for (const { scope } of changes) if (this.entries.has(scope)) this.derive(scope); });
    onRowsMode(() => {
      for (const [manager, entry] of this.entries) {
        if (!entry.readers) continue;
        if (rowsAnswered()) this.follow(manager, entry);
        else this.rest(entry); // between two logins nothing is asked: the next hello says how to go on
      }
    });
    onCredentialChange(() => this.reset());
  }

  /** The list as it was last known; a hub that pushes the rows has them whether or not a screen shows the list. */
  peek(manager: string): T[] {
    if (rowsLoaded(this.of.kind) && (this.entries.get(manager)?.until ?? 0) <= Date.now()) this.derive(manager, false);
    return (this.entries.get(manager)?.snapshot ?? this.none).list;
  }

  subscribe(manager: string, listener: () => void): () => void {
    this.entry(manager); // pushed rows are derived for whoever only follows them, too
    let set = this.listeners.get(manager);
    if (!set) this.listeners.set(manager, set = new Set());
    set.add(listener);
    return () => {
      set.delete(listener);
      if (!set.size) this.listeners.delete(manager);
    };
  }

  /** Reads the list again where it is read by request; pushed rows are as new as an answer would be. */
  load(manager: string): void {
    const entry = this.entries.get(manager);
    if (!entry?.readers || this.of.pushed || rowsOn(this.of.kind) && !rowsCold(this.of.kind)) return;
    if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
    const asked = ++entry.asked;
    const current = () => asked === entry.asked && this.entries.get(manager) === entry && !rowsLoaded(this.of.kind);
    api<Record<string, T[] | null | undefined>>(this.of.path, { headers: itemHeaders(manager) }).then((answer) => {
      if (current()) this.publish(manager, entry, answer[this.of.field]?.length ? answer[this.of.field]! : this.none.list);
    }, (error) => {
      if (!current()) return;
      // An older manager has no such list.
      if (error instanceof ApiError && (error.status === 404 || error.status === 405)) this.publish(manager, entry, this.none.list);
      else this.publish(manager, entry, entry.snapshot.list, errorText(error));
    });
  }

  use(manager: string): Snapshot<T> & { load: () => void } {
    const subscribe = useCallback((listener: () => void) => this.subscribe(manager, listener), [manager]);
    const read = useCallback(() => this.entries.get(manager)?.snapshot ?? this.none, [manager]);
    const snapshot = useSyncExternalStore(subscribe, read, read);
    useEffect(() => this.retain(manager), [manager]);
    const load = useCallback(() => this.load(manager), [manager]);
    return { ...snapshot, load };
  }

  /** Another login: nothing of the last one's stays. */
  reset(): void {
    for (const [manager, entry] of this.entries) {
      this.rest(entry);
      if (!entry.readers) this.entries.delete(manager);
      this.publish(manager, entry, this.none.list, undefined, true, false);
    }
  }

  private entry(manager: string): Entry<T> {
    let entry = this.entries.get(manager);
    if (!entry) this.entries.set(manager, entry = { snapshot: this.none, readers: 0, asked: 0, until: 0 });
    return entry;
  }

  private retain(manager: string): () => void {
    const entry = this.entry(manager);
    if (!entry.readers++) this.follow(manager, entry);
    return () => {
      if (--entry.readers) return;
      this.rest(entry);
    };
  }

  private rest(entry: Entry<T>): void {
    entry.asked++;
    entry.until = 0;
    clearTimeout(entry.timer);
    entry.stop?.();
    entry.stop = undefined;
  }

  private follow(manager: string, entry: Entry<T>): void {
    if (this.of.pushed) {
      if (rowsLoaded(this.of.kind)) this.derive(manager);
      else if (!rowsOn(this.of.kind)) this.publish(manager, entry, this.none.list, undefined, true, false);
      return;
    }
    const pushed = rowsLoaded(this.of.kind) || rowsOn(this.of.kind) && !rowsCold(this.of.kind);
    if (!pushed && entry.stop) return; // read by request already
    credentialOwner(); // the first look at a login announces it, which must not drop the read below
    this.rest(entry);
    if (rowsLoaded(this.of.kind)) return this.derive(manager);
    if (pushed) return; // the first rows are on their way
    const read = () => this.load(manager);
    const timer = window.setInterval(read, POLL_MS);
    window.addEventListener(this.of.event, read);
    window.addEventListener("focus", read);
    document.addEventListener("visibilitychange", read);
    entry.stop = () => {
      window.clearInterval(timer);
      window.removeEventListener(this.of.event, read);
      window.removeEventListener("focus", read);
      document.removeEventListener("visibilitychange", read);
    };
    read();
  }

  private derive(manager: string, tell = true): void {
    const rows = rowSets(this.of.kind).find((set) => set.scope === manager)?.rows;
    const entry = this.entry(manager);
    clearTimeout(entry.timer);
    entry.until = Infinity;
    if (!rows) return; // the manager has not reported yet: what the page knows of it stands
    const now = Date.now();
    const list: T[] = [];
    for (const raw of rows.values()) {
      const decoded = this.of.decode(raw);
      if (!decoded) continue;
      const { row, next } = this.of.at(decoded, now);
      if (row) list.push(row);
      if (next !== undefined && next > now) entry.until = Math.min(entry.until, next);
    }
    this.publish(manager, entry, list.sort(this.of.compare), undefined, tell);
    if (entry.readers && entry.until !== Infinity) entry.timer = setTimeout(() => this.derive(manager), Math.min(entry.until - now, TIMER_MOST_MS));
  }

  private publish(manager: string, entry: Entry<T>, list: T[], error?: string, tell = true, read = true): void {
    const was = entry.snapshot;
    const same = was.list === list || was.list.length === list.length && was.list.every((row, i) => row === list[i]);
    if (same && was.error === error && Boolean(was.read) === read) return;
    entry.snapshot = { list: same ? was.list : list, error, read };
    if (tell) this.listeners.get(manager)?.forEach((listener) => listener());
  }
}

/** The manager whose list is meant: the one named, else the one the app shows. */
export const listManager = (manager?: string): string => manager || shownManager();
