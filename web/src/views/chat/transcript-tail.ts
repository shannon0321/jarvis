import { foldedItemRevisions, mergeItems, replaceFoldProjection, withoutFolded, withoutFoldRevisions } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";
import { FOLLOWING_EXCHANGES, isVisibleExchange, MAX_WINDOW_ITEMS, tailWindowStart } from "../../lib/visible-exchanges";
import type { FoldExpansion } from "./fold-expansion";

function keepFrom(page: Item[], seq: number | undefined) {
  if (!page.length || seq === undefined || page[0].seq >= seq) return page;
  const first = page.findIndex((item) => item.seq >= seq);
  return first >= 0 ? page.slice(first) : [];
}

/**
 * The displayed rows from `seq` on, with what is loaded of the exchange it falls in. The newest page can start inside a
 * very long turn; cutting there would drop the start of that turn each time the reader is back at the end, only for the
 * next move up to load it again.
 */
function keepExchangeFrom(page: Item[], seq: number | undefined) {
  if (!page.length || seq === undefined || page[0].seq >= seq) return page;
  let first = page.findIndex((item) => item.seq >= seq);
  if (first < 0) return [];
  while (first > 0 && !isVisibleExchange(page[first])) first--;
  while (first > 0 && page[first - 1].seq === page[first].seq) first--;
  return first ? page.slice(first) : page;
}

type Transition =
  | { kind: "preview"; batch: Item[] }
  | { kind: "snapshot"; batch: Item[]; pushes: Item[]; more: boolean; active: boolean; replace: boolean }
  | { kind: "upsert"; batch: Item[]; revise: boolean };

export interface WindowState {
  items: Item[];
  hasMore: boolean;
  /** Live tail while a separate historical window owns the displayed rows. */
  latestItems?: Item[];
  hasLater?: boolean;
}

/** Keep the cacheable tail apart from the displayed window, which can include older pages and unfolded rows. */
export function transcriptTail(
  windowState: () => WindowState,
  publish: (change: Partial<WindowState>) => void,
  folds: FoldExpansion,
) {
  let { items: latest, hasMore } = windowState();
  let following = true;
  let pinned = false;
  let floor: number | undefined;
  let through: number | undefined;
  const update = (merge: (have: Item[]) => Item[], display = merge, replace = false, reviseWindow = false) => {
    const previous = latest;
    const updated = merge(previous);
    const start = tailWindowStart(updated, FOLLOWING_EXCHANGES, MAX_WINDOW_ITEMS);
    const next = latest = start ? updated.slice(start) : updated;
    const trimVisible = following && !pinned && through === undefined;
    if (start) {
      hasMore = true;
      floor = next[0].seq;
      if (trimVisible) {
        folds.discardBefore(floor);
        publish({ hasMore: true });
      }
    }
    if (through !== undefined) {
      if (next !== previous) publish({ latestItems: next });
      if (reviseWindow) publish({ items: display(windowState().items) });
      return;
    }
    const trim = trimVisible ? floor : undefined;
    const have = windowState().items;
    // Away from the end the reader keeps every loaded row: a head trimmed above them would move what they read.
    const items = display !== merge || (!replace && have !== previous) ? display(have) : replace || trimVisible ? next : updated;
    publish({ items: keepExchangeFrom(items, trim) });
  };
  const release = () => {
    if (through === undefined) return false;
    through = undefined;
    publish({ latestItems: undefined, hasLater: false });
    return true;
  };
  return {
    items: () => latest,
    hasMore: () => hasMore,
    earlierCursor: () => windowState().hasMore ? windowState().items[0]?.seq : undefined,
    laterCursor: () => through,
    openWindow(batch: Item[], end: number, more: boolean) {
      through = end;
      following = false;
      publish({ items: batch, hasMore: more, latestItems: latest, hasLater: true });
    },
    appendWindow(batch: Item[], end: number) {
      through = end;
      if (batch.length) publish({ items: mergeItems(windowState().items, batch) });
    },
    joinWindow() {
      if (!release()) return;
      const incoming = folds.withoutExpanded(latest);
      publish({ items: mergeItems(withoutFolded(windowState().items, incoming), incoming) });
    },
    release,
    setFollowing(next: boolean) {
      if (next === following) return false;
      following = next;
      return next;
    },
    pinUnread(pin: boolean) { pinned = pin; },
    keepsPrefix: () => pinned && through === undefined,
    trim() {
      if (release()) {
        folds.clear();
        floor = latest[0]?.seq;
        publish({ items: latest, hasMore });
        return;
      }
      if (pinned) return;
      const first = latest[0]?.seq;
      const { items: have } = windowState();
      if (first === undefined || (have[0]?.seq ?? Infinity) >= first) return;
      floor = first;
      hasMore = true;
      const items = keepExchangeFrom(have, first);
      if (items === have) return;
      folds.discardBefore(items[0]?.seq ?? first);
      publish({ items, hasMore });
    },
    clear() {
      latest = [];
      floor = undefined;
    },
    applyEarlier(batch: Item[], more: boolean) {
      const incoming = folds.withoutExpanded(batch);
      const { items } = windowState();
      publish({ items: incoming.length ? mergeItems(items, incoming) : items, hasMore: more });
    },
    revise(fold: Item, rows: Item[]) {
      const revise = (have: Item[]) => replaceFoldProjection(have, fold, rows);
      update(revise, revise, false, true);
    },
    // Reduce one decoded batch against the same visible rows. Only a complete
    // snapshot owns pagination. Unverified previews never enter the disk cache.
    reduce(event: Transition) {
      const { batch } = event;
      if (event.kind === "preview") {
        if (batch.length) update((have) => mergeItems(batch, have));
        return;
      }
      const snapshot = event.kind === "snapshot";
      const replace = snapshot && event.replace;
      const revise = !snapshot && event.revise;
      const { items: current, hasMore: visibleMore } = windowState();
      const revisions = revise ? foldedItemRevisions(latest, batch) : undefined;
      const older = revise && current !== latest ? foldedItemRevisions(current, batch) : undefined;
      const hidden = revisions && older ? new Map([...revisions, ...older]) : revisions ?? older;
      const nextBatch = older ? withoutFoldRevisions([...older.keys()], batch, older) : batch;
      if (replace) floor = undefined;
      const newest = keepFrom(nextBatch, !snapshot && through !== undefined ? latest[0]?.seq : floor);
      // Every page, the first newest one included: a fold opened from the cached page while that read was out would
      // come back collapsed over its own steps. A replacement has cleared the reads, so its folds all stay.
      let visible = folds.withoutExpanded(batch);
      if (!snapshot && visibleMore) visible = keepFrom(visible, current[0]?.seq);
      const end = through;
      if (end !== undefined && !snapshot) {
        const first = current[0]?.seq ?? Infinity;
        visible = visible.filter((row) => row.seq >= first && Math.max(row.seq, row.fold?.through_seq ?? 0) <= end);
      }
      const pushes = snapshot ? event.pushes : [];
      const visiblePushes = folds.withoutExpanded(pushes);
      const merger = (page: Item[], pushed = pushes) => {
        const projections = snapshot ? page : page.filter((row) => row.fold?.activity);
        const live = snapshot ? withoutFolded(pushed, page) : [];
        return (have: Item[]) => {
          const incoming = hidden ? withoutFoldRevisions(have, page, hidden) : page;
          const merged = mergeItems(replace ? [] : withoutFolded(have, projections), incoming);
          return live.length ? mergeItems(merged, live) : merged;
        };
      };
      if (snapshot) hasMore = event.more || (event.active && !replace && hasMore);
      const merge = merger(newest);
      update(merge, visible === newest && visiblePushes === pushes ? merge : merger(visible, visiblePushes), replace, !snapshot && visible.length > 0);
      if (snapshot && (replace || (!event.active && !pinned))) publish({ hasMore });
      return hidden;
    },
  };
}
