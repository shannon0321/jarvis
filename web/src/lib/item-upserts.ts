import { identifier, isDecision, isHandoff, isRecord, position } from "./continuity";
import { t } from "../i18n";
import { api, ApiError, isAbort } from "./api";
import { boolean, id, positive, shape, string } from "./wire-guards";
import type { ItemFragment, ItemsPageWire } from "./transcript-wire";
import type { Item, ItemsPage } from "./types";

export const VISIBLE_EXCHANGES_FEATURE = "visible_exchanges_v1";
export const ITEM_UPSERTS_FEATURE = "session_item_upserts_v1";
export const FOLDED_RANGE_FEATURE = "folded_work_range_v1";

/** A partition of opaque UTF-8 JSON. The caller sees the decoded object only once all its bytes arrive. */
export class ItemFragmentReader {
  private index = 0;
  private total?: number;
  private digest?: string;
  private readonly text: string[] = [];
  private readonly decoder = new TextDecoder("utf-8", { fatal: true });

  append(part: ItemFragment): boolean {
    if (!Number.isSafeInteger(part.total) || part.total < 1 || part.index !== this.index ||
      (this.total !== undefined && (part.total !== this.total || part.digest !== this.digest)) ||
      part.index >= part.total || !part.data) throw new Error("Invalid transcript item fragment");
    this.digest = part.digest;
    this.total = part.total;
    const bytes = Uint8Array.from(atob(part.data), (c) => c.charCodeAt(0));
    const last = ++this.index === part.total;
    this.text.push(this.decoder.decode(bytes, { stream: !last }));
    return last;
  }

  value(): unknown {
    if (this.index !== this.total) throw new Error("Incomplete transcript item fragments");
    return JSON.parse(this.text.join(""));
  }
}

export const isItemFragment = shape<ItemFragment>({ index: position, total: positive, digest: id, data: id });

type Page = Omit<ItemsPageWire, "items"> & { items: unknown[] | null };
const isPage = shape<Page>(
  { items: (value): value is unknown[] | null => value === null || Array.isArray(value) },
  { history: string, from_seq: position, to_seq: position, has_more: boolean, more_after: boolean,
    more: boolean, folded_range: boolean, partial: boolean, strict_read: boolean },
);

function historyPage(value: unknown): ItemsPage {
  if (!isPage(value) || (value.from_seq !== undefined && value.to_seq !== undefined && value.from_seq > value.to_seq)) {
    throw new Error(t("lib-api.item_page_incomplete"));
  }
  return decodedPage<Page>(value);
}

/** Select the bounded page only on requests with a consumer for its possible fragments. */
export async function readItemsPage(path: string, { signal, foldedRange }: { signal?: AbortSignal; foldedRange?: boolean } = {}): Promise<ItemsPage> {
  const features = foldedRange ? [ITEM_UPSERTS_FEATURE, FOLDED_RANGE_FEATURE] : [ITEM_UPSERTS_FEATURE];
  const init = { signal, headers: { "X-Persona-Features": features.join(",") } };
  for (let attempt = 0; ; attempt++) {
    const first = await api<unknown>(path, init);
    if (!isRecord(first) || !("item_fragment" in first)) return historyPage(first);
    const holder = new ItemFragmentReader();
    const part = first.item_fragment;
    if (!isItemFragment(part)) throw new Error(t("lib-api.item_page_incomplete"));
    try {
      if (holder.append(part)) return historyPage(holder.value());
      for (let i = 1; i < part.total; i++) {
        const query = `item_part=${i}&item_digest=${encodeURIComponent(part.digest)}`;
        const next = await api<unknown>(`${path}${path.includes("?") ? "&" : "?"}${query}`, init);
        if (!isRecord(next) || !isItemFragment(next.item_fragment)) break;
        if (holder.append(next.item_fragment)) return historyPage(holder.value());
      }
    } catch (error) {
      if (error instanceof ApiError && error.code === "item_page_changed" && attempt === 0) continue;
      if (error instanceof ApiError || error instanceof TypeError || isAbort(error)) throw error;
    }
    throw new Error(t("lib-api.item_page_incomplete"));
  }
}

/** A nil slice is an empty page. A rejected row invalidates the entire position proof,
 * including the opaque journal cursor, while usable neighbors remain readable. */
export function decodedPage<P extends { items: unknown }>(page: P): Omit<P, "items"> & ItemsPage {
  const items = transcriptItems(page.items);
  const invalid = page.items !== null && (!Array.isArray(page.items) || page.items.length !== items.length);
  return invalid ? { ...page, items, partial: true, invalidRows: true } : { ...page, items };
}

// Keep unknown item kinds readable. Validate row identity before any cursor or echo observes it.
function validRow(item: unknown): item is Item {
  if (!isRecord(item) || !identifier(item.id) || !positive(item.seq) || !identifier(item.kind) || !string(item.role)) return false;
  if (item.stored != null && (!isRecord(item.stored) || !boolean(item.stored.complete))) return false;
  return (item.full_size === undefined || position(item.full_size)) && (item.text == null || string(item.text)) &&
    (item.client_msg_id == null || string(item.client_msg_id)) && (item.tool_use_id == null || string(item.tool_use_id));
}

/** Both HTTP and socket transcript readers validate row identities and collections before projecting folds. */
export function transcriptItems(value: unknown): Item[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((raw: unknown) => {
    if (!validRow(raw)) return [];
    let item = raw;
    if (item.receipt) {
      const { handoff, decisions } = item.receipt;
      if ((handoff && !isHandoff(handoff)) || (decisions && (!Array.isArray(decisions) || !decisions.every(isDecision))) || (!handoff && !decisions)) {
        item = { ...item, receipt: undefined };
      }
    }
    if (item.injected && (!isRecord(item.injected) || typeof item.injected.kind !== "string" || typeof item.injected.line !== "string")) return [];
    if (item.injected?.decisions !== undefined) {
      const decisions = wireList(item.injected.decisions, isDecision);
      if (decisions !== item.injected.decisions) item = { ...item, injected: { ...item.injected, decisions } };
    }
    if (item.kind === "fold" && (!Number.isSafeInteger(item.fold?.through_seq) || item.fold!.through_seq < item.seq ||
      (item.fold?.through_id != null && typeof item.fold.through_id !== "string"))) return [];
    const fold = item.fold;
    const usage = wireList(item.usage, isRecord);
    if (!fold) return [usage === item.usage ? item : { ...item, usage }];
    const toolNames = wireList(fold.tool_names, (name) => typeof name === "string");
    const images = wireList(fold.images, isRecord);
    const tasks = wireList(fold.tasks, isRecord);
    const changes = fold.changes === null ? null : wireList(fold.changes, isRecord);
    const sources = wireList(fold.sources, isRecord);
    const foldUsage = wireList(fold.usage, isRecord);
    if (usage === item.usage && toolNames === fold.tool_names && images === fold.images &&
      tasks === fold.tasks && changes === fold.changes && sources === fold.sources && foldUsage === fold.usage) return [item];
    return [{ ...item, usage, fold: { ...fold, tool_names: toolNames, images, tasks, changes, sources, usage: foldUsage } }];
  });
}

function wireList<T>(value: T[] | undefined, valid: (entry: unknown) => boolean): T[] | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.every(valid) ? value : value.filter(valid);
}
