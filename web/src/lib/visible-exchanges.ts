import { isCardActionItem } from "./card-action-input";
import { CONTEXT_RE } from "./compatibility";
import { isHiddenSystemContext, tagAttrs } from "./hidden-context";
import { injectedOf } from "./injected";
import type { Item } from "./types";

export const FIRST_EXCHANGES = 6;
export const EARLIER_EXCHANGES = 7;
export const FOLLOWING_EXCHANGES = 8;
export const MAX_WINDOW_ITEMS = 512;

const VIEW_ERRORS = /<persona-view-errors\b[^>]*>[\s\S]*?<\/persona-view-errors>\s*/g;

export function withoutViewErrors(raw: string): string {
  return raw.includes("<persona-view-errors") ? raw.replace(VIEW_ERRORS, "") : raw;
}

export function isVisibleExchange(item: Item): boolean {
  if (item.role !== "user" || item.wake) return false;
  if (item.kind === "image") return !item.queued && !item.tool_use_id;
  if (item.kind !== "text" || isCardActionItem(item)) return false;
  if (item.text?.includes("<persona-view-errors") && !withoutViewErrors(item.text).trim()) return false;
  const injected = injectedOf(item);
  if (item.source?.kind === "supervision" || item.source?.kind === "rollover" || injected?.state === "supervise") return true;
  if (item.queued) return false;
  if (injected) return injected.kind === "followup" && ["once", "daily", "interval"].includes(injected.state ?? "");
  const text = item.text ?? "";
  return Boolean((text.includes("<persona-context")
    ? text.replace(CONTEXT_RE, (block, _product, attrs: string) => isHiddenSystemContext(tagAttrs(attrs)) ? "" : block)
    : text).trim());
}

/**
 * The first retained row, counting native input blocks at the same sequence only once. A window holds whole exchanges:
 * it starts at an exchange's input, however many rows that exchange has. Cut inside one, every row that arrives would
 * give the exchange another first row, and with it new ids for the exchange and the work the reader opened in it.
 * `maxItems`: no older exchange is kept once this many rows are.
 */
export function tailWindowStart(items: readonly Item[], exchanges: number, maxItems = Infinity): number {
  let count = 0;
  for (let end = items.length; end > 0;) {
    const seq = items[end - 1].seq;
    let first = end;
    let visible = false;
    do {
      first--;
      visible ||= isVisibleExchange(items[first]);
    } while (first > 0 && items[first - 1].seq === seq);
    if (visible && (++count === exchanges || items.length - first >= maxItems)) return first;
    end = first;
  }
  return 0;
}
