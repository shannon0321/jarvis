import { t } from "../../i18n";
import { sessionLoadError } from "../../lib/session-link";
import type { Item, ItemsPage } from "../../lib/types";
import type { UserInputPosition } from "../../lib/user-input-index";
import { readAfter, readBefore, requireCompletePage } from "./transcript-page";

export type SeekInput = (target: UserInputPosition & { history: string }, signal: AbortSignal) =>
  Promise<symbol | "fallback" | "failed" | "cancelled">;

interface RangeView {
  history: () => string | undefined;
  laterCursor: () => number | undefined;
  acceptHistory: (history: string) => boolean;
  open: (before: ItemsPage, after: ForwardPage) => symbol;
  append: (after: ForwardPage) => symbol;
  publish: (status: { loadingLater?: boolean; error?: string }) => void;
}

export type ForwardPage = ItemsPage & { to_seq: number };

function within(items: Item[], from: number, through: number) {
  return items.every((item) => item.seq > from && Math.max(item.seq, item.fold?.through_seq ?? 0) <= through);
}

export function historicalPrefix(page: ItemsPage, before: number) {
  const through = page.to_seq;
  const from = page.from_seq ?? 0;
  return Boolean(page.history) && typeof page.has_more === "boolean" && through !== undefined &&
    Number.isSafeInteger(through) && through < before && Number.isSafeInteger(from) &&
    from >= 0 && through >= from && within(page.items, from, through);
}

function forward(page: ItemsPage, cursor: number): page is ForwardPage {
  const through = page.to_seq;
  return page.from_seq === cursor && through !== undefined && Number.isSafeInteger(through) &&
    (page.more_after ? through > cursor : through >= cursor) && within(page.items, cursor, through);
}

/** Own speculative reads for one historical window. They never advance the live watch cursor. */
export function transcriptRange(path: string, view: RangeView) {
  let active: AbortController | undefined;
  let later: Promise<symbol | undefined> | undefined;
  const cancel = () => {
    active?.abort();
    active = undefined;
    if (later) {
      later = undefined;
      view.publish({ loadingLater: false });
    }
  };
  const seek: SeekInput = async (target, owner) => {
    if (owner.aborted) return "cancelled";
    const history = view.history();
    if (!history || !target.history) return "fallback";
    if (history !== target.history) return "cancelled";
    cancel();
    const controller = active = new AbortController();
    const { signal } = controller;
    const abort = () => controller.abort();
    owner.addEventListener("abort", abort, { once: true });
    try {
      const [before, after] = await Promise.all([
        readBefore(path, target.seq + 1, signal),
        readAfter(path, target.seq, signal),
      ]);
      if (signal.aborted || view.history() !== history) return "cancelled";
      requireCompletePage(before);
      requireCompletePage(after);
      for (const page of [before, after]) if (page.history && !view.acceptHistory(page.history)) return "cancelled";
      // Legacy readers can return a newest page or omit the continuation span.
      if (!before.history || before.to_seq === undefined || !after.history || after.from_seq === undefined || after.to_seq === undefined) return "fallback";
      const hasTarget = (item: Item) => target.id
        ? item.id === target.id && item.seq === target.seq
        : item.seq === target.seq || Boolean(item.fold && item.seq <= target.seq && target.seq <= item.fold.through_seq);
      if (before.to_seq !== target.seq || !historicalPrefix(before, target.seq + 1) ||
          !before.items.some(hasTarget) ||
          !forward(after, target.seq)) return "failed";
      return view.open(before, after);
    } catch {
      return signal.aborted ? "cancelled" : "failed";
    } finally {
      owner.removeEventListener("abort", abort);
      if (active === controller) active = undefined;
      abort();
    }
  };

  const loadLater = () => {
    if (later) return later;
    const cursor = view.laterCursor();
    const history = view.history();
    if (cursor === undefined || !history || active) return Promise.resolve(undefined);
    const controller = active = new AbortController();
    const { signal } = controller;
    view.publish({ loadingLater: true });
    later = readAfter(path, cursor, signal).then((page) => {
      if (signal.aborted || view.history() !== history) return;
      requireCompletePage(page);
      if (page.history && !view.acceptHistory(page.history)) return;
      if (!page.history || !forward(page, cursor)) throw new Error(t("lib-api.item_page_incomplete"));
      return view.append(page);
    }).catch((error: unknown) => {
      if (!signal.aborted) view.publish({ error: sessionLoadError(error) });
      return undefined;
    }).finally(() => {
      if (active !== controller) return;
      active = later = undefined;
      view.publish({ loadingLater: false });
    });
    return later;
  };

  return { cancel, seek, loadLater };
}
