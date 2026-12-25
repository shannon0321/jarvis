import { t } from "../../i18n";
import { readItemsPage } from "../../lib/item-upserts";
import { EARLIER_EXCHANGES } from "../../lib/visible-exchanges";
import type { ItemsPage } from "../../lib/types";

export const pageQuery = (turns: number) => `turns=${turns}&fold_work=1&lazy_images=1&visible_exchanges=1`;

export function readBefore(path: string, before: number | undefined, signal: AbortSignal) {
  const bound = before === undefined ? "" : `&before_seq=${before}`;
  return readItemsPage(`${path}/items?${pageQuery(EARLIER_EXCHANGES)}${bound}`, { signal });
}

export function readAfter(path: string, cursor: number, signal: AbortSignal) {
  return readItemsPage(`${path}/items?after_seq=${cursor}&lazy_images=1`, { signal });
}

export function isPartialPage(page: ItemsPage): boolean {
  return page.partial === true || page.invalidRows === true;
}

export function requireCompletePage(page: ItemsPage) {
  if (isPartialPage(page)) throw new Error(t("lib-api.item_page_incomplete"));
}
