import type { FeedItem } from "./feed";

/** A string field of an item's body. */
export function field(it: FeedItem, key: string): string | undefined {
  const v = it.body?.[key];
  return typeof v === "string" ? v : undefined;
}

// Legacy agent-targeted scheduled task notices that older hubs appended to the main chat feed before they became
// push-only (en/zh-Hans templates of assistant-schedule.agent_run_done_notice).
// i18n-ignore: matches persisted legacy hub feed notice prefixes across both locales.
const LEGACY_SCHEDULED_RUN_NOTICE = /^(?:定时任务「.+?」（.+?）：|Scheduled task “.+?” \(.+?\): )/;

/** Legacy hub `notice` emitted for an external/agent-targeted scheduled run: never rendered in the main chat timeline. */
export function isLegacyScheduledRunNotice(it: FeedItem): boolean {
  if (it.kind !== "notice") return false;
  return LEGACY_SCHEDULED_RUN_NOTICE.test(field(it, "text")?.trim() ?? "");
}

/** The manager assigns this stable namespace to instruction sync conflicts, including About me edits.
 *  These are historical reports for Settings, not messages in the exchange that triggered the sync. */
export const instructionConflict = (it: FeedItem) => it.kind === "notice" && it.id.startsWith("instruction-conflict-");

const outsideChat = (it: FeedItem) => instructionConflict(it) || isLegacyScheduledRunNotice(it);

/** `notice`: a line the hub wrote in the user's language (#4305), e.g. a routine running again once the computer and
 *  model are ready; undefined when it has no words or is a hidden legacy scheduled-run broadcast. */
export function feedNotice(it: FeedItem): string | undefined {
  if (it.kind !== "notice" || outsideChat(it)) return undefined;
  return field(it, "text")?.trim() || undefined;
}

/** A receipt for Persona's send to a task. A direct message from the user has no `from` field. */
export function sentByPersona(it: FeedItem): boolean {
  return it.kind === "routed" && it.body?.from === "assistant";
}

/** The tool call is the conversation entry for an answer supplied by an Agent. */
export function assistantAnswered(it: FeedItem): boolean {
  return it.kind === "answered" && it.body?.by === "assistant";
}

/** What a Persona conversation draws of its feed (#8237): a task's card comes
 *  once, when it is handed out, and updates in place; how it goes on (a receipt for each stretch of work, its Agent's
 *  reports, its reviews) is its row in Needs you / In progress, never another card. Legacy retired feed kinds
 *  (today, message, view) stored in older databases are filtered out as well. */
const RETIRED_FEED_KINDS: ReadonlySet<string> = new Set(["receipt", "report", "review", "today", "message", "view"]);

/** Feed item kinds the conversation timeline or settings draw; sent to servers with `feed_window_v1` so undrawn kinds stay off the wire. */
export const DRAWN_FEED_KINDS = ["plan", "task", "answered", "routed", "notice", "brief", "rule", "memory"] as const;

export function drawnFeed(feed: FeedItem[]): FeedItem[] {
  return feed.filter((it) => !RETIRED_FEED_KINDS.has(it.kind) &&
    !sentByPersona(it) && !assistantAnswered(it) &&
    !outsideChat(it) && !legacyToolApproval(it));
}

function legacyToolApproval(it: FeedItem): boolean {
  if (it.kind !== "answered") return false;
  const [detail] = answeredItems(it);
  // Old feed records stored a localized first line from permissionQuestion instead of the card kind.
  return Boolean(detail && /^(?:Use |使用 )[\w.:-]+(?:$|[\r\n])/.test(detail.question) &&
    /^(?:Approved|Denied|批准了|拒绝了)(?:$|[ :：·\r\n])/.test(detail.answer)); // i18n-ignore: legacy Hub wire text
}

/** One question of an answered card and what the user answered. */
export interface AnsweredItem {
  question: string;
  answer: string;
}

/** `answered`: every question of the card with the user's answer in full, newlines kept (#1231). A record from before
 *  it has only its line (question, answer), which stands in; empty when there is nothing to show. */
export function answeredItems(it: FeedItem): AnsweredItem[] {
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  const raw = it.body?.items;
  if (Array.isArray(raw)) {
    const out = raw.flatMap((x): AnsweredItem[] => {
      if (!x || typeof x !== "object") return [];
      const o = x as Record<string, unknown>;
      const one = { question: str(o.question), answer: str(o.answer) };
      return one.question || one.answer ? [one] : [];
    });
    if (out.length) return out;
  }
  const line = { question: field(it, "question") ?? "", answer: field(it, "answer") ?? "" };
  return line.question || line.answer ? [line] : [];
}

/** Upserts from either feed reader share a stable identity and retain a published transcript anchor. */
export function mergeInto(list: FeedItem[], items: FeedItem[], pushed?: ReadonlySet<string>): FeedItem[] {
  if (!items.length) return list;
  const byId = new Map(list.map((item) => [item.id, item]));
  let changed = false;
  for (const item of items) {
    const previous = byId.get(item.id);
    const [newer, older]: [FeedItem, FeedItem | undefined] = previous && pushed?.has(item.id) ? [previous, item] : [item, previous];
    const after_seq = newer.after_seq ?? older?.after_seq;
    if (previous && after_seq === previous.after_seq && (newer === previous || JSON.stringify(previous.body) === JSON.stringify(newer.body))) continue;
    byId.set(item.id, after_seq === newer.after_seq ? newer : { ...newer, after_seq });
    changed = true;
  }
  return changed ? [...byId.values()].sort((a, b) => Date.parse(a.at) - Date.parse(b.at) || a.id.localeCompare(b.id)) : list;
}
