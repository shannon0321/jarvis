// ---- the owner's Inbox view (server/internal/assistant/inboxview domain.go): items external channels ingested ----

export interface InboxViewItem {
  id: string;
  source: string;
  adapter_id?: string;
  channel_kind?: string;
  conversation?: string;
  sender?: string;
  title: string;
  preview: string;
  deep_link?: string;
  trust_level?: string;
  todo_id?: string;
  done_at?: string;
  started_at: string;
  updated_at: string;
  /** open (to deal with), handled or archived; absent from a manager before triage (read done_at). */
  state?: InboxViewState;
  /** Whom a channel message mainly addresses, as its gateway read the mentions. */
  addressed_to?: InboxAddressee;
  triage_note?: string;
  /** "owner", "assistant", "peer:<id>" or another name. */
  handled_by?: string;
  handled_at?: string;
  linked_a2a_task_id?: string;
  linked_todo_id?: string;
}

export type InboxViewState = "open" | "handled" | "archived";
export type InboxAddressee = "owner" | "assistant" | "both" | "cc";

export interface InboxViewDetail extends InboxViewItem {
  content: string;
  channel?: Record<string, unknown>;
}

export interface InboxViewPage {
  items: InboxViewItem[];
  next_before?: string;
  /** Items per state under the listing's source and addressee; absent from a manager before triage. */
  counts?: Partial<Record<InboxViewState | "all", number>>;
}
