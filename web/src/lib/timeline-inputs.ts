import { inputOrigin, isUserInput } from "./turn-input";
import type { UserMessage } from "./timeline-types";
import type { Item } from "./types";

export interface TimelineInput {
  clientMessageID: string;
  localOrder?: number;
  logicalInputSeq?: number;
  itemID?: string;
  delivery: "sending" | "sent" | "recorded";
}

export interface LocalInput extends TimelineInput {
  delivery: "sending" | "sent";
  localOrder: number;
  afterSeq?: number;
  msg: UserMessage;
}

export const localInput = Symbol("localInput");
export type TimelineItem = Item & { [localInput]?: LocalInput };

export function pendingID(clientMessageID: string) {
  return "pending:" + clientMessageID;
}

/** Only the presentation receives local boundaries. They must never become
 * transcript positions, delivery receipts, cache entries or navigation targets. */
export function projectInputs(items: Item[], local: LocalInput[]): TimelineItem[] {
  const recorded = new Map<string, Item>();
  const positions = new Set<number>();
  const duplicates = new Set<string>();
  const entryID = (item: Item) => item.id.split("#", 1)[0];
  for (const item of items) {
    if (!isUserInput(item) || (!local.length && !item.client_msg_id)) continue;
    const { injected, source } = inputOrigin(item);
    if (injected || source || item.from) continue;
    if (!item.client_msg_id) positions.add(item.seq);
    const id = item.client_msg_id;
    if (!id) continue;
    const prior = recorded.get(id);
    if (!prior || prior.queued && !item.queued) recorded.set(id, item);
    if (prior && prior.seq !== item.seq) duplicates.add(entryID(recorded.get(id) === item ? prior : item));
  }
  const rows = duplicates.size ? items.filter((item) => !isUserInput(item) || !duplicates.has(entryID(item))) : items;
  if (!local.length) return rows;
  const result: TimelineItem[] = [];
  let at = 0;
  // Keep the original queue rank even when a preceding operation has echoed.
  // Only the head can own new work before a logical start is available.
  const ordered = local.toSorted((a, b) => a.localOrder - b.localOrder);
  for (const [i, input] of ordered.entries()) {
    if (recorded.has(input.clientMessageID) ||
      input.logicalInputSeq !== undefined && positions.has(input.logicalInputSeq)) continue;
    const boundary = input.logicalInputSeq ?? (i === 0 && input.afterSeq !== undefined ? input.afterSeq + 1 : undefined);
    while (at < rows.length && (boundary === undefined || rows[at].seq < boundary)) result.push(rows[at++]);
    const seq = boundary ?? (rows.at(-1)?.seq ?? 0) + 1;
    result.push({ id: pendingID(input.clientMessageID), role: "user", kind: "text", seq,
      client_msg_id: input.clientMessageID, ts: input.msg.ts, [localInput]: input });
  }
  return result.length ? result.concat(rows.slice(at)) : rows;
}
