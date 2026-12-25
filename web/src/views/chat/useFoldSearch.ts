import { useCallback, useLayoutEffect, useMemo, useState } from "react";
import { sessionPath } from "../../lib/api";
import { fetchFoldsForSearch, foldItemsSize } from "../../lib/chat-search";
import { insideFold } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";
import { foldKey, isFold, readFoldPage, type FoldItem } from "./fold-range";

interface StoredRange {
  fold: FoldItem;
  items: Item[];
  next?: number;
  failed?: boolean;
}

interface Cache {
  wanted: Map<string, FoldItem>;
  ranges: Map<string, StoredRange>;
  history?: string;
  controller?: AbortController;
  paused?: boolean;
  stale?: boolean;
}

export interface FoldSearch {
  items: Item[];
  fetched: ReadonlyMap<string, { fold: Item; items: Item[] }>;
  loading: boolean;
  remaining: boolean;
  failed: boolean;
  stale: boolean;
  continueSearch: () => void;
  stopSearch: () => void;
}

const NO_ITEMS: Item[] = [];
const rangeFor = (cache: Cache, fold: FoldItem) => {
  const range = cache.ranges.get(fold.id);
  return range && foldKey(range.fold) === foldKey(fold) && range.fold.seq <= fold.seq ? range : undefined;
};
const pending = (cache: Cache, fold: FoldItem) => {
  const range = rangeFor(cache, fold);
  return !range || range.next !== undefined;
};

export function useFoldSearch(mid: string, sid: string, history: string | undefined, items: Item[], on: boolean, replaceEpoch?: number): FoldSearch {
  const cache = useMemo<Cache>(() => ({ wanted: new Map(), ranges: new Map(), history: history || undefined }), [mid, sid, history, replaceEpoch]);
  const path = sessionPath(mid, sid);
  const folds = useMemo(() => items.filter(isFold).filter((item) => item.kind === "fold"), [items]);
  const signature = JSON.stringify(folds.map((fold) => [foldKey(fold), fold.seq]));
  const [version, setVersion] = useState(0);

  const stopSearch = useCallback(() => {
    cache.controller?.abort();
    cache.controller = undefined;
    cache.paused = true;
    setVersion((v) => v + 1);
  }, [cache]);

  const start = useCallback((wanted: FoldItem[]) => {
    if (cache.controller || cache.stale || !wanted.length) return;
    const controller = new AbortController();
    cache.controller = controller;
    cache.paused = false;
    const { signal } = controller;
    setVersion((v) => v + 1);
    void fetchFoldsForSearch(wanted, async (fold) => {
      const key = foldKey(fold);
      const visible = cache.wanted.get(fold.id);
      if (!visible || foldKey(visible) !== key || visible.seq < fold.seq) return;
      const range = rangeFor(cache, visible) ?? { fold: visible, items: [], next: visible.seq };
      if (range.next === undefined) return;
      const page = await readFoldPage({ path, fold: range.fold, signal, from: range.next, history: cache.history }).catch(() => "invalid" as const);
      const latest = cache.wanted.get(fold.id);
      if (signal.aborted || !latest || foldKey(latest) !== key || latest.seq < range.fold.seq) return;
      if (page === "stale" || (typeof page !== "string" && page.history && cache.history && page.history !== cache.history)) {
        cache.ranges.clear();
        cache.stale = true;
        stopSearch();
        return;
      }
      if (typeof page === "string") {
        range.failed = true;
        cache.ranges.set(fold.id, range);
        return;
      }
      cache.history ??= page.history;
      const rows = page.rows.filter((row) => insideFold(row, range.fold));
      for (const row of rows) range.items.push(row);
      range.next = page.next;
      range.failed = false;
      cache.ranges.set(fold.id, range);
      return { bytes: foldItemsSize(rows), more: page.next !== undefined };
    }, signal).finally(() => {
      if (cache.controller !== controller) return;
      cache.controller = undefined;
      cache.paused = wanted.some((fold) => pending(cache, fold));
      setVersion((v) => v + 1);
    });
  }, [cache, path, stopSearch]);

  useLayoutEffect(() => {
    if (!on) return;
    return () => {
      cache.wanted.clear();
      cache.controller?.abort();
      cache.controller = undefined;
      cache.paused = false;
    };
  }, [cache, on]);

  useLayoutEffect(() => {
    if (!on) return;
    const seen = cache.wanted;
    cache.wanted = new Map(folds.map((fold) => [fold.id, fold]));
    if (cache.paused) return;
    // A reopened panel retries failed reads. Ordinary transcript updates start only newly visible ranges.
    start(folds.filter((fold) => {
      const before = seen.get(fold.id);
      return pending(cache, fold) && (!before || foldKey(before) !== foldKey(fold) || before.seq > fold.seq);
    }));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- signature names the visible ranges independently of live rows
  }, [cache, on, signature, start]);

  const continueSearch = () => start(folds.filter((fold) => pending(cache, fold)));

  const { fetched, flat, remaining, failed } = useMemo(() => {
    const fetched = new Map<string, { fold: Item; items: Item[] }>();
    let remaining = false;
    let failed = false;
    for (const fold of folds) {
      const range = rangeFor(cache, fold);
      if (!range || range.next !== undefined) remaining = true;
      if (!range) continue;
      if (range.failed) failed = true;
      const items = range.fold.seq === fold.seq ? range.items : range.items.filter((item) => insideFold(item, fold));
      if (items.length) fetched.set(fold.id, { fold, items });
    }
    return { fetched, flat: fetched.size ? [...fetched.values()].flatMap((range) => range.items) : NO_ITEMS, remaining, failed };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- version publishes the accepted pages of a batch
  }, [cache, folds, version]);
  return {
    items: flat, fetched, loading: on && Boolean(cache.controller),
    remaining: remaining && !cache.stale, failed, stale: Boolean(cache.stale), continueSearch, stopSearch,
  };
}
