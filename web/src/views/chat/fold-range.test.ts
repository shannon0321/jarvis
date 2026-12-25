import { beforeEach, describe, expect, it, vi } from "vitest";
import { readItemsPage } from "../../lib/item-upserts";
import type { Item, ItemsPage } from "../../lib/types";
import { FoldExpansion } from "./fold-expansion";
import { readFoldRange, type FoldItem } from "./fold-range";

vi.mock("../../lib/item-upserts", () => ({ readItemsPage: vi.fn() }));
const read = vi.mocked(readItemsPage);
const fold: FoldItem = {
  id: "fold:step#0", seq: 3, kind: "fold", role: "assistant",
  fold: { items: 4, tools: 1, thoughts: 0, through_seq: 10, through_id: "segment:two:done#1" },
};
const step = (id: string, seq: number): Item => ({ id, seq, kind: "tool_result", role: "assistant" });
const readRange = (onPage = vi.fn(), signal = new AbortController().signal) =>
  readFoldRange({ path: "/sessions/m/s", fold, signal, onPage });

beforeEach(() => { read.mockReset(); });

describe("unfolded range reads", () => {
  it("reads whole sequence groups across segments and stops at the inclusive bound", async () => {
    const first = [step("step#0", 3), step("step#1", 3)];
    const next = [step("segment:two:done#0", 10), step("segment:two:done#1", 10)];
    read.mockResolvedValueOnce({ items: first, more: true, history: "h" })
      .mockResolvedValueOnce({ items: next, more: true, history: "h" });
    const onPage = vi.fn();
    await expect(readRange(onPage)).resolves.toBe("complete");
    expect(read.mock.calls[1][0]).toContain("from_seq=4");
    expect(onPage.mock.calls).toEqual([[first, 4, "h"], [next, undefined, "h"]]);
  });

  it.each([
    { items: [], more: true },
    { items: [step("step#0", 3)], more: true },
    { items: [step("segment:two:done#1", 10)], history: "other" },
    { items: [step("segment:two:done#0", 10)] },
  ] satisfies ItemsPage[])("rejects a broken continuation without publishing it (%j)", async (page) => {
    const first = [step("step#0", 3)];
    read.mockResolvedValueOnce({ items: first, more: true, history: "h" }).mockResolvedValueOnce(page);
    const onPage = vi.fn();
    await expect(readRange(onPage)).resolves.toBe("interrupted");
    expect(read).toHaveBeenCalledTimes(2);
    expect(onPage.mock.calls).toEqual([[first, 4, "h"]]);
  });

  it("rejects explicitly partial data and transports failures to the caller", async () => {
    const partial = { items: [step("segment:two:done#1", 10)], partial: true };
    read.mockResolvedValueOnce(partial).mockRejectedValueOnce(new Error("offline"));
    const onPage = vi.fn();
    await expect(readRange(onPage)).resolves.toBe("interrupted");
    await expect(readRange(onPage)).rejects.toThrow("offline");
    expect(onPage).not.toHaveBeenCalled();
  });

  it("ignores a response that lands after cancellation", async () => {
    const controller = new AbortController();
    read.mockImplementationOnce(async () => {
      controller.abort();
      return { items: [step("segment:two:done#1", 10)] };
    });
    const onPage = vi.fn();
    await expect(readRange(onPage, controller.signal)).resolves.toBe("interrupted");
    expect(onPage).not.toHaveBeenCalled();
    expect(read.mock.calls[0][1]?.signal).toBe(controller.signal);
  });
});

it("keeps the shared expansion alive when one of its readers cancels", async () => {
  const expansion = new FoldExpansion();
  const caller = new AbortController();
  let answer!: (page: ItemsPage) => void;
  read.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
  const apply = vi.fn();
  const first = expansion.expand("m", "s", fold, apply, caller.signal);
  const second = expansion.expand("m", "s", fold, apply);
  caller.abort();
  expect(read).toHaveBeenCalledTimes(1);
  expect(read.mock.calls[0][1]?.signal?.aborted).toBe(false);
  answer({ items: [step("segment:two:done#1", 10)] });
  await expect(first).resolves.toBe(false);
  await expect(second).resolves.toBe(true);
  expect(apply).toHaveBeenCalledTimes(1);
});

it("lets navigation share a bounded batch and finish the range without starting over", async () => {
  const long: FoldItem = { ...fold, fold: { ...fold.fold, through_seq: 23, items: 21 } };
  for (let seq = 3; seq < 23; seq++) read.mockResolvedValueOnce({ items: [step("step#" + seq, seq)], more: true });
  read.mockResolvedValueOnce({ items: [step("segment:two:done#1", 23)] });
  const expansion = new FoldExpansion();
  const apply = vi.fn();
  const onMore = vi.fn();
  const bounded = expansion.expand("m", "s", long, apply, undefined, { onMore, resume: false });
  const navigation = expansion.expand("m", "s", long, apply, undefined, { throughEnd: true });
  await expect(bounded).resolves.toBe(false);
  await expect(navigation).resolves.toBe(true);
  expect(onMore).toHaveBeenCalledTimes(1);
  expect(read).toHaveBeenCalledTimes(21);
});

it("cancels an expansion invalidated by a history change before applying the response", async () => {
  const expansion = new FoldExpansion(() => { expansion.clear(); return false; });
  read.mockResolvedValueOnce({ items: [step("segment:two:done#1", 10)], history: "replacement" });
  const apply = vi.fn();
  const onMore = vi.fn();
  await expect(expansion.expand("m", "s", fold, apply, undefined, { onMore, resume: false })).resolves.toBe(false);
  expect(read.mock.calls[0][1]?.signal?.aborted).toBe(true);
  expect(apply).not.toHaveBeenCalled();
  expect(onMore).not.toHaveBeenCalled();
});

it("reads a fold again when it is back on screen after its range was read", async () => {
  let rows: Item[] = [fold];
  const expansion = new FoldExpansion(undefined, () => rows);
  const apply = (update: (have: Item[]) => Item[]) => { rows = update(rows); };
  const end = step("segment:two:done#1", 10);
  read.mockResolvedValueOnce({ items: [end] }).mockResolvedValueOnce({ items: [end] });
  await expect(expansion.expand("m", "s", fold, apply)).resolves.toBe(true);
  expect(rows).toEqual([end]);
  // read and gone from the screen: a second ask (a jump into it) costs nothing
  await expect(expansion.expand("m", "s", fold, apply)).resolves.toBe(true);
  expect(read).toHaveBeenCalledTimes(1);
  rows = [fold];
  await expect(expansion.expand("m", "s", fold, apply)).resolves.toBe(true);
  expect(read).toHaveBeenCalledTimes(2);
  expect(rows).toEqual([end]);
});
