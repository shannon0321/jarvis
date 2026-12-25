import { canonicalAppURL } from "./compatibility";
import { isHttps, readPush } from "./extension-ui-read";
import type { UIActionResult, UIItem, UIPush, UIView } from "./extension-ui-model";

/** How a section lays out: metrics side by side, buttons in one row, everything else on its own line. */
export type UIBlock = { kind: "metrics"; items: UIItem[] } | { kind: "buttons"; items: UIItem[] } | { kind: "item"; item: UIItem };

export function blocks(items: UIItem[]): UIBlock[] {
  const out: UIBlock[] = [];
  for (const it of items) {
    const last = out[out.length - 1];
    if (it.type === "metric" || it.type === "button") {
      const kind = it.type === "metric" ? "metrics" : "buttons";
      if (last && last.kind === kind) last.items.push(it);
      else out.push({ kind, items: [it] });
    } else out.push({ kind: "item", item: it });
  }
  return out;
}

/**
 * What to do after a press: the view to show (new, or "reload" to draw again), a word to say, a link to open; `source`:
 * open the inbox item's own source page (an inbox_item's open_url persona://inbox/<item>/source, for the item it is
 * drawn for).
 */
export function outcome(
  r: UIActionResult,
  item?: string,
): { view?: UIView; items?: UIItem[]; reload: boolean; toast?: string; url?: string; source?: true; push?: UIPush; pop?: true } {
  const url = r.open_url && isHttps(r.open_url) ? r.open_url : undefined;
  const source = !!item && !!r.open_url && inboxSourceItem(r.open_url) === item;
  const push = readPush(r.push);
  const pop = r.pop === true && !push;
  return {
    view: r.view,
    ...(r.items?.length ? { items: r.items } : {}),
    // UI version 5: lines for a diff, or components in place, say enough
    reload: !r.view && !r.toast && !r.open_url && !push && !pop && !r.items?.length && !r.lines,
    toast: r.toast || undefined,
    url,
    ...(source ? { source: true as const } : {}),
    ...(push ? { push } : {}),
    ...(pop ? { pop: true as const } : {}),
  };
}

/** How deep the pages pushed on one another go: a push past it replaces the top one. */
export const MAX_STACK = 8;

/** One page of the navigation stack: drawn by `ui` with `state`; `title` until the view says its own. */
export interface UIPage {
  ui: string;
  state?: string;
  title?: string;
}

/** The stack after a push from the top page of `ui`. */
export function pushPage(stack: readonly UIPage[], push: UIPush, ui: string): UIPage[] {
  const page: UIPage = { ui: push.ui || ui, ...(push.state !== undefined ? { state: push.state } : {}), ...(push.title ? { title: push.title } : {}) };
  const out = [...stack, page];
  return out.length > MAX_STACK ? [...out.slice(0, MAX_STACK - 1), page] : out;
}

/** A table's cells, as many as it has columns (missing ones blank, extra ones dropped), at most 100 rows. */
export function tableRows(item: UIItem): string[][] {
  const n = item.columns?.length ?? 0;
  return (item.rows ?? []).slice(0, 100).map((r) => Array.from({ length: n }, (_, i) => (typeof r[i] === "string" ? r[i] : r[i] == null ? "" : String(r[i]))));
}

/**
 * The item an inbox item's source link names (persona://inbox/<item>/source, the id escaped as one path segment, as
 * docs/extensions/extensions.md "Inbox items" says); undefined for any other link.
 */
export function inboxSourceItem(url: string): string | undefined {
  const m = /^persona:\/\/inbox\/([^/?#]+)\/source$/.exec(canonicalAppURL(url));
  if (!m) return undefined;
  try {
    return decodeURIComponent(m[1]);
  } catch {
    return undefined;
  }
}

/** How long until a view is drawn again, in ms: refresh_after held to 30 s … a day; 0 never. */
export function refreshDelay(view: UIView | null | undefined): number {
  const s = view?.refresh_after;
  if (typeof s !== "number" || !Number.isFinite(s) || s <= 0) return 0;
  return Math.min(86400, Math.max(30, s)) * 1000;
}
