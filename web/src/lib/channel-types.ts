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
  /** The item holds more than its preview shows. */
  more?: boolean;
  /** What handled the version the item holds now, newest change first. */
  deliveries?: InboxDeliverySummary[];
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
  /** The consumers in a line, while a rule runs or is paused. */
  flow_summary?: InboxFlowSummary;
}

// ---- the Inbox consumers' flow (server/internal/assistantwire inbox_consumers.go) ----

/** GET /inbox/flow: each item that arrived since `since` is in one bucket, so they add up to `received`. */
export interface InboxFlowSnapshot {
  since: string;
  received: number;
  muted: number;
  waiting: number;
  delivered: number;
  attention: number;
  unrouted: number;
}

export type InboxDeliveryState = "pending" | "running" | "delivered" | "failed" | "uncertain" | "skipped";

/** One rule's handling of one item version. */
export interface InboxDeliverySummary {
  rule_id: string;
  item_id: string;
  version: string;
  run_id?: string;
  state: InboxDeliveryState;
  reason?: string;
  outcome?: string;
  /** session:<machine>/<session>, todo:<id>, … */
  ref?: string;
  error?: string;
  not_before: string;
  created_at: string;
  finished_at?: string;
}

/** The consumers in a line (InboxViewPage.flow_summary). */
export interface InboxFlowSummary {
  active_rules: number;
  paused_rules: number;
  /** Items whose delivery failed or may not have arrived. */
  attention: number;
}

/** GET /inbox/flow/runs?rule_id=…: a rule's latest handlings, newest first; also a retried run's rows. */
export interface InboxFlowRuns {
  runs: InboxDeliverySummary[];
}
