import type { SessionRolloverWire } from "../../lib/continuity-wire";
import { t } from "../../i18n";
import { isPlanItem } from "../../lib/agent-plan";
import { ApiError, READ_TIMEOUT_MS, sessionHistoryNotFound, sessionPath } from "../../lib/api";
import { conversationDeleted } from "../../lib/conversation-deleted";
import type { FeedCache } from "../../lib/feed-cache";
import { FOLDED_RANGE_FEATURE, ITEM_UPSERTS_FEATURE, readItemsPage } from "../../lib/item-upserts";
import { sessionLoadError } from "../../lib/session-link";
import { ReadRetry, retryableRead } from "../../lib/read-retry";
import { SESSION_WATCHING_FEATURE } from "../../lib/rows/wire";
import { newestItemAt, QUIET_STREAM, RevWatch, streamQuiet } from "../../lib/stale-page";
import { getState, markConversationDeleted, type ItemsEvent } from "../../lib/store";
import { foldedItemRevisions, mergeItems } from "../../lib/transcript-items";
import type { Item, ItemsPage } from "../../lib/types";
import { FIRST_EXCHANGES, MAX_WINDOW_ITEMS, tailWindowStart } from "../../lib/visible-exchanges";
import { FoldExpansion, type FoldBatchRequest } from "./fold-expansion";
import { FoldRevisions } from "./fold-revisions";
import { transcriptCache, type TranscriptScope } from "./transcript-cache";
import { transcriptCoverage } from "./transcript-coverage";
import { earlierPages, type EarlierOptions, type EarlierStatus } from "./transcript-earlier";
import { transcriptLive, type LiveStatus } from "./transcript-live";
import { isPartialPage, pageQuery, readAfter, readBefore, requireCompletePage } from "./transcript-page";
import { historicalPrefix, transcriptRange } from "./transcript-range";
import { transcriptTail, type WindowState } from "./transcript-tail";

type PageSource = "empty" | "cache" | "preview" | "replacing" | "snapshot";
type NewestRead = "read" | "reconcile";
/** What a subscribe follows: a committed read, a journal the hub could not replay, or a new socket. */
type SubscribeAfter = "read" | "reset" | "reconnect";

const PAGE = pageQuery(FIRST_EXCHANGES);
const MAX_COLLAPSED_PAGES = 20;
/** How often the page looks whether its stream went quiet (lib/stale-page.ts). */
export const STALE_TICK_MS = 2000;
/** How long a hole in the pushed positions waits for the push that fills it. */
export const GAP_WAIT_MS = 1500;
/** Opening a chat reads the newest page, then subscribes; so does a page whose place in the updates the hub cannot
 *  replay. A stream that starts this soon after that read was sent is covered by it and by the replay that follows the
 *  subscribe, so either costs one read. */
export const OPENING_READ_MS = 2000;
/** Pages of a hole read forward before the newest page takes the view's place instead. */
const FORWARD_PAGES = 8;

// A page cut can leave a raw call or result beside a fold. All of these extend the work row across that cut.
function collapsedWork(item: Item) {
  return !isPlanItem(item) && ["fold", "thinking", "tool_use", "tool_result"].includes(item.kind);
}

export interface HistoryStatus extends EarlierStatus, LiveStatus, WindowState {
  history?: string;
  /** Replacements can keep the same history name. */
  replaceEpoch?: number;
  /** Only a verified newest window can reconcile delivery. */
  authoritative?: boolean;
  loading: boolean;
  /** The first read came or failed. A cache hit alone cannot settle it. */
  firstRead: boolean;
  readCompletion?: string;
  error: string;
  rollover?: SessionRolloverWire;
  loadingLater?: boolean;
}

type HistorySnapshot = HistoryStatus & { history: string; replaceEpoch: number };

export function initialHistoryStatus(cached: FeedCache | null): HistorySnapshot {
  return {
    items: cached?.items ?? [], history: cached?.history ?? "", replaceEpoch: 0,
    hasMore: cached?.hasMore ?? false, loading: !cached, firstRead: false,
    error: "", authoritative: false, loadingEarlier: false,
    preview: null, streamEnded: false, foregroundEnded: false,
  };
}

const hidden = () => document.visibilityState === "hidden";

/** Socket observations that must win over an outstanding newest-page read. */
function pendingPage(history = "", replay?: ItemsEvent) {
  const items: Item[] = replay?.items ?? [];
  const revisions: Item[] = [];
  return { history, items, revisions, replay };
}

export interface HistoryOptions {
  starting?: boolean;
  completion?: string;
  updatedAt?: string;
  rev?: number;
}

/** Own one watch's HTTP reads, cursors and replacement state for the lifetime of the mounted chat. */
export function transcriptHistory(
  scope: TranscriptScope & { initial: HistorySnapshot },
  options: () => HistoryOptions,
  show: (snapshot: HistorySnapshot) => void,
  sendSubscription: (covered: number, cursor?: string) => void,
) {
  const { mid, sid, initial } = scope;
  let dead = false;
  // Successive pushes can arrive before React commits the first one.
  let state = initial;
  const publish = (change: Partial<HistorySnapshot>) => {
    if (dead) return;
    const keys = Object.keys(change) as (keyof HistoryStatus)[];
    if (keys.every((key) => state[key] === change[key])) return;
    state = { ...state, ...change };
    show(state);
  };
  const updateItems = (update: (items: Item[]) => Item[]) => publish({ items: update(state.items) });
  const path = sessionPath(mid, sid);
  const revs = new RevWatch(options().rev);
  let starting = options().starting;
  let newestRead: AbortController | undefined;
  let requestedCompletion: string | undefined;
  let subscribed = false;
  let itemCursor: string | undefined;
  const coverage = transcriptCoverage();
  /** A hole being read forward. Rows pushed meanwhile are newer than the ones it brings. */
  let forward: { controller: AbortController; pushed: Set<string> } | undefined;
  /** A sync asked for while a read was out or the page hidden. */
  let wanted = false;
  let gapTimer: number | undefined;
  const retry = new ReadRetry();
  const resets = new ReadRetry();
  /** When the newest read was sent since the socket came, the last committed one was sent, and the one a subscribe goes
   *  with, while that subscribe waits for its `watching`. */
  let sentAt = 0;
  let committedAt = 0;
  let opening = 0;
  const supersededHistories = new Set<string>();
  let historyMissing = false;
  let source: PageSource = initial.loading ? "empty" : "cache";
  let pending = pendingPage();
  let lastArrival = Date.now();
  let checkedFor: string | undefined;
  // A refused first read can still receive its page from the watch before the timeout.
  let refused: number | undefined;

  const clearCursors = () => {
    coverage.clear();
    itemCursor = undefined;
  };
  const verified = () => source === "snapshot" && !coverage.incomplete();
  const acceptHistory = (next: string) => {
    if (next === state.history || !state.history) return true;
    if (!supersededHistories.has(next)) rewritten(next);
    return false;
  };
  const folds = new FoldExpansion(acceptHistory, () => state.items);
  const foldRevisions = new FoldRevisions(path);
  const tail = transcriptTail(() => state, publish, folds);
  const live = transcriptLive(publish, tail.items, coverage.cursor);
  const tailSnapshot = () => ({ items: tail.items(), hasMore: tail.hasMore(), history: state.history });
  const cache = transcriptCache(scope,
    () => !dead && !historyMissing && verified() ? tailSnapshot() : undefined);
  const earlier = earlierPages(publish, () => !dead && source !== "replacing" && !historyMissing && tail.earlierCursor() !== undefined);
  const checkPrefix = (page: ItemsPage, before: number | undefined) => {
    if (tail.laterCursor() !== undefined && (before === undefined || !historicalPrefix(page, before))) {
      throw new Error(t("lib-api.item_page_incomplete"));
    }
  };
  async function readCollapsedPrefix(before: number, signal: AbortSignal): Promise<ItemsPage> {
    const pages: ItemsPage[] = [];
    let cursor = before;
    while (true) {
      const page = await readBefore(path, cursor, signal);
      requireCompletePage(page);
      if (signal.aborted || (page.history && state.history && page.history !== state.history)) return page;
      checkPrefix(page, cursor);
      pages.push(page);
      const next = page.items[0]?.seq;
      if (!page.has_more || next === undefined || next >= cursor || pages.length === MAX_COLLAPSED_PAGES ||
          !page.items.every((item) => item.seq < cursor && collapsedWork(item))) {
        if (pages.length === 1) return page;
        // Commit the prefix once so scroll anchoring sees the full prepend.
        return { ...page, to_seq: pages[0].to_seq, items: pages.reverse().flatMap((part) => part.items) };
      }
      cursor = next;
    }
  }
  const loadEarlier = (options?: EarlierOptions) => {
    const before = tail.earlierCursor();
    const first = state.items[0];
    return earlier.load({
      path, before,
      read: options?.continueCollapsed && before !== undefined && first && collapsedWork(first)
        ? (signal) => readCollapsedPrefix(before, signal) : undefined,
      apply(page) {
        if (page.history && !acceptHistory(page.history)) return false;
        // A page requested at an old head cannot bridge a window trimmed past it.
        if (before !== undefined && (state.items[0]?.seq ?? Infinity) > before) return false;
        checkPrefix(page, before);
        tail.applyEarlier(page.items, Boolean(page.has_more));
        return true;
      },
    }, options);
  };
  const liveCoverageComplete = () => !coverage.incomplete() && (tail.items().at(-1)?.seq ?? 0) <= coverage.cursor();
  const joinWindow = () => {
    const through = tail.laterCursor();
    const first = tail.items()[0]?.seq ?? Infinity;
    if (through === undefined || through < first - 1 || !liveCoverageComplete()) return;
    tail.joinWindow();
  };
  const windowCommitted = () => {
    joinWindow();
    const receipt = Symbol();
    publish({ earlierPage: receipt, error: "" });
    return receipt;
  };
  const range = transcriptRange(path, {
    history: () => !dead && source === "snapshot" && state.history ? state.history : undefined,
    laterCursor: tail.laterCursor,
    acceptHistory,
    publish,
    open(before, after) {
      earlier.reset();
      folds.clear();
      foldRevisions.clear();
      tail.openWindow(mergeItems(before.items, after.items), after.to_seq, Boolean(before.has_more));
      return windowCommitted();
    },
    append(after) {
      tail.appendWindow(after.items, after.to_seq);
      return windowCommitted();
    },
  });
  const disownReads = () => {
    earlier.reset();
    range.cancel();
    folds.clear();
    foldRevisions.clear();
  };
  const endRefused = (error = "") => {
    clearTimeout(refused);
    refused = undefined;
    publish({ error, loading: false, firstRead: true });
    if (error) retry.later(sync);
    else if (wanted) sync();
  };
  const recovered = () => {
    historyMissing = false;
    publish({ error: "", authoritative: verified() });
  };
  // The newest page may start beyond the cached tail. Showing both would hide the gap.
  const skipsCached = (page: Item[]) => page.length > 0 && page[0].seq > (initial.items.at(-1)?.seq ?? Infinity);
  const applyRevisedFold = (fold: Item, rows: Item[]) => {
    tail.revise(fold, rows);
    if (!newestRead) cache.schedule();
  };
  const remember = (batch: Item[], cursor?: string) => {
    const revise = getState().features.includes(FOLDED_RANGE_FEATURE);
    if (newestRead || source !== "snapshot") {
      pending.items = mergeItems(pending.items, batch);
      if (revise) pending.revisions = mergeItems(pending.revisions, batch.filter((row) => !row.fold));
    }
    const hidden = tail.reduce({ kind: "upsert", batch, revise });
    publish({ authoritative: verified() });
    for (const [fold, rows] of hidden ?? []) foldRevisions.refresh(fold, rows, state.history, cursor, applyRevisedFold);
    if (coverage.incomplete()) cache.cancel();
    else if (!newestRead) cache.schedule();
    if (!newestRead) joinWindow();
  };

  // Display the last committed view while collecting events for the replacement history.
  function rewritten(nextHistory = "", mode: NewestRead = "read") {
    const previous = source === "replacing" ? pending.history : state.history;
    if (nextHistory && previous && previous !== nextHistory) supersededHistories.add(previous);
    disownReads();
    cache.discard();
    live.beginReplacement();
    source = "replacing";
    publish({ authoritative: false });
    clearCursors();
    tail.clear();
    pending = pendingPage(nextHistory);
    clearTimeout(gapTimer);
    gapTimer = undefined;
    if (hidden()) {
      newestRead?.abort();
      newestRead = undefined;
      cancelForward();
      wanted = true;
    } else void readPage(mode);
  }

  const subscribe = (after: SubscribeAfter = "read") => {
    if (dead || conversationDeleted(mid, sid)) return;
    // If the first watch disconnected before its update cursor arrived, ask for an authoritative page.
    const resumeItems = itemCursor ?? (after === "reconnect" && subscribed && getState().features.includes(ITEM_UPSERTS_FEATURE) ? "unconfirmed" : undefined);
    opening = after === "read" ? committedAt : after === "reset" ? sentAt : 0;
    sendSubscription(source === "snapshot" ? coverage.cursor() : 0, source === "snapshot" ? resumeItems : undefined);
    subscribed = true;
  };

  /** The one way this page catches up: read the newest page, merge it into what is shown, and read forward to it when
   *  it starts past the last row held. Pushes that arrive meanwhile win. One read at a time: a call while one is out, or
   *  while the page is hidden, is kept for afterwards. */
  const sync = () => {
    if (dead) return;
    if (newestRead || forward || refused !== undefined || hidden()) {
      wanted = true;
      return;
    }
    void readPage();
  };
  const queueSync = () => {
    // Schedule once per gap so frequent pushes cannot postpone the fill.
    gapTimer ??= window.setTimeout(() => {
      gapTimer = undefined;
      sync();
    }, GAP_WAIT_MS);
  };

  // Follow advancing pages. The newest page takes over when the hole is larger than a bounded number of them.
  const readForward = async (signal: AbortSignal, pushed: Set<string>) => {
    for (let n = 0; n < FORWARD_PAGES && coverage.incomplete(); n++) {
      const from = coverage.cursor();
      const page = await readAfter(path, from, signal);
      if (signal.aborted) return;
      if (isPartialPage(page)) previewPartial(page);
      requireCompletePage(page);
      if (page.history && !acceptHistory(page.history)) return;
      const through = page.to_seq ?? page.items.at(-1)?.seq ?? from;
      if ((page.from_seq ?? from) > coverage.cursor() || (page.more_after && through <= from)) break;
      coverage.observe(page.from_seq ?? from, through, Boolean(page.more_after), true);
      remember(page.items.filter((row) => !pushed.has(row.id)));
      live.latestChanged();
      lastArrival = Date.now();
      if (!page.more_after) break;
    }
    if (coverage.incomplete()) rewritten(state.history);
    else {
      recovered();
      cache.schedule();
    }
  };
  const cancelForward = () => {
    forward?.controller.abort();
    forward = undefined;
  };
  const closeGap = async () => {
    const controller = new AbortController();
    const reading = forward = { controller, pushed: new Set<string>() };
    clearTimeout(gapTimer);
    gapTimer = undefined;
    try {
      await readForward(controller.signal, reading.pushed);
    } catch (e) {
      if (!controller.signal.aborted && retryableRead(e)) retry.later(sync);
    } finally {
      if (forward === reading) forward = undefined;
    }
  };

  /** The hub says when a stream it lost has started again (lib/rows/wire.ts SESSION_WATCHING_FEATURE). */
  const hearsStarts = () => getState().features.includes(SESSION_WATCHING_FEATURE);
  const watching = () => {
    if (dead || !subscribed) return;
    const openedAt = opening;
    opening = 0;
    if (openedAt && source === "snapshot" && !coverage.incomplete() && Date.now() - openedAt < OPENING_READ_MS) return;
    retry.reset();
    sync();
  };
  // The hub's journal cannot say what this page missed. The rows shown stay: watch from here again, and the newest page
  // brings what changed. A hub that keeps refusing is asked less and less often.
  const watchAgain = () => {
    subscribe("reset");
    if (!hearsStarts()) sync();
  };
  let journalLost = false;
  const itemReset = () => {
    itemCursor = undefined;
    if (journalLost) resets.later(watchAgain);
    else watchAgain();
    journalLost = true;
  };

  // The safety net (lib/stale-page.ts). Not while a refused first read waits for the backlog: that read is the one asked
  // for, and the runtime refuses this one too.
  const checkStale = () => {
    if (dead || newestRead || forward || refused !== undefined || source === "replacing" || historyMissing || hidden()) return;
    if (!streamQuiet({
      updatedAt: options().updatedAt, lastItemAt: newestItemAt(tail.laterCursor() === undefined ? state.items : tail.items()),
      revUnread: revs.unread, revMovedAt: revs.movedAt, lastArrival, checkedFor, now: Date.now(),
    })) return;
    performance.mark(QUIET_STREAM);
    sync();
  };
  // A partial backlog can help a reader offline. It cannot advance the durable
  // cursor, certify a replacement, or supersede an already visible snapshot.
  const previewPartial = (page: ItemsPage) => {
    if (page.invalidRows) {
      coverage.block();
      cache.cancel();
      if (source === "snapshot" || !newestRead) queueSync();
    }
    if ((source === "empty" || source === "preview") && (!state.history || !page.history || page.history === state.history)) {
      if (page.history) publish({ history: page.history });
      source = "preview";
      tail.reduce({ kind: "preview", batch: page.items });
    }
    publish({ authoritative: false, loading: false });
    if (source !== "snapshot") publish({ error: sessionLoadError(t("lib-api.item_page_incomplete")) });
  };
  const onItems = (e: ItemsEvent) => {
    if (dead) return;
    if (e.item_reset) return itemReset();
    const known = source === "replacing" ? pending.history : state.history;
    if (e.history && supersededHistories.has(e.history)) return;
    if (isPartialPage(e)) return previewPartial(e);
    if (e.history && known && e.history !== known) rewritten(e.history);
    if (e.item_cursor && (!coverage.blocked() || e.has_more !== undefined)) itemCursor = e.item_cursor;
    if (itemCursor) {
      journalLost = false;
      resets.reset();
    }
    if (source === "replacing") {
      if (e.history) pending.history = e.history;
      pending.items = mergeItems(pending.items, e.items);
      notePushCoverage(e);
      if (e.has_more !== undefined) pending.replay = e;
      if (!newestRead && pending.replay) {
        // A failed/refused GET may recover from the authoritative newest page on the socket.
        commitPage(pending.replay);
        retry.reset();
        endRefused();
      }
      return;
    }
    if (e.history) publish({ history: e.history });
    if (newestRead && e.history) pending.history = e.history;
    const batch = e.items;
    for (const row of batch) forward?.pushed.add(row.id);
    if (e.has_more !== undefined) {
      // Both transports commit a newest page with its pagination and span together.
      commitPage(e);
      retry.reset();
      if (newestRead) pending = pendingPage(e.history ?? state.history, e);
      if (refused) endRefused();
    } else {
      notePushCoverage(e);
      remember(batch, e.item_cursor);
      live.latestChanged();
    }
    const gap = !verified();
    lastArrival = Date.now();
    if (gap) queueSync();
    else if (gapTimer !== undefined) {
      clearTimeout(gapTimer);
      gapTimer = undefined;
    }
  };

  function notePushCoverage(e: ItemsEvent) {
    if (e.to_seq === undefined) return;
    const from = e.from_seq ?? (source === "snapshot" ? coverage.cursor() : (e.items[0]?.seq ?? e.to_seq + 1) - 1);
    coverage.observe(from, e.to_seq, Boolean(e.more_after));
  }

  const reconnected = () => {
    // A second connection can replace the socket while the first reconnect's
    // HTTP read is pending. That read does not subscribe again on success.
    if (dead || (newestRead && !subscribed && source !== "replacing")) return;
    sentAt = 0;
    subscribe("reconnect");
    retry.reset();
    // The replay brings the new rows. The newest page brings what changed in the ones held: now from a hub that does not
    // say when the stream runs again, else once it does.
    if (source !== "snapshot" || historyMissing || coverage.blocked() || !hearsStarts()) sync();
  };
  function commitPage(p: ItemsPage) {
    const { history } = state;
    const received = p.items;
    const start = tailWindowStart(received, FIRST_EXCHANGES, MAX_WINDOW_ITEMS);
    const batch = start ? received.slice(start) : received;
    const changed = Boolean(p.history && history && p.history !== history);
    const newGeneration = source === "replacing" || changed;
    const active = source === "snapshot" && !changed && coverage.cursor() > 0;
    // The same history cannot have lost every row: an empty answer brings nothing to a page that has some.
    const emptied = !batch.length && !(active && p.history);
    const replace = newGeneration || source === "preview" || emptied || (!active && skipsCached(batch));
    const through = p.to_seq ?? batch.at(-1)?.seq ?? 0;
    const from = p.from_seq ?? (batch[0]?.seq ?? through) - 1;
    if (replace) disownReads();
    if (changed && source !== "replacing") {
      clearCursors();
      if (pending.history !== p.history) pending = pendingPage();
    }
    if (changed) supersededHistories.add(history);
    if (newGeneration) {
      tail.release();
      publish({ replaceEpoch: state.replaceEpoch + 1 });
    }
    const nextHistory = p.history || pending.history || history;
    tail.reduce({ kind: "snapshot", batch, pushes: pending.items, more: Boolean(p.has_more) || start > 0, active, replace });
    for (const [fold, rows] of foldedItemRevisions(tail.items(), pending.revisions) ?? []) {
      foldRevisions.refresh(fold, rows, nextHistory, itemCursor, applyRevisedFold);
    }
    publish({ history: nextHistory });
    if (newGeneration) live.finishReplacement();
    source = "snapshot";
    pending = pendingPage();
    if (active && !replace && !coverage.blocked()) coverage.observe(from, through, false, true);
    else coverage.snapshot(through);
    recovered();
    joinWindow();
    if (coverage.incomplete()) {
      cache.cancel();
      queueSync();
    } else {
      clearTimeout(gapTimer);
      gapTimer = undefined;
      cache.save(tailSnapshot());
    }
    live.latestChanged();
  }

  async function readPage(mode: NewestRead = "read") {
    if (dead) return;
    newestRead?.abort();
    cancelForward();
    retry.stop();
    wanted = false;
    newestRead = new AbortController();
    // A verified page stays verified, and on screen, while a newer one is read.
    const silent = source === "snapshot" && !historyMissing && !coverage.blocked();
    if (source === "snapshot") pending = pendingPage();
    else if (source !== "replacing") pending.history = "";
    const { signal } = newestRead;
    const { completion: forCompletion, updatedAt: forUpdate } = options();
    const at = sentAt = Date.now();
    const sent = revs.sending();
    requestedCompletion = forCompletion;
    if (!silent) {
      publish({ authoritative: false });
      historyMissing = true;
      if (!state.items.length && !live.hasText()) publish({ loading: true });
    }
    clearTimeout(refused);
    refused = undefined;
    const generation = state.replaceEpoch;
    let incomplete = false;
    let failed: unknown;
    try {
      const p = await readItemsPage(`${path}/items?${PAGE}`, { signal });
      if (signal.aborted) return;
      if (pending.history && p.history && pending.history !== p.history) {
        // Reconcile conflicting HTTP and WS observations once. Keep collecting the replacement's backlog.
        if (mode !== "reconcile") {
          if (source === "replacing") void readPage("reconcile");
          else rewritten("", "reconcile");
          return;
        }
        incomplete = true;
        throw new Error(t("lib-api.item_page_incomplete"));
      }
      incomplete = isPartialPage(p);
      if (incomplete && !pending.replay) previewPartial(p);
      requireCompletePage(p);
      committedAt = at;
      commitPage(p);
      revs.answered(sent);
      checkedFor = forUpdate;
      retry.reset();
      publish({ readCompletion: forCompletion });
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.code === "conversation_deleted") { markConversationDeleted(mid, sid); return; }
      if (options().starting) recovered();
      // A subscribe may already have supplied the page while the HTTP read was pending.
      if (pending.replay) {
        if (source === "replacing") commitPage(pending.replay);
        else recovered();
        endRefused();
      } else if (silent && !sessionHistoryNotFound(e)) {
        failed = e; // what is on screen is still this conversation: nothing to tell the reader
      } else if (!options().starting) {
        failed = e;
        const text = sessionLoadError(e);
        historyMissing = incomplete || sessionHistoryNotFound(e);
        if (e instanceof ApiError && e.code === "not_loaded") refused = window.setTimeout(() => endRefused(text), READ_TIMEOUT_MS);
        else publish({ error: text });
      }
    } finally {
      if (!signal.aborted) {
        if (!refused) publish({ loading: false, firstRead: true });
        lastArrival = Date.now();
        newestRead = undefined;
      }
    }
    if (signal.aborted) return;
    if (failed !== undefined) {
      if (refused === undefined && retryableRead(failed)) retry.later(sync);
      if (verified()) {
        joinWindow();
        cache.schedule();
      }
    }
    // The socket already watches this conversation: only a first read, or another history, moves where it starts.
    if (!subscribed || state.replaceEpoch !== generation) subscribe();
    if (failed === undefined && source === "snapshot" && !coverage.blocked() && coverage.incomplete()) await closeGap();
    if (wanted) sync();
  }

  const disposeReads = () => {
    dead = true;
    cancelForward();
    newestRead?.abort();
    disownReads();
    retry.stop();
    resets.stop();
    clearTimeout(refused);
    clearTimeout(gapTimer);
    live.dispose();
  };
  return {
    readPage() {
      retry.reset();
      void readPage();
    },
    optionsChanged() {
      const next = options();
      const started = starting && !next.starting;
      starting = next.starting;
      revs.heard(next.rev, Date.now());
      if (started && (historyMissing || !state.items.some((item) => item.role === "user" || item.role === "assistant"))) void readPage();
      else if (next.completion && next.completion !== requestedCompletion) sync();
    },
    /** The page is in front again: what waited for that, else a look at the stream. */
    shown() {
      if (dead) return;
      retry.reset();
      if (wanted) sync();
      else checkStale();
    },
    pinUnread: tail.pinUnread,
    setFollowing: (following: boolean) => {
      if (following) range.cancel();
      if (!tail.setFollowing(following) || tail.keepsPrefix()) return;
      earlier.cancel();
      if (source === "replacing") return;
      if (tail.laterCursor() !== undefined && !liveCoverageComplete()) {
        // The live watch saw a gap. A newest-page replacement can restore the end once it is authoritative.
        rewritten(state.history);
        return;
      }
      tail.trim();
    },
    seekInput: range.seek,
    loadLater: range.loadLater,
    loadEarlier,
    earlierCommitted: earlier.committed,
    expandFold: (fold: Item, signal?: AbortSignal, batch?: FoldBatchRequest) =>
      dead || source === "replacing" ? Promise.resolve(false) : folds.expand(mid, sid, fold, updateItems, signal, batch),
    listener: {
      items: onItems,
      rollover: (event: SessionRolloverWire) => {
        if (!dead && event.to_session_id === sid) publish({ rollover: event });
      },
      delta: (...args: Parameters<typeof live.onDelta>) => { if (!dead) live.onDelta(...args); },
      turn: (...args: Parameters<typeof live.onTurn>) => { if (!dead) live.onTurn(...args); },
      rev: (rev?: number) => { if (!dead) revs.heard(rev, Date.now()); },
      watchCursor: () => subscribed && !dead ? (source === "snapshot" ? coverage.cursor() : 0) : undefined,
      itemWatchCursor: () => subscribed && !dead && source === "snapshot" ? itemCursor : undefined,
      reconnected,
      watching,
    },
    checkStale,
    flushCache: cache.flush,
    deleted() {
      disposeReads();
      cache.cancel();
      show(initialHistoryStatus(null));
    },
    dispose() {
      cache.flush();
      disposeReads();
    },
  };
}
