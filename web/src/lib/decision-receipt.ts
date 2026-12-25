// What the owner decided, as the receipt in the chat tells it (views/chat/DecisionReceipt.tsx). Two of the hub's own say it: the record it
// keeps in Main's feed as an answer is taken, whoever the answer goes to, and the message Main hears it by, which comes when Main does.
import type { ResumedDecision } from "./continuity-wire";
import type { FeedItem } from "./feed";
import type { ChatLine } from "./timeline-types";
import { record } from "./wire-guards";

const words = (value: unknown) => typeof value === "string" && value.trim() ? value : undefined;
const rowsOf = (item: FeedItem) => Array.isArray(item.body?.items) ? item.body.items.filter(record) : [];

/** The questions of a record that have an answer. One from before questions had ids is told by the record's own, and one from before they were
 *  kept in full has its summary. */
export function recordedAnswers(item: FeedItem): ResumedDecision[] {
  const rows = rowsOf(item);
  return (rows.length ? rows : [item.body ?? {}]).map((row) => ({
    id: words(row.id) ?? item.id, question: words(row.question), action_id: words(row.action_id), answer: words(row.answer), note: words(row.note), todo_id: words(row.todo_id) ?? (item.ref || undefined),
  })).filter(({ answer }) => answer);
}

/** Whether the owner gave these answers. What somebody else settled is news to them, not their words. */
export const ownersAnswers = (decisions: readonly ResumedDecision[]) =>
  decisions.length > 0 && decisions.every(({ answer, status }) => answer && (!status || status === "completed"));

const inputSeq = (line: ChatLine) => line.kind === "segment" ? line.seg.user?.rawInput?.[0]?.seq : undefined;

/** The feed less what a message on the page tells. The message has the better place, over what Main did with the answer; the record stands in
 *  until it is there, and for good where Main hears nothing of it: an answer to an Agent. */
export function untold(feed: FeedItem[], lines: readonly ChatLine[]): FeedItem[] {
  const told = new Map<string, number>();
  for (const line of lines) {
    const seq = inputSeq(line);
    if (line.kind === "segment" && seq !== undefined) for (const { id } of line.seg.user?.injected?.decisions ?? []) told.set(id, seq);
  }
  if (!told.size) return feed;
  // a question asked anew was answered anew: only a message from after the record is about this answer
  const isTold = (item: FeedItem, id: unknown) => typeof id === "string" && (told.get(id) ?? -1) > (item.after_seq ?? -1);
  return feed.flatMap((item) => {
    const rows = item.kind === "answered" ? rowsOf(item) : [], left = rows.filter((row) => !isTold(item, row.id));
    if (left.length === rows.length) return [item];
    return left.length ? [{ ...item, body: { ...item.body, items: left } }] : [];
  });
}
