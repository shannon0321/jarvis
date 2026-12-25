// The owner's Inbox view (server/internal/assistant/inboxview): the messages external channels ingested, listed by
// state, opened, and marked handled or archived (or opened again).
import { api, enc } from "./api";
import type { InboxViewDetail, InboxViewItem, InboxViewPage, InboxViewState } from "./types";

export type InboxFilter = InboxViewState | "all";

export const INBOX_FILTERS: InboxFilter[] = ["open", "handled", "archived", "all"];

export function listInbox(state: InboxFilter, source?: string, before?: string): Promise<InboxViewPage> {
  const q = new URLSearchParams({ state, limit: "50" });
  if (source) q.set("source", source);
  if (before) q.set("before", before);
  return api(`/inbox/items?${q.toString()}`);
}

export function openInboxItem(id: string): Promise<InboxViewDetail> {
  return api(`/inbox/items/${enc(id)}`);
}

/** Records how an item was dealt with: handled and archived file it, open brings it back. */
export function markInboxItem(id: string, state: InboxViewState, triageNote?: string): Promise<InboxViewDetail> {
  return api(`/inbox/items/${enc(id)}/mark`, { method: "POST", json: triageNote === undefined ? { state } : { state, triage_note: triageNote } });
}

/** An item's state; a manager before triage only says whether it was filed. */
export function inboxState(item: InboxViewItem): InboxViewState {
  return item.state ?? (item.done_at ? "archived" : "open");
}

/** Who handled an item, as the badge names it: the owner, the secretary (assistant), an external Agent, or a name. */
export function handledByKind(by?: string): "owner" | "assistant" | "peer" | "other" | "" {
  if (!by) return "";
  if (by === "owner" || by === "assistant") return by;
  return by.startsWith("peer:") ? "peer" : "other";
}
