import { sessionPath } from "../../lib/api";
import { continueFold } from "../../lib/turn-position";
import { insideFold, mergeFoldPage } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";

import { foldKey, isFold, readFoldRange, type FoldItem, type ReadOutcome } from "./fold-range";

interface InteractiveBatch {
  onMore: () => void;
  resume: boolean;
}

export type FoldBatchRequest = InteractiveBatch | { throughEnd: true };

export type ExpandFold = (fold: Item, signal?: AbortSignal, batch?: FoldBatchRequest) => Promise<boolean | void>;

interface FoldRead {
  controller: AbortController;
  promise: Promise<ReadOutcome>;
  readers: number;
}

interface FoldProgress {
  remaining: FoldItem;
  complete: boolean;
  paused?: boolean;
  history?: string;
  read?: FoldRead;
}

const tokenCounts = ["in", "out", "cache_read", "cache_write", "cache_write_1h"] as const;

function remainingAfter(fold: FoldItem, batch: Item[], from: number): FoldItem {
  let { items, tools, thoughts } = fold.fold;
  const usage = fold.fold.usage?.map((entry) => ({ ...entry }));
  for (const item of batch) {
    if (!insideFold(item, fold)) continue;
    items--;
    if (item.kind === "tool_use") tools--;
    if (item.kind === "thinking" && item.text?.trim()) thoughts--;
    for (const seen of item.usage ?? []) {
      // Reports with IDs are already deduplicated where usage is counted.
      if (seen.id) continue;
      const total = usage?.find((entry) => !entry.id && entry.model === seen.model && Boolean(entry.fast) === Boolean(seen.fast));
      if (total) for (const key of tokenCounts) if (seen[key]) total[key] = Math.max(0, (total[key] ?? 0) - seen[key]);
    }
  }
  return continueFold({
    ...fold, ttft_ms: undefined,
    fold: {
      ...fold.fold, items: Math.max(0, items), tools: Math.max(0, tools), thoughts: Math.max(0, thoughts),
      usage: usage?.filter((entry) => tokenCounts.some((key) => entry[key])),
    },
  }, from);
}

/** One transcript history's fold reads. A collapsed or virtualized group gives up its read while keeping the cursor. */
export class FoldExpansion {
  private progress = new Map<string, FoldProgress>();

  /** `shown`: the rows on screen now, to tell a fold that is back among them after it was read. */
  constructor(private readonly acceptHistory?: (history: string) => boolean, private readonly shown?: () => readonly Item[]) {}

  clear() {
    for (const entry of this.progress.values()) entry.read?.controller.abort();
    this.progress.clear();
  }

  discardBefore(seq: number) {
    for (const [key, entry] of this.progress) {
      if (entry.remaining.fold.through_seq >= seq) continue;
      entry.read?.controller.abort();
      this.progress.delete(key);
    }
  }

  withoutExpanded(items: Item[]): Item[] {
    if (!this.progress.size) return items;
    const expanded = (item: Item) => {
      if (!isFold(item)) return false;
      const entry = this.progress.get(foldKey(item));
      return entry && (entry.complete || entry.remaining.seq > item.seq);
    };
    return items.some(expanded) ? items.filter((item) => !expanded(item)) : items;
  }

  async expand(mid: string, sid: string, fold: Item, apply: (update: (have: Item[]) => Item[]) => void, signal?: AbortSignal, batch?: FoldBatchRequest): Promise<boolean> {
    if (signal?.aborted) return false;
    if (!isFold(fold)) return true;
    const key = foldKey(fold);
    let entry = this.progress.get(key);
    // Read to its end, yet drawn collapsed again: its rows are gone from the screen, so the old receipt says nothing.
    // Answering with it left "Loading N steps" spinning for good.
    const back = entry?.complete ? this.shown?.().find((item): item is FoldItem => isFold(item) && foldKey(item) === key) : undefined;
    if (!entry || back) {
      entry = { remaining: back ?? fold, complete: false };
      this.progress.set(key, entry);
    }
    const path = sessionPath(mid, sid);
    const interactive = batch && "onMore" in batch ? batch : undefined;
    while (!entry.complete) {
      const outcome = entry.paused && interactive && !interactive.resume ? "more" : await this.readBatch(path, entry, apply, signal);
      if (signal?.aborted || this.progress.get(key) !== entry || outcome === "interrupted") return false;
      if (outcome === "more" && !(batch && "throughEnd" in batch)) {
        interactive?.onMore();
        return false;
      }
    }
    return true;
  }

  private readBatch(path: string, entry: FoldProgress, apply: (update: (have: Item[]) => Item[]) => void, signal?: AbortSignal) {
    let read = entry.read;
    if (!read || read.controller.signal.aborted) {
      entry.paused = false;
      const controller = new AbortController();
      const promise = this.read(path, entry, apply, controller.signal).finally(() => {
        if (entry.read?.controller === controller) entry.read = undefined;
      });
      read = { controller, promise, readers: 0 };
      entry.read = read;
    }
    return joinRead(read, signal);
  }

  private async read(path: string, entry: FoldProgress, apply: (update: (have: Item[]) => Item[]) => void, signal: AbortSignal): Promise<ReadOutcome> {
    const outcome = await readFoldRange({
      path, fold: entry.remaining, signal, history: entry.history, acceptHistory: this.acceptHistory,
      onPage: (batch, next, history) => {
        entry.history = history;
        const fold = entry.remaining;
        const suffix = next === undefined ? undefined : remainingAfter(fold, batch, next);
        if (suffix) entry.remaining = suffix;
        else entry.complete = true;
        apply((have) => mergeFoldPage(have, fold, batch, suffix));
      },
    });
    entry.paused = outcome === "more";
    return outcome;
  }
}

/** Keep one request while any reader still needs it, including a jump or a closeout reading the same fold. */
function joinRead(read: FoldRead, signal?: AbortSignal): Promise<ReadOutcome> {
  const shared = read.controller.signal;
  read.readers++;
  return new Promise((resolve, reject) => {
    function release() {
      signal?.removeEventListener("abort", cancel);
      shared.removeEventListener("abort", cancel);
      read.readers--;
    }
    function cancel() {
      release();
      if (!read.readers && !shared.aborted) read.controller.abort();
      resolve("interrupted");
    }
    signal?.addEventListener("abort", cancel, { once: true });
    shared.addEventListener("abort", cancel, { once: true });
    read.promise.then((complete) => {
      if (signal?.aborted || shared.aborted) return;
      release();
      resolve(complete);
    }, (error: unknown) => {
      if (signal?.aborted || shared.aborted) return;
      release();
      reject(error);
    });
  });
}
