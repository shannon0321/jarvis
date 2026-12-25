import { enc } from "../../lib/api";
import { readItemsPage } from "../../lib/item-upserts";
import type { Item } from "../../lib/types";
import { isPartialPage } from "./transcript-page";

export type FoldItem = Item & { fold: NonNullable<Item["fold"]> };
export const isFold = (item: Item): item is FoldItem => Boolean(item.fold);
export const foldKey = (item: FoldItem) => JSON.stringify([item.id, item.fold.through_seq, item.fold.through_id]);

// Bound one interactive read. Expansion keeps its unread suffix and can resume on the next request.
const RAW_PAGE_BUDGET = 20;
export type ReadOutcome = "complete" | "more" | "interrupted";

interface PageRead {
  path: string;
  fold: FoldItem;
  signal: AbortSignal;
  from: number;
  history?: string;
  acceptHistory?: (history: string) => boolean;
  projection?: boolean;
}

interface RangeRead extends Omit<PageRead, "from"> {
  onPage: (rows: Item[], next: number | undefined, history: string | undefined) => void;
}

interface FoldPage {
  rows: Item[];
  next?: number;
  history?: string;
}

/** Decode a whole sequence group and certify the next cursor before publishing its rows. */
export async function readFoldPage({ path, fold, signal, from, history, acceptHistory, projection }: PageRead):
  Promise<FoldPage | "invalid" | "stale" | "stopped"> {
  if (signal.aborted) return "stopped";
  const through = fold.fold.through_seq;
  const throughId = projection && fold.fold.through_id ? `&through_id=${enc(fold.fold.through_id)}` : "";
  const fromId = projection && from === fold.seq ? `&from_id=${enc(fold.id.replace(/^fold:/, ""))}` : "";
  const bounds = `from_seq=${from}&through_seq=${through}`;
  const query = projection ? `fold_work=1&${bounds}${fromId}${throughId}` : bounds;
  const page = await readItemsPage(`${path}/items?${query}&lazy_images=1`, { signal, foldedRange: projection });
  if (signal.aborted) return "stopped";
  if (isPartialPage(page) || (projection && !page.folded_range)) return "invalid";
  if (page.history) {
    if (acceptHistory && !acceptHistory(page.history)) return "stale";
    if (history && history !== page.history) return "stale";
    history = page.history;
  }
  const rows = page.items;
  if (rows.some((row, i) => row.seq < (i ? rows[i - 1].seq : from) || row.seq > through)) return "invalid";
  const end = projection ? page.to_seq : rows.at(-1)?.seq;
  if (!projection && end === undefined) return "invalid";
  if (!page.more || (!projection && end === through)) {
    if (end !== undefined && end !== through) return "invalid";
    if (!projection && fold.fold.through_id && !rows.some((row) => row.seq === through && row.id === fold.fold.through_id)) return "invalid";
    return { rows, history };
  }
  if (end === undefined || !Number.isSafeInteger(end) || end < from || end >= through) return "invalid";
  return { rows, next: end + 1, history };
}

/** Only a certified last page calls onPage without a continuation. */
export async function readFoldRange({ fold, history, onPage, ...read }: RangeRead): Promise<ReadOutcome> {
  let from = fold.seq;
  for (let n = 0; read.projection || n < RAW_PAGE_BUDGET; n++) {
    const page = await readFoldPage({ ...read, fold, from, history });
    if (typeof page === "string" || read.signal.aborted) return "interrupted";
    onPage(page.rows, page.next, page.history);
    if (page.next === undefined) return "complete";
    from = page.next;
    history = page.history;
  }
  return "more";
}
