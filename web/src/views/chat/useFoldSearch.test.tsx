// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { searchChat } from "../../lib/chat-search-match";
import type { Item, ItemsPage } from "../../lib/types";
import { useFoldSearch, type FoldSearch } from "./useFoldSearch";

interface Pending { signal: AbortSignal; resolve: (page: ItemsPage) => void; reject: (e: Error) => void }
const calls: Pending[] = [];
const requested: string[] = [];
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: (path: string, { signal }: { signal: AbortSignal }) => {
    requested.push(path);
    return new Promise<ItemsPage>((resolve, reject) => calls.push({ signal, resolve, reject }));
  },
}));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const item = (id: string, seq: number, text: string): Item => ({ id, seq, role: "assistant", kind: "tool_result", text });
let root: Root;
let result: FoldSearch;
function Probe({ seq, end = "end#0", on = true, epoch }: { seq: number; end?: string; on?: boolean; epoch?: number }) {
  const fold: Item = { id: "fold:t2", seq: 1, role: "assistant", kind: "fold", fold: { through_seq: seq, through_id: end, items: 1, tools: 1, thoughts: 0 } };
  result = useFoldSearch("m", "s", "history", [fold], on, epoch);
  return null;
}
const render = (seq: number, end?: string, on = true, epoch?: number) => act(() => root.render(<Probe seq={seq} end={end} on={on} epoch={epoch} />));
const page = async (items: Item[], more = false, history?: string) => act(async () => calls.shift()!.resolve({ items, more, history }));
const reject = async () => act(async () => calls.shift()!.reject(new Error("offline")));

beforeEach(() => {
  calls.length = 0;
  requested.length = 0;
  root = createRoot(document.createElement("div"));
});
afterEach(() => {
  act(() => root.unmount());
});

describe("folded search ranges", () => {
  it("indexes each changed range and reuses an unchanged range", async () => {
    await render(4);
    await page([item("end#0", 4, "OldNeedle")]);
    await render(6);
    await page([item("old", 3, "OldNeedle"), item("end#0", 6, "NewNeedle")]);
    expect(requested).toHaveLength(2);
    expect(requested[1]).toContain("through_seq=6");
    expect(searchChat(result.items, "NewNeedle").hits).toHaveLength(1);
    expect(result.remaining).toBe(false);

    await render(6);
    expect(requested).toHaveLength(2); // unchanged range: no new read

    await render(6, "end#1");
    expect(result.fetched.size).toBe(0);
    await page([item("end#1", 6, "NewNeedle")]);
    expect(requested).toHaveLength(3);
    expect(result.remaining).toBe(false);
  });

  it("clears a failed fold's partial warning after a fully successful retry", async () => {
    await render(4);
    await reject();
    expect(result.failed).toBe(true);

    await render(4, undefined, false);
    await render(4);
    await page([item("end#0", 4, "RetryNeedle")]);
    expect(searchChat(result.items, "RetryNeedle").hits).toHaveLength(1);
    expect(result.failed).toBe(false);
  });
});

it("keeps accepted pages and retries the unconfirmed cursor after a page makes no progress", async () => {
  await render(4);
  await page([item("first#0", 2, "FirstNeedle")], true, "history");
  expect(requested.at(-1)).toContain("from_seq=3");
  await page([], true, "history");
  expect(result.items.map((row) => row.id)).toEqual(["first#0"]);
  expect(result.failed).toBe(true);
  act(() => result.continueSearch());
  expect(requested.at(-1)).toContain("from_seq=3");
  await page([item("end#0", 4, "LastNeedle")]);
  expect(result.items.map((row) => row.id)).toEqual(["first#0", "end#0"]);
  expect(result.remaining).toBe(false);
});

it("searches the 20 accepted pages and resumes at page 21 without duplicate callbacks or requests", async () => {
  await render(21);
  for (let seq = 1; seq <= 20; seq++) await page([item(`step${seq}#0`, seq, "FirstNeedle")], true);
  expect(requested).toHaveLength(20);
  expect(result.items).toHaveLength(20);
  expect(result.remaining).toBe(true);
  expect(result.loading).toBe(false);
  act(() => { result.continueSearch(); result.continueSearch(); });
  expect(requested).toHaveLength(21);
  expect(requested[20]).toContain("from_seq=21");
  await page([item("end#0", 21, "BeyondPageTwenty")]);
  expect(searchChat(result.items, "BeyondPageTwenty").hits).toHaveLength(1);
  expect(result.remaining).toBe(false);
});

it("can search past 4 MiB using the same retained range", async () => {
  await render(2);
  await page([item("step#0", 1, "钥".repeat(1_398_102))], true);
  expect(requested).toHaveLength(1);
  expect(result.items).toHaveLength(1);
  expect(result.remaining).toBe(true);
  act(() => result.continueSearch());
  expect(requested[1]).toContain("from_seq=2");
  await page([item("end#0", 2, "BeyondByteBudget")]);
  expect(searchChat(result.items, "BeyondByteBudget").hits).toHaveLength(1);
});

it("stops immediately and drops late pages after history replacement at the same sequence", async () => {
  await render(4);
  await page([item("prefix#0", 2, "OldNeedle")], true);
  const late = calls.shift()!;
  await render(4, undefined, true, 1);
  expect(late.signal.aborted).toBe(true);
  expect(result.items).toEqual([]);
  const next = calls.shift()!;
  act(() => result.stopSearch());
  expect(next.signal.aborted).toBe(true);
  expect(result.loading).toBe(false);
  await act(async () => {
    late.resolve({ items: [item("end#0", 4, "LateNeedle")] });
    next.resolve({ items: [item("end#0", 4, "StoppedNeedle")] });
  });
  expect(result.items).toEqual([]);
  expect(result.remaining).toBe(true);
  expect(requested).toHaveLength(3);
});

it("does not publish or resume a cursor rejected by the server history", async () => {
  await render(4);
  await page([item("prefix#0", 2, "OldNeedle")], true, "history");
  await page([item("end#0", 4, "WrongHistory")], false, "replacement");
  expect(result.items).toEqual([]);
  expect(result.stale).toBe(true);
  expect(result.loading).toBe(false);
  act(() => result.continueSearch());
  expect(requested).toHaveLength(2);
});
