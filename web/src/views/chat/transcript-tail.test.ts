import { expect, it } from "vitest";
import type { Item } from "../../lib/types";
import { FoldExpansion } from "./fold-expansion";
import { transcriptTail, type WindowState } from "./transcript-tail";

const input = (seq: number): Item => ({ seq, id: String(seq), role: "user", kind: "text", text: "Question" });

it("retains the paged unread prefix across pushes and a return to the end", () => {
  let view: WindowState = { items: Array.from({ length: 8 }, (_, i) => input(i + 9)), hasMore: true };
  const tail = transcriptTail(() => view, (change) => { view = { ...view, ...change }; },
    new FoldExpansion(() => true, () => view.items));
  tail.pinUnread(true);
  const requestedBefore = tail.earlierCursor();
  tail.reduce({ kind: "upsert", batch: [input(17)], revise: false });
  expect(tail.earlierCursor()).toBe(requestedBefore);
  tail.applyEarlier(Array.from({ length: 8 }, (_, i) => input(i + 1)), false);
  tail.setFollowing(false);
  tail.setFollowing(true);
  tail.trim();
  tail.reduce({ kind: "upsert", batch: [input(18)], revise: false });
  expect(view.items.map((row) => row.seq)).toEqual(Array.from({ length: 18 }, (_, i) => i + 1));
  expect(view.hasMore).toBe(false);
  expect(tail.items().map((row) => row.seq)).toEqual([11, 12, 13, 14, 15, 16, 17, 18]);
  tail.pinUnread(false);
  tail.trim();
  expect(view.items).toEqual(tail.items());
  expect(view.hasMore).toBe(true);
});
