import { api, ApiError, credentialOwner, errorText } from "./api";
import { managerHeaderFor } from "./manager-choice";
import { t } from "../i18n";
import { sessionQuery, type SessionQuery } from "./rows/session-query";
import { onPushedSessions, selectSessions, sessionChanges, sessionsVersion, type Selection } from "./rows/sessions";
import { rowsAnswered, rowsLoaded, rowsOn, rowsSettled } from "./rows/store";
import { sameValue } from "./stable-lines";

export const SESSIONS_LIST_FEATURE = "sessions_list";
/** Asked for in the WebSocket URL: a `sessions_list` hint after a change also says the revision before it (`since`)
 *  and which rows changed (`changed`), so an open chat reads its row only when it is one of them (#6685). */
export const SESSIONS_LIST_CHANGES_FEATURE = "sessions_list_changes";
export const PAGE_SIZE = 50;
const JOURNAL_LIMIT = 16_384;
export function validCounts(value: unknown): value is ListCounts {
  const counts = value as Partial<ListCounts> | undefined;
  return !!counts && typeof counts.total === "number" && typeof counts.revision === "string" && !!counts.machine && !!counts.project && !!counts.group && !!counts.state;
}
// todo: `sessions_todo` (#6662), a to-do's id or "none"; waiting, pane_source and exclude_pane_source: the sidebar's
// quick filters (`sessions_quick_filters`, #6662); just_finished: the Just finished rows or the other seen ones
// (`sessions_just_finished`, #9751)
const FILTER_KEYS = ["state", "machine_id", "project", "group", "source", "provider", "q", "parent_session_id", "todo", "waiting", "pane_source", "exclude_pane_source", "just_finished", "supervisor", "directory"] as const;
export type ListFilters = Partial<Record<typeof FILTER_KEYS[number], string>>;

/** The query that counts what `filters` select. */
export const filterQuery = (filters: ListFilters) => new URLSearchParams({ counts: "1", ...filters }).toString();
export interface ListCounts {
  total: number;
  machine: Record<string, number>;
  /** Non-offline Agent roots by computer. Missing on older hubs or without roots=1. */
  active_agents_by_machine?: Record<string, number>;
  project: Record<string, number>;
  group: Record<string, number>;
  state: Record<string, number>;
  /** By open to-do, "" for none (`sessions_todo`, #6662); absent from an older hub. */
  todo?: Record<string, number>;
  /** By where the session was opened (`sessions_pane_source`): terminal, feishu, desktop, unknown. */
  pane_source?: Record<string, number>;
  /** How many of `state.working` only wait in the background (#6045); absent when none. */
  background_waiting?: number;
  background_waiting_working?: number;
  /** How many of `state.idle` are Just finished (#9751, `sessions_just_finished`); absent when none. */
  just_finished?: number;
  /** How many of `state.needs_you` only wait on held non-interrupting cards (P1/P2) for push grading. */
  held_needs?: number;
  /** How many supervisor Agents (`todo_role="leader"`) match the scope (`sessions_supervisor_filter`). */
  supervisors?: number;
  revision: string;
}
export interface ListPage<T> {
  sessions: T[];
  remove: string[];
  has_more: boolean;
  next_cursor?: string;
  revision: string;
  total: number;
  /** False while a computer in scope has not listed its sessions since the hub started (`unlisted_machines`): rows of
   *  it that are missing are not gone. An older hub sends neither. */
  complete?: boolean;
  unlisted_machines?: string[];
  /** Only when the read asked `with_counts=1` (`sessions_page_counts`): what `counts=1` with the same filters returns. */
  counts?: ListCounts;
}
export interface ListSnapshot<T> {
  rows: T[];
  loaded: boolean;
  loading: boolean;
  /** A page someone asked for is being read (Load more, infinite scroll). A background refresh sets only `loading`, so
   *  a Load more stays where it is while the list refreshes, and a click then queues its page (#9215). */
  loadingMore: boolean;
  error: string | null;
  total: number;
  counts: ListCounts | null;
  hasMore: boolean;
  supported: boolean | null;
}

export interface SessionListOptions<T> {
  /** Minimum gap for pushes. Explicit loads, retries and paging bypass it. */
  hintWindowMs?: number;
  /** Side data refreshed with a coalesced list read, never once per raw hint. */
  onRefresh?: () => void;
  summary?: boolean;
  /** Receives only this completed delta's net changes, including unloaded identities. Must not throw. */
  onDelta?: (upsert: T[], remove: string[]) => void;
  /** Whether the hub answers `with_counts=1` (`sessions_page_counts`, #4858): a refresh then reads its counts with the
   * page, one request instead of two. A page that comes back without them still gets the separate counts read. */
  pageCounts?: () => boolean;
  /** Read the list without the child sessions folded under a listed one (`roots=1`, `sessions_hierarchy`, #5120): rows,
   * totals and counts then hold each parent once, counted by its folded state. Only for a hub that advertises it. */
  roots?: boolean;
  /** false: the list's counts are never read (its snapshot's `counts` stays null). For a list that only shows rows. */
  counts?: boolean;
}

type PreparedDelta<T> = { overlay: Map<string, T | null>; changes: Map<string, T | null>; revision: string; total: number; counts?: ListCounts };
type Work = { generation: number; load: boolean; more: boolean; kind: "load" | "more" | null; promise?: Promise<void> };
class Rebaseline extends Error {}

// Only a pending GET is shared. A reset fences an earlier request even if the
// same user immediately opens the same view. The path includes the cursor.
const pendingReads = new Map<string, Promise<unknown>>();
const listOwner = (path: string) => JSON.stringify([credentialOwner(), managerHeaderFor(path)]);
function readList<T>(key: string, path: string): Promise<T> {
  const pending = pendingReads.get(key);
  if (pending) return pending as Promise<T>;
  const request = api<T>(path);
  pendingReads.set(key, request);
  const done = () => pendingReads.delete(key);
  void request.then(done, done);
  return request;
}

/** A lazy, bounded window over either session collection. Rows and snapshots are structurally shared.
 * While the hub pushes the runtime sessions' rows (lib/rows), a list over them is a selection of the page's one copy:
 * the same window, counts, order and changes, with no request. A query only the hub can answer (words) is still read.
 * `compare` must use the collection's newest-first transport order, not a presentation state/pin order.
 * Rejected reads also set `error`; invalidation is fire-and-forget and records errors without rejecting globally.
 */
export class SessionList<T> {
  private snapshot: ListSnapshot<T> = this.empty();
  private listeners = new Set<() => void>();
  private filters: ListFilters = {};
  private generation = 0;
  private owner?: string;
  private work: Work = { generation: 0, load: false, more: false, kind: null };
  // The frozen cursor never follows the delta checkpoint. Counts are not a row checkpoint either.
  private cursor?: string;
  private frozenRevision?: string;
  private checkpoint?: string;
  private frozen = new Map<string, T>();
  // Including unmaterialized identities is essential: a later frozen page may carry their stale copies.
  private overlay = new Map<string, T | null>();
  private prefixSize = PAGE_SIZE;
  private invalidationQueued = false;
  /** The next scheduled invalidation's read, shared by every hint in its window (`invalidate`). */
  private invalidationTimer?: ReturnType<typeof setTimeout>;
  /** When the last invalidation's read went out, then when it came back (0 when none): a hint inside the window waits
   *  for the window's end. */
  private invalidatedAt = 0;
  private lastFailure: "load" | "more" = "load";
  private summary: boolean;
  private roots: boolean;
  private onDelta?: (upsert: T[], remove: string[]) => void;
  private pageCounts: () => boolean;
  private counted: boolean;
  private readonly hintWindowMs: number;
  private onRefresh?: () => void;
  /** The selection of the pushed rows this list shows, and the version of them it was last held against. */
  private following?: Selection;
  private followedAt = 0;
  private detach?: () => void;
  /** Nobody watched when the pushed rows last changed: the next watcher has the list catch up. */
  private resting = false;

  constructor(
    private path: string,
    private identity: (row: T) => string,
    private compare: (a: T, b: T) => number,
    private onRows?: (rows: T[]) => void,
    private removeIdentity: (id: string) => string = (id) => id,
    options: SessionListOptions<T> = {},
  ) {
    this.hintWindowMs = options.hintWindowMs ?? 2_000;
    this.onRefresh = options.onRefresh;
    this.summary = options.summary ?? true;
    this.roots = options.roots ?? false;
    this.onDelta = options.onDelta;
    this.pageCounts = options.pageCounts ?? (() => false);
    this.counted = options.counts ?? true;
  }

  isSummary(): boolean { return this.summary; }

  /** Changing projection invalidates its bound cursors, but preserves filters and does not start a read. */
  setSummary(value: boolean): void {
    if (this.summary === value) return;
    this.summary = value;
    this.reset();
  }

  /** Leaving the folded children out (or taking them back) changes every row, total and cursor: like setSummary. */
  setRoots(value: boolean): void {
    if (this.roots === value) return;
    this.roots = value;
    this.reset();
  }

  getSnapshot = (): ListSnapshot<T> => this.snapshot;
  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    if (this.resting) { this.attach(); this.pushed(); }
    return () => { this.listeners.delete(listener); };
  };

  setFilters(filters: ListFilters): Promise<void> {
    const next: ListFilters = {};
    for (const key of FILTER_KEYS) if (filters[key]) next[key] = filters[key];
    if (!sameValue(next, this.filters)) {
      this.filters = next;
      this.reset();
      return this.load();
    }
    return this.snapshot.loaded ? (this.work.promise ?? Promise.resolve()) : this.load();
  }

  load(): Promise<void> {
    if (!this.work.promise && this.follow()) return Promise.resolve();
    return this.enqueue("load");
  }

  more(): Promise<void> {
    if (!this.snapshot.loaded) return this.load();
    if (!this.snapshot.hasMore || this.snapshot.supported === false) return Promise.resolve();
    if (this.following) {
      this.prefixSize += PAGE_SIZE;
      this.present(this.following, undefined);
      return Promise.resolve();
    }
    return this.enqueue("more");
  }

  retry(): Promise<void> {
    // A delta failure must not be mistaken for a next-page failure just because a frozen cursor still exists.
    return this.lastFailure === "more" && (this.snapshot.counts || !this.counted) ? this.more() : this.load();
  }

  /** A hint burst from a busy fleet (every working agent's update broadcasts a sessions_list notice) must not become
   *  a read per hint: the hints of one window share its read, also while a read is out (AGENTS/design/PRINCIPLES.md,
   *  fast and local-first). A hint read at once whenever a read was out kept a busy fleet's list reading back to back:
   *  `loading` never cleared, so Load more stayed hidden and a queued page never ran. */
  invalidate(): void {
    if (this.following || this.invalidationQueued) return;
    this.invalidationQueued = true;
    const generation = this.generation;
    queueMicrotask(() => {
      if (!this.current(generation) || !this.invalidationQueued) return;
      // inside the last read's window (none yet: invalidatedAt 0 is long past)
      const wait = this.invalidatedAt + this.hintWindowMs - Date.now();
      if (wait > 0) {
        // invalidationQueued stays set: further hints of this window return at once. The window's end clears it
        // first, or its own invalidate would return at once too and no hint would ever read again.
        this.invalidationTimer = setTimeout(() => {
          this.invalidationTimer = undefined;
          this.invalidationQueued = false;
          this.invalidate();
        }, wait);
        return;
      }
      this.invalidationQueued = false;
      this.invalidatedAt = Date.now();
      if (this.work.promise) this.work.load = true; // a window that ends during a read: one trailing read after it
      else this.load().catch(() => {});
    });
  }

  reset(): void {
    this.lastFailure = "load";
    this.generation++;
    this.owner = undefined;
    this.work = { generation: this.generation, load: false, more: false, kind: null };
    this.invalidationQueued = false;
    clearTimeout(this.invalidationTimer); // undefined (none pending) is a no-op
    this.invalidationTimer = undefined;
    this.invalidatedAt = 0;
    this.following = undefined;
    this.detach?.();
    this.detach = undefined;
    this.resting = false;
    this.clearBaseline();
  }

  /** What this list is as a query over the pushed rows; undefined where a request answers it. */
  private pushedQuery(): SessionQuery | undefined {
    return /^\/sessions(\?|$)/.test(this.path) && rowsOn("session") ? sessionQuery(new URLSearchParams(this.query({}).split("?")[1])) : undefined;
  }

  private attach(): void {
    this.resting = false;
    this.detach ??= onPushedSessions(this.pushed);
  }

  /** Shows the pushed rows from now on, when they are here and answer this list. */
  private follow(): boolean {
    this.attach();
    const query = this.pushedQuery();
    if (!query || !rowsLoaded("session")) return false;
    this.onRefresh?.();
    const next = selectSessions(query);
    // What a request left on screen keeps its place: the rows take over from it in one step.
    if (this.following !== next) this.present(next, this.following ? sessionChanges(this.followedAt) : undefined);
    this.followedAt = sessionsVersion();
    return true;
  }

  /** The pushed rows changed, or the hub started or stopped pushing them. */
  private pushed = (): void => {
    if (!this.listeners.size && !this.onRows && !this.onDelta) {
      this.detach?.();
      this.detach = undefined;
      this.resting = true;
      return;
    }
    if (this.following) {
      const query = this.pushedQuery();
      if (query && rowsLoaded("session")) {
        const next = selectSessions(query), since = this.followedAt;
        this.followedAt = sessionsVersion();
        if (next !== this.following) this.present(next, sessionChanges(since));
        return;
      }
      // Only a request can say what the list is now. Its rows stay on screen until the answer.
      this.following = undefined;
      this.checkpoint = undefined;
      if (rowsAnswered()) this.load().catch(() => {});
      return;
    }
    if (this.work.promise || !this.snapshot.loaded && this.snapshot.error === null || !rowsOn("session")) return;
    if (this.pushedQuery()) {
      if (rowsLoaded("session")) this.load().catch(() => {});
      return;
    }
    // Words are matched by the hub: its answer is asked for again only when a row it holds changed.
    const changes = sessionChanges(this.followedAt);
    this.followedAt = sessionsVersion();
    const held = this.candidates();
    if (!changes || [...changes.keys()].some((id) => held.has(id))) this.invalidate();
  };

  private present(next: Selection, changes: ReturnType<typeof sessionChanges>): void {
    this.following = next;
    const rows = this.stabilize(next.rows.slice(0, this.prefixSize) as T[]);
    const generation = this.generation;
    this.publish({ rows, loaded: true, supported: true, error: null, total: next.total, hasMore: next.total > this.prefixSize, ...(this.counted ? { counts: next.counts } : {}) });
    if (!changes || !this.onDelta || !this.current(generation)) return;
    const upsert: T[] = [], remove: string[] = [];
    for (const [id, { before, after }] of changes) {
      if (after && next.query.matches(after)) upsert.push(after.row as T);
      else if (before && next.query.matches(before)) remove.push(id);
    }
    if (upsert.length || remove.length) this.onDelta(upsert, remove);
  }

  private empty(): ListSnapshot<T> {
    return { rows: [], loaded: false, loading: false, loadingMore: false, error: null, total: 0, counts: null, hasMore: false, supported: null };
  }

  private clearBaseline(): void {
    this.cursor = undefined;
    this.frozenRevision = undefined;
    this.checkpoint = undefined;
    this.frozen = new Map();
    this.overlay = new Map();
    this.prefixSize = PAGE_SIZE;
    this.publish(this.empty());
  }

  private current(generation: number): boolean { return generation === this.generation; }

  private publish(patch: Partial<ListSnapshot<T>>): void {
    const next = { ...this.snapshot, ...patch };
    if (sameValue(this.snapshot.counts, next.counts)) next.counts = this.snapshot.counts;
    if (Object.keys(next).every((key) => Object.is(next[key as keyof ListSnapshot<T>], this.snapshot[key as keyof ListSnapshot<T>]))) return;
    const rowsChanged = next.rows !== this.snapshot.rows;
    this.snapshot = next;
    if (rowsChanged) this.onRows?.(next.rows);
    for (const listener of this.listeners) listener();
  }

  private enqueue(kind: "load" | "more"): Promise<void> {
    const owner = listOwner(this.path);
    if (this.owner && this.owner !== owner) this.reset();
    this.owner = owner;
    const work = this.work;
    if (work.kind !== kind) work[kind] = true;
    if (work.promise) return work.promise;
    // Defer startup so callers in the same turn share the promise, including subscriber callbacks.
    work.promise = Promise.resolve().then(async () => {
      if (!this.current(work.generation)) return;
      this.publish({ loading: true, error: null });
      try {
        while (this.current(work.generation) && (work.load || work.more)) {
          // a page someone asked for goes before a refresh: the frozen cursor does not depend on the checkpoint
          const next = work.more ? "more" : "load";
          work[next] = false;
          work.kind = next;
          this.publish({ loadingMore: next === "more" });
          if (next === "more") await this.readMore(work.generation);
          else {
            await this.refresh(work.generation);
            // the next window counts from when this read came back, not when it went out: a slow read still leaves
            // the list idle between a busy fleet's reads
            if (this.invalidatedAt && this.current(work.generation)) this.invalidatedAt = Date.now();
          }
        }
      } catch (error) {
        if (!this.current(work.generation)) return;
        this.lastFailure = work.kind ?? "load";
        work.load = work.more = false;
        this.publish({ error: errorText(error) });
        throw error;
      } finally {
        work.kind = null;
        work.promise = undefined;
        if (this.current(work.generation)) this.publish({ loading: false, loadingMore: false });
      }
    });
    return work.promise;
  }

  private query(extra: Record<string, string>): string {
    const [path, existing = ""] = this.path.split("?");
    const params = new URLSearchParams(existing);
    for (const key of [...FILTER_KEYS, "summary", "limit", "counts", "with_counts", "cursor", "since", "roots"]) params.delete(key);
    for (const key of FILTER_KEYS) if (this.filters[key]) params.set(key, this.filters[key]!);
    if (this.roots) params.set("roots", "1");
    for (const [key, value] of Object.entries(extra)) params.set(key, value);
    return `${path}?${params}`;
  }

  private read<R>(path: string, generation: number) {
    const key = JSON.stringify([this.owner, generation, this.checkpoint, path]);
    const read = readList<R>(key, path);
    const fence = () => {
      if (this.current(generation) && this.owner !== listOwner(this.path)) this.reset();
    };
    void read.then(fence, fence);
    return read;
  }

  private unsupported(error: unknown): boolean {
    return error instanceof ApiError && (error.status === 404 || (
      [400, 405, 501].includes(error.status) && (
        ["unsupported", "unsupported_feature", "not_supported"].includes(error.code ?? "") || /^unsupported\b/i.test(error.message)
      )
    ));
  }

  private expired(error: unknown): boolean {
    return error instanceof ApiError && error.status === 409 && ["cursor_expired", "revision_expired"].includes(error.code ?? "");
  }

  private async page(generation: number, extra: Record<string, string> = {}): Promise<ListPage<T> | null> {
    let response: Partial<ListPage<T>>;
    try {
      response = await this.read<Partial<ListPage<T>>>(this.query({ summary: this.summary ? "1" : "0", limit: String(PAGE_SIZE), ...extra }), generation);
    } catch (error) {
      if (!this.current(generation)) return null;
      if (!this.unsupported(error)) throw error;
      this.publish({ supported: false, loaded: true, hasMore: false });
      return null;
    }
    if (!this.current(generation)) return null;
    if (typeof response.has_more !== "boolean" || typeof response.revision !== "string" || typeof response.total !== "number" || !Array.isArray(response.remove)) {
      const rows = Array.isArray(response.sessions) ? response.sessions : [];
      this.publish({ rows: this.stabilize(rows), loaded: true, supported: false, total: rows.length, hasMore: false });
      return null;
    }
    if (!Array.isArray(response.sessions) || !response.revision || (response.has_more && !response.next_cursor)) {
      throw new Error(t("paged-agents.invalid_page"));
    }
    return response as ListPage<T>;
  }

  private async readCounts(generation: number): Promise<void> {
    if (!this.counted) return;
    try {
      const counts = await this.read<ListCounts>(this.query({ counts: "1" }), generation);
      if (!this.current(generation)) return;
      // Legacy hubs may ignore counts and answer with sessions. Never use that as a row baseline.
      if (validCounts(counts)) this.publish({ counts });
    } catch (error) {
      if (!this.current(generation)) return;
      if (!this.unsupported(error)) throw error;
      this.publish({ supported: false });
    }
  }

  /** The counts that came with a page (`with_counts`), to be published with the page's rows: rows and counts read
   *  together are shown together, so nothing on screen counts one read's rows by another's (lib/seen-outbox.ts
   *  heldCounts compares them). The separate read when they did not come, published when it answers. */
  private async pageCountsOrRead(generation: number, page: ListPage<T>): Promise<ListCounts | undefined> {
    if (validCounts(page.counts)) return page.counts;
    await this.readCounts(generation);
    return undefined;
  }

  private async refresh(generation: number, retry = true): Promise<void> {
    if (this.pushedQuery()) {
      await rowsSettled("session");
      if (!this.current(generation) || this.follow()) return;
    }
    this.followedAt = sessionsVersion();
    this.onRefresh?.();
    const withCounts = this.counted && this.pageCounts();
    const results = await Promise.allSettled([
      this.checkpoint && this.snapshot.supported !== false ? this.readDelta(generation, withCounts) : this.readFirst(generation, withCounts),
      withCounts ? undefined : this.readCounts(generation),
    ]);
    if (!this.current(generation)) return;
    const errors = results.flatMap((result) => result.status === "rejected" ? [result.reason] : []);
    // Capability/epoch recovery must not hide an independent authentication or network failure.
    const genuine = errors.findIndex((error) => !(error instanceof Rebaseline) && !this.expired(error));
    if (genuine !== -1) throw errors[genuine];
    if (retry && errors.length) {
      // The hub no longer knows this baseline. Its rows stay on screen until a fresh one takes their place, as deep as
      // the reader has loaded: emptying the list first flashed it blank at every hub restart.
      if (this.prefixSize > PAGE_SIZE) {
        await this.reread(generation, this.prefixSize);
        return;
      }
      this.checkpoint = undefined;
      await this.refresh(generation, false);
      return;
    }
    if (errors.length) throw errors[0];
    const result = results[0];
    if (result.status === "fulfilled" && result.value) this.commitDelta(generation, result.value);
  }

  private async readFirst(generation: number, withCounts = false): Promise<void> {
    const page = await this.page(generation, withCounts ? { with_counts: "1" } : {});
    if (!page || !this.current(generation)) return;
    const counts = withCounts ? await this.pageCountsOrRead(generation, page) : undefined;
    if (!this.current(generation)) return;
    this.frozen = new Map(page.sessions.map((row) => [this.identity(row), row]));
    this.overlay = new Map();
    this.prefixSize = PAGE_SIZE;
    this.cursor = page.has_more ? page.next_cursor : undefined;
    this.frozenRevision = page.revision;
    this.checkpoint = page.revision;
    this.publish({ rows: this.visible(), loaded: true, supported: this.snapshot.supported !== false, total: page.total, hasMore: !!this.cursor, ...(counts ? { counts } : {}) });
  }

  private async readDelta(generation: number, withCounts = false): Promise<PreparedDelta<T> | null> {
    const since = this.checkpoint!;
    const overlay = new Map(this.overlay);
    const changes = new Map<string, T | null>();
    let cursor: string | undefined;
    let target = since;
    let first = true;
    let total = this.snapshot.total;
    let counts: ListCounts | undefined;
    const cursors = new Set<string>();
    do {
      const page = await this.page(generation, { since, ...(cursor ? { cursor } : {}), ...(first && withCounts ? { with_counts: "1" } : {}) });
      if (!page || !this.current(generation)) return null;
      if (first && withCounts) {
        counts = await this.pageCountsOrRead(generation, page);
        if (!this.current(generation)) return null;
      }
      if (!first && target !== page.revision) throw new Error(t("paged-agents.inconsistent_delta"));
      first = false;
      target = page.revision;
      total = page.total;
      for (const id of page.remove) {
        const normalized = this.removeIdentity(id);
        overlay.set(normalized, null);
        changes.set(normalized, null);
      }
      for (const row of page.sessions) {
        const id = this.identity(row);
        overlay.set(id, row);
        changes.set(id, row);
      }
      if (overlay.size > JOURNAL_LIMIT) throw new Rebaseline();
      cursor = page.has_more ? page.next_cursor : undefined;
      if (cursor && cursors.has(cursor)) throw new Error(t("paged-agents.repeated_cursor"));
      if (cursor) cursors.add(cursor);
    } while (cursor);
    return { overlay, changes, revision: target, total, counts };
  }

  private commitDelta(generation: number, delta: PreparedDelta<T>): void {
    // Failed pages or counts leave both checkpoints and callbacks untouched, so retry sees all changes again.
    if (!this.current(generation)) return;
    this.overlay = delta.overlay;
    this.checkpoint = delta.revision;
    this.publish({ rows: this.visible(), total: delta.total, hasMore: !!this.cursor || this.candidateCount() > this.prefixSize, ...(delta.counts ? { counts: delta.counts } : {}) });
    // Publishing may synchronously reset/switch the list through onRows or a subscriber.
    if (!this.current(generation) || !this.onDelta) return;
    const upsert: T[] = [];
    const remove: string[] = [];
    for (const [id, row] of delta.changes) {
      if (row === null) remove.push(id);
      else upsert.push(row);
    }
    this.onDelta(upsert, remove);
  }

  private async readMore(generation: number): Promise<void> {
    if (!this.snapshot.hasMore || this.snapshot.supported === false) return;
    if (this.cursor) {
      let page: ListPage<T> | null;
      try { page = await this.page(generation, { cursor: this.cursor }); }
      catch (error) {
        if (!this.expired(error)) throw error;
        await this.reread(generation, this.prefixSize + PAGE_SIZE);
        return;
      }
      if (!page || !this.current(generation)) return;
      if (page.revision !== this.frozenRevision) throw new Error(t("paged-agents.inconsistent_page"));
      for (const row of page.sessions) this.frozen.set(this.identity(row), row);
      this.cursor = page.has_more ? page.next_cursor : undefined;
      // This page's revision/total belong to the original frozen view, not the newer delta checkpoint.
    }
    this.prefixSize += PAGE_SIZE;
    this.publish({ rows: this.visible(), hasMore: !!this.cursor || this.candidateCount() > this.prefixSize });
  }

  /** An expired frozen cursor: read a fresh view at least `depth` rows deep and swap it in at once, so the rows on
   * screen stay put instead of falling back to the first page (#4410). A revision change mid-read fails, without retry. */
  private async reread(generation: number, depth: number): Promise<void> {
    const frozen = new Map<string, T>();
    const cursors = new Set<string>();
    let cursor: string | undefined;
    const readRows = async (): Promise<ListPage<T> | null> => {
      let first: ListPage<T> | null = null;
      do {
        const page = await this.page(generation, cursor ? { cursor } : {});
        if (!page || !this.current(generation)) return null;
        if (first && page.revision !== first.revision) throw new Error(t("paged-agents.inconsistent_page"));
        first ??= page;
        for (const row of page.sessions) frozen.set(this.identity(row), row);
        cursor = page.has_more ? page.next_cursor : undefined;
        if (cursor && cursors.has(cursor)) throw new Error(t("paged-agents.repeated_cursor"));
        if (cursor) cursors.add(cursor);
      } while (cursor && frozen.size < depth);
      return first;
    };
    const [first] = await Promise.all([readRows(), this.readCounts(generation)]);
    if (!first || !this.current(generation)) return;
    this.frozen = frozen;
    this.overlay = new Map();
    this.cursor = cursor;
    this.frozenRevision = this.checkpoint = first.revision;
    this.prefixSize = depth;
    this.publish({ rows: this.visible(), total: first.total, hasMore: !!cursor || frozen.size > depth });
  }

  private candidates(): Map<string, T> {
    const rows = new Map(this.frozen);
    for (const [id, row] of this.overlay) {
      if (row === null) rows.delete(id);
      else rows.set(id, row);
    }
    return rows;
  }

  private candidateCount(): number { return this.candidates().size; }

  private visible(): T[] { return this.stabilize([...this.candidates().values()].sort(this.compare).slice(0, this.prefixSize)); }

  private stabilize(rows: readonly T[], shown: T[] = this.snapshot.rows): T[] {
    const old = new Map(shown.map((row) => [this.identity(row), row]));
    const next = rows.map((row) => {
      const had = old.get(this.identity(row));
      return had !== undefined && sameValue(had, row) ? had : row;
    });
    return next.length === shown.length && next.every((row, i) => row === shown[i]) ? shown : next;
  }
}
