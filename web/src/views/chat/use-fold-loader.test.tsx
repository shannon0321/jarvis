// @vitest-environment jsdom
// An open group's folds are read one after another by one run: a fold that comes in does not cancel the next read.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Item } from "../../lib/types";
import type { ExpandFold } from "./fold-expansion";
import { useFoldLoader } from "./use-fold-loader";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const fold = (seq: number): Item => ({ id: `fold:${seq}`, seq, role: "assistant", kind: "fold", fold: { through_seq: seq + 4, items: 5, tools: 5, thoughts: 0 } });

interface Read {
  id: string;
  signal: AbortSignal;
  resume: boolean;
  answer: (complete: boolean, more?: boolean) => Promise<void>;
}

let root: Root;
let reads: Read[];
let state: ReturnType<typeof useFoldLoader>;

const expandFold: ExpandFold = (item, signal, batch) => new Promise((resolve) => {
  const interactive = batch && "onMore" in batch ? batch : undefined;
  reads.push({
    id: item.id, signal: signal!, resume: Boolean(interactive?.resume),
    answer: (complete, more) => act(async () => {
      if (more) interactive?.onMore();
      resolve(complete);
    }),
  });
});

function Group({ folds, expand }: { folds: Item[]; expand: ExpandFold }) {
  state = useFoldLoader(folds, expand);
  return null;
}
const draw = (folds: Item[], expand = expandFold) => act(async () => root.render(<Group folds={folds} expand={expand} />));
const asked = () => reads.map((read) => read.id);

beforeEach(() => {
  reads = [];
  root = createRoot(document.createElement("div"));
});
afterEach(() => act(() => root.unmount()));

it("goes on to the next fold while the last one's rows are drawn", async () => {
  await draw([fold(10), fold(20), fold(30)]);
  expect(asked()).toEqual(["fold:10"]);
  await reads[0].answer(true);
  expect(asked()).toEqual(["fold:10", "fold:20"]);
  await draw([fold(20), fold(30)]); // the first fold's rows are on screen: the list is another one
  expect(reads[1].signal.aborted).toBe(false);
  expect(asked()).toEqual(["fold:10", "fold:20"]);
  await reads[1].answer(true);
  await draw([fold(30)]);
  expect(reads[2].signal.aborted).toBe(false);
  expect(state.loading).toBe(true);
  await reads[2].answer(true);
  await draw([]);
  expect(asked()).toEqual(["fold:10", "fold:20", "fold:30"]);
  expect(state).toMatchObject({ loading: false, status: null });
});

it("takes a fold that joins the list, and one that is folded again, in the same run", async () => {
  await draw([fold(10), fold(20)]);
  await reads[0].answer(true);
  await draw([fold(20), fold(30)]);
  await draw([fold(10), fold(20), fold(30)]);
  await reads[1].answer(true);
  expect(asked()).toEqual(["fold:10", "fold:20", "fold:10"]);
  await reads[2].answer(true);
  expect(asked().at(-1)).toBe("fold:30");
  expect(reads.every((read) => !read.signal.aborted)).toBe(true);
});

it("reads the others past one that failed, and asks again on a retry", async () => {
  await draw([fold(10), fold(20)]);
  await reads[0].answer(false);
  expect(asked()).toEqual(["fold:10", "fold:20"]);
  await reads[1].answer(false, true);
  expect(state).toMatchObject({ loading: false, status: "failed" });
  await act(async () => state.retry());
  expect(state).toMatchObject({ loading: true, status: null });
  expect(reads[2]).toMatchObject({ id: "fold:10", resume: true });
});

it("a read that rejects counts as failed", async () => {
  await draw([fold(10)], vi.fn(async () => { throw new Error("offline"); }));
  expect(state).toMatchObject({ loading: false, status: "failed" });
});

it("stops when the group closes, the chat changes or the page goes", async () => {
  await draw([fold(10)]);
  await draw([]);
  expect(reads[0].signal.aborted).toBe(true);
  expect(state.loading).toBe(false);
  await draw([fold(10)]);
  await draw([fold(10)], (...args) => expandFold(...args));
  expect(reads[1].signal.aborted).toBe(true);
  expect(reads).toHaveLength(3);
  await draw([]);
  await draw([fold(10)]);
  act(() => root.unmount());
  expect(reads[3].signal.aborted).toBe(true);
  root = createRoot(document.createElement("div"));
});
