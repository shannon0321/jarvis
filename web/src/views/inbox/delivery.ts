// What an Inbox item's deliveries say on its row: the one outcome line it shows, whether it can be sent to the main
// conversation, and which run can be sent again. The deliveries are those of the version the item holds, newest first
// (assistant/inboxview).
import type { InboxDeliverySummary, InboxViewItem, InboxViewState } from "../../lib/types";

/** The built-in consumers that send an item to the main conversation. */
const TO_MAIN = ["builtin/owner-send", "builtin/deliver-to-main"];

export const toMain = (d: InboxDeliverySummary) => TO_MAIN.includes(d.rule_id);

/** Due this soon or past due: it goes now. Later, it waits for its time. */
const SOON_MS = 10_000;

const dueNow = (d: InboxDeliverySummary, now = Date.now()) => Date.parse(d.not_before) - now <= SOON_MS;

/** Under way right now, so the page looks again soon. */
export const isSending = (d: InboxDeliverySummary, now = Date.now()) => d.state === "running" || (d.state === "pending" && dueNow(d, now));

const needsOwner = (d: InboxDeliverySummary) => d.state === "failed" || d.state === "uncertain";

export type Outcome =
  /** The delivery failed, or may or may not have arrived: the owner can send it again. */
  | { kind: "failed" | "uncertain" | "running" | "waiting"; delivery: InboxDeliverySummary }
  /** Who dealt with a filed item, and where it went, if anywhere. */
  | { kind: "triage"; delivery?: InboxDeliverySummary }
  | { kind: "delivered" | "filed"; delivery: InboxDeliverySummary }
  /** Nothing but a linked to-do or delegated task. */
  | { kind: "links" };

/** The one line a row says below its text, or none: what wants the owner first, then what is under way, then who dealt
 *  with it (with the way to where it went), then what was done with it. One line, so nothing is said twice. */
export function outcomeOf(item: InboxViewItem, state: InboxViewState, now = Date.now()): Outcome | null {
  const all = item.deliveries ?? [];
  const attention = all.find(needsOwner);
  if (attention) return { kind: attention.state as "failed" | "uncertain", delivery: attention };
  const active = all.find((d) => d.state === "running") ?? all.find((d) => d.state === "pending");
  if (active) return { kind: isSending(active, now) ? "running" : "waiting", delivery: active };
  const delivered = all.find((d) => d.state === "delivered" && !d.reason);
  if (state !== "open" && (item.triage_note || item.handled_by)) return { kind: "triage", delivery: delivered };
  if (delivered) return { kind: "delivered", delivery: delivered };
  const filed = all.find((d) => d.reason === "gate_archived");
  if (filed) return { kind: "filed", delivery: filed };
  return item.linked_a2a_task_id || item.linked_todo_id || item.todo_id ? { kind: "links" } : null;
}

/** "Send to Main" is offered until this version has gone there, is on its way, or waits for a retry. */
export const canSendToMain = (item: InboxViewItem) => !item.deliveries?.some((d) => toMain(d) && d.state !== "skipped");

/** The run of a delivery that failed or may not have arrived. */
export const retryRunOf = (item: InboxViewItem) => item.deliveries?.find((d) => needsOwner(d) && d.run_id)?.run_id;

/** What a preview adds under the title: nothing it only repeats, and only what follows when the title is its start. */
export function previewRest(title: string, preview: string): string {
  const stem = title.replace(/…$/, "").trimEnd();
  if (!stem || !preview.startsWith(stem)) return preview;
  const rest = preview.slice(stem.length).trimStart();
  if (!rest || rest === "…") return "";
  return title.endsWith("…") ? `…${rest}` : rest;
}

/** Where a delivery's ref leads in the app; a web address opens in a new tab. */
export function refTarget(ref: string | undefined): { route: { name: "session"; mid: string; sid: string } | { name: "todos"; id: string } } | { url: string } | null {
  if (!ref) return null;
  const session = /^session:([^/]+)\/(.+)$/.exec(ref);
  if (session) return { route: { name: "session", mid: session[1], sid: session[2] } };
  const todo = /^todo:(.+)$/.exec(ref);
  if (todo) return { route: { name: "todos", id: todo[1] } };
  return /^https?:\/\//.test(ref) ? { url: ref } : null;
}
