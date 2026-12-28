// The page's one copy of the lists the hub pushes row by row (AGENTS/protocol/protocol.md "Changed rows"), as a state
// machine without a socket, a clock or a request of its own: rows/store.ts gives it those. A set's digest names its
// content, so the page is in step with the hub exactly while the two digests are the same, however the frames came.
import { sameValue } from "../stable-lines";
import type { HelloRows, RowsFrame, RowsPage, WireRow } from "./wire";

export type RawRow = Record<string, unknown>;
export interface SetName { kind: string; scope: string }
type Change = Extract<RowsFrame, { is: "change" }>;

interface RowSet extends SetName {
  rows: Map<string, RawRow>;
  /** What `rows` hold; undefined until a read brought the set. */
  digest?: string;
  /** What the hub last said it holds; undefined while it has not named the set on this connection. */
  hub?: string;
  /** Out of step, or a frame could not be read: only a read puts it right. */
  dirty: boolean;
  /** The hello promised what this page missed, and it has not come yet. */
  replaying: boolean;
  /** Changes that came since the read now out started: its answer may be from before some of them. */
  held: Change[];
  /** The hub said something of the set since that read started. Otherwise the answer is what it holds. */
  news: boolean;
}

export interface RowsPort {
  read(sets: readonly SetName[], signal: AbortSignal): Promise<RowsPage>;
  /** Runs `run` after `ms`; returns what cancels it. */
  after(ms: number, run: () => void): () => void;
  visible(): boolean;
  /** These rows of a set changed, came or went. */
  changed(set: SetName, ids: readonly string[]): void;
  /** Which kinds come as rows may have changed. */
  mode(): void;
  /** No set of a kind came in time: the page reads that list the old way once. */
  cold(kind: string): void;
}

export const COALESCE_MS = 150;
export const COLD_MS = 3_000;
const RETRY_MS = 1_000;
const RETRY_MOST_MS = 30_000;
/** Reads in a row that failed or left a set behind before only news from the hub, the page or the owner starts another. */
export const READ_TRIES = 8;
/** Past this many the read's answer is judged by its digest alone. */
const HELD_MOST = 256;

const keyOf = (kind: string, scope: string) => `${kind}\n${scope}`;

export class RowTables {
  private sets = new Map<string, RowSet>();
  private granted = false;
  private legacy: ReadonlySet<string> = new Set();
  /** The read whose answer is on its way. */
  private reading?: AbortController;
  private failures = 0;
  private readFailed = false;
  private timer?: () => void;
  private due = Infinity;
  private waitsForPage = false;
  private coldTimer?: () => void;
  private wentCold = new Set<string>();

  constructor(private kinds: readonly string[], private port: RowsPort, private now: () => number) {}

  /** The hub sends this kind as rows. */
  on(kind: string): boolean { return this.granted && !this.legacy.has(kind); }
  /** The page holds at least one set of the kind. */
  loaded(kind: string): boolean { return this.of(kind).length > 0; }
  /** The page waited for the kind's first set long enough (RowsPort.cold). */
  isCold(kind: string): boolean { return this.wentCold.has(kind) && !this.loaded(kind); }
  /** The loaded sets of a kind. */
  of(kind: string): readonly { scope: string; rows: ReadonlyMap<string, RawRow> }[] {
    return [...this.sets.values()].filter((set) => set.kind === kind && set.digest !== undefined);
  }
  row(kind: string, scope: string, id: string): RawRow | undefined { return this.sets.get(keyOf(kind, scope))?.rows.get(id); }

  hello(rows: HelloRows | undefined): void {
    // An answer still out belongs to the connection before: the sets named now decide what is read again.
    this.stopReading();
    this.failures = 0;
    this.readFailed = false;
    this.granted = rows !== undefined;
    this.legacy = new Set(rows?.legacy);
    const named = new Map(rows?.sets.map((set) => [keyOf(set.kind, set.scope), set]));
    for (const [key, set] of this.sets) {
      set.held = [];
      // A replay that never came: the page's place in the stream may be past what it missed.
      if (set.replaying) set.dirty = true;
      set.replaying = false;
      if (!named.has(key)) set.hub = undefined; // its owner has not reported yet: what the page has stands
    }
    for (const { kind, scope, digest, replay } of named.values()) {
      const set = this.ensure(kind, scope);
      set.hub = digest;
      set.news = true;
      if (replay && !set.dirty) set.replaying = true;
      else set.dirty = set.digest !== digest;
    }
    this.port.mode();
    this.schedule(0);
    this.wentCold.clear();
    this.awaitFirst();
  }

  frame(frame: RowsFrame): void {
    if (!this.granted) return;
    if (frame.is === "legacy") {
      this.legacy = new Set(frame.kinds);
      this.port.mode();
      return;
    }
    if (frame.is === "off") {
      const set = this.sets.get(keyOf(frame.kind, frame.scope));
      if (!set) return;
      this.sets.delete(keyOf(frame.kind, frame.scope));
      this.port.changed(set, [...set.rows.keys()]);
      return;
    }
    const set = this.ensure(frame.kind, frame.scope);
    const inStep = !set.dirty;
    set.hub = frame.digest;
    set.news = true;
    if (frame.is === "ready") {
      set.held = [];
      set.replaying = false;
      set.dirty = set.digest !== frame.digest;
      this.failures = 0;
      this.readFailed = false;
    } else if (frame.is === "replay") {
      // A set that was out of step before the replay stays so: the replay only says what the hub holds now.
      if (inStep && set.replaying) this.apply(set, frame);
      else set.dirty = set.digest !== frame.digest;
      set.replaying = false;
    } else if (inStep && !set.replaying && set.digest === frame.base) {
      this.apply(set, frame);
    } else if (set.digest === frame.digest) { // a frame the page has the content of already
      set.held = [];
      set.dirty = false;
    } else {
      set.replaying = false;
      set.dirty = true;
      set.held.push(frame);
      if (set.held.length > HELD_MOST) set.held = [];
    }
    if (set.dirty) this.schedule(COALESCE_MS);
  }

  /** A frame of this set came that the page cannot read: what it has is not trusted any more. */
  unreadable(kind: string, scope: string): void {
    if (!this.granted) return;
    const set = this.ensure(kind, scope);
    set.dirty = true;
    set.replaying = false;
    set.held = [];
    set.hub = ""; // the digest of nothing: a read says what the hub holds
    set.news = true;
    this.schedule(COALESCE_MS);
  }

  /** The page is shown again. */
  resume(): void {
    this.failures = 0;
    this.readFailed = false;
    this.waitsForPage = false;
    this.schedule(0);
  }

  reset(): void {
    this.stopReading();
    this.coldTimer?.();
    this.coldTimer = undefined;
    this.wentCold.clear();
    this.sets.clear();
    this.granted = false;
    this.legacy = new Set();
    this.failures = 0;
    this.readFailed = false;
    this.waitsForPage = false;
  }

  private ensure(kind: string, scope: string): RowSet {
    const key = keyOf(kind, scope);
    let set = this.sets.get(key);
    if (!set) this.sets.set(key, set = { kind, scope, rows: new Map(), dirty: true, replaying: false, held: [], news: true });
    return set;
  }

  private apply(set: RowSet, change: { digest: string; rows: readonly WireRow[]; gone: readonly string[] }): void {
    const ids: string[] = [];
    for (const { id, row } of change.rows) {
      set.rows.set(id, row);
      ids.push(id);
    }
    for (const id of change.gone) if (set.rows.delete(id)) ids.push(id);
    set.digest = change.digest;
    this.port.changed(set, ids);
  }

  /** The kinds no set came of yet, which the page has not read the old way either. */
  private missing(): string[] { return this.kinds.filter((kind) => this.on(kind) && !this.loaded(kind) && !this.wentCold.has(kind)); }

  /** Gives the first set of each kind COLD_MS to come, then has the page read that list the old way. It runs only while no answer is
   *  on its way: a second download beside a slow one makes both slower. */
  private awaitFirst(): void {
    this.coldTimer?.();
    this.coldTimer = this.missing().length ? this.port.after(COLD_MS, () => {
      this.coldTimer = undefined;
      for (const kind of this.missing()) {
        this.wentCold.add(kind);
        this.port.cold(kind);
      }
    }) : undefined;
  }

  private stopReading(): void {
    this.reading?.abort();
    this.reading = undefined;
    this.timer?.();
    this.timer = undefined;
    this.due = Infinity;
  }

  private schedule(ms: number): void {
    if (this.reading || ![...this.sets.values()].some((set) => set.dirty && set.hub !== undefined)) return;
    if (!this.port.visible()) { this.waitsForPage = true; return; }
    if (this.failures) ms = Math.max(ms, Math.min(RETRY_MOST_MS, RETRY_MS * 2 ** (this.failures - 1)));
    const due = this.now() + ms;
    if (this.timer && this.due <= due) return;
    this.timer?.();
    this.due = due;
    this.timer = this.port.after(ms, () => { this.timer = undefined; this.due = Infinity; void this.read(); });
  }

  /** Whether a read waits for the page to be shown. */
  get waiting(): boolean { return this.waitsForPage; }

  private async read(): Promise<void> {
    const wanted = [...this.sets.values()].filter((set) => set.dirty && set.hub !== undefined);
    if (!wanted.length) return;
    if (!this.port.visible()) { this.waitsForPage = true; return; }
    const reading = this.reading = new AbortController();
    // Only pause the cold fallback while a healthy read is in flight; once a read fails, retries must not postpone it.
    if (!this.readFailed) {
      this.coldTimer?.();
      this.coldTimer = undefined;
    }
    for (const set of wanted) {
      set.held = []; // the hub had made these when it answers
      set.news = false;
    }
    // A failed read says nothing of the rows: the lists keep what they have, and a cold one says its own read's error.
    const page = await this.port.read(wanted.map(({ kind, scope }) => ({ kind, scope })), reading.signal).catch(() => undefined);
    if (this.reading !== reading) return;
    this.reading = undefined;
    if (page) {
      const answered = new Map(page.sets.map((set) => [keyOf(set.kind, set.scope), set]));
      for (const set of wanted) {
        const key = keyOf(set.kind, set.scope);
        if (this.sets.get(key) !== set) continue; // its owner went meanwhile
        const answer = answered.get(key);
        // Not complete on the hub any more: its `ready` frame names it again.
        if (answer) this.commit(set, answer.digest, answer.rows ?? []);
        else { set.hub = undefined; set.held = []; }
      }
    }
    this.readFailed = !page;
    if (page || !this.coldTimer) this.awaitFirst();
    const behind = [...this.sets.values()].some((set) => set.dirty && set.hub !== undefined);
    this.failures = !page || behind ? this.failures + 1 : 0;
    // The last try is not followed by another by itself.
    if (this.failures < READ_TRIES) this.schedule(COALESCE_MS);
  }

  private commit(set: RowSet, digest: string, rows: readonly WireRow[]): void {
    const before = set.rows;
    const next = new Map<string, RawRow>();
    const ids: string[] = [];
    for (const { id, row } of rows) {
      const had = before.get(id);
      const same = had !== undefined && sameValue(had, row);
      next.set(id, same ? had : row);
      if (!same) ids.push(id);
    }
    for (const id of before.keys()) if (!next.has(id)) ids.push(id);
    const first = set.digest === undefined;
    set.rows = next;
    set.digest = digest;
    if (ids.length || first) this.port.changed(set, ids);
    const held = set.held;
    set.held = [];
    for (let i = held.findIndex((frame) => frame.base === digest); i >= 0 && i < held.length && held[i]!.base === set.digest; i++) this.apply(set, held[i]!);
    if (!set.news) set.hub = set.digest;
    set.dirty = set.digest !== set.hub;
  }
}
