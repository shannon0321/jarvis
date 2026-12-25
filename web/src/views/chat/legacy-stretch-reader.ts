import { sessionPath } from "../../lib/api";
import type { StretchSource } from "../../lib/engine-stretches";
import { mergeItems } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";
import { FoldExpansion, type FoldBatchRequest } from "./fold-expansion";
import { earlierPages, type EarlierOptions, type EarlierStatus } from "./transcript-earlier";

interface Source extends StretchSource {
  items: Item[];
}

interface Snapshot extends EarlierStatus {
  sources: ReadonlyMap<string, Source>;
}

/** Owns physical session pages and fold cursors for one legacy history window. */
export function legacyStretchReader(mid: string) {
  let snapshot: Snapshot = { sources: new Map(), loadingEarlier: false };
  const folds = new Map<string, FoldExpansion>();
  const listeners = new Set<() => void>();
  let active = false;
  const publish = (change: Partial<Snapshot>) => {
    snapshot = { ...snapshot, ...change };
    for (const listener of listeners) listener();
  };
  const sourcesWith = (sid: string, source: Source) => new Map(snapshot.sources).set(sid, source);
  const pages = earlierPages(publish, () => active);

  function load(sid: string, options?: EarlierOptions) {
    return pages.load({
      path: sessionPath(mid, sid), before: snapshot.sources.get(sid)?.items[0]?.seq, physical: true,
      apply(page) {
        const visible = folds.get(sid)?.withoutExpanded(page.items) ?? page.items;
        const source = snapshot.sources.get(sid);
        publish({ sources: sourcesWith(sid, {
          items: mergeItems(source?.items ?? [], visible), ready: true,
          // An empty page exhausts the physical source even when it claims more.
          hasMore: Boolean(page.has_more) && page.items.length > 0,
        }) });
        return true;
      },
    }, options);
  }

  function expandOther(sid: string, fold: Item, signal?: AbortSignal, batch?: FoldBatchRequest) {
    if (!active) return Promise.resolve(false);
    let reads = folds.get(sid);
    if (!reads) {
      reads = new FoldExpansion();
      folds.set(sid, reads);
    }
    return reads.expand(mid, sid, fold, (update) => {
      const source = snapshot.sources.get(sid);
      if (source) publish({ sources: sourcesWith(sid, { ...source, items: update(source.items) }) });
    }, signal, batch);
  }

  return {
    activate() {
      active = true;
      return () => {
        active = false;
        pages.cancel();
        for (const reads of folds.values()) reads.clear();
        folds.clear();
      };
    },
    snapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    load,
    expandOther,
    committed: pages.committed,
  };
}
