// @vitest-environment jsdom
// The chat's scroll state and a windowed list together, over a layout computed from what they write: each row has a real
// height the list only learns by drawing it. Whatever lands, one place stays still and the view is never left empty.
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Item } from "../../lib/types";
import { forgetRowHeights } from "./row-heights";
import { TranscriptViewport, TranscriptWindow } from "./transcript-window";
import { useChatScroll } from "./use-chat-scroll";
import type { Transcript } from "./useTranscript";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const VIEW = 600;
const ESTIMATE = 100;
const heights = new Map<string, number>();
const heightOf = (id: string) => heights.get(id) ?? 100 + (Number(id.slice(1)) * 97) % 500;
const items = (from: number, to: number): Item[] => Array.from({ length: to - from }, (_, i) => ({ id: `r${from + i}`, seq: from + i, role: "user", kind: "text", text: "" }));
const idOf = (item: Item) => item.id;
const estimate = () => ESTIMATE;
const noop = () => {};
const none: never[] = [];

let root: Root;
let host: HTMLElement;
let top = 0;
let view: ReturnType<typeof useChatScroll>;
let observers: { cb: ResizeObserverCallback; seen: Map<Element, number> }[] = [];

function Chat({ rows, replaceEpoch = 0 }: { rows: Item[]; replaceEpoch?: number }) {
  const [, setHistoryWindow] = useState(0);
  const tr = { items: rows, replaceEpoch, loading: false, setFollowing: noop, loadEarlier: async () => undefined } as unknown as Transcript;
  view = useChatScroll({
    isMain: false, tr, pending: none, outbox: none, interactionCount: 0, revealLoadedInputs: noop, setHistoryWindow,
    earlier: { liveItems: rows, liveHasMore: false, stretches: none, stretchDays: none, hasMore: false, loadingEarlier: false, loadEarlier: async () => undefined, host: null },
  });
  return (
    <div data-scroller ref={view.scrollRef} onScroll={view.onScroll}>
      <div data-content>
        <TranscriptViewport.Provider value={view.viewport}>
          <TranscriptWindow scope="chat" rows={rows} idOf={idOf} estimate={estimate} gap={0} kind="lines"
            draw={(row) => <div className="contents" data-line={row.id}><div data-row={row.id} /></div>} />
        </TranscriptViewport.Provider>
      </div>
    </div>
  );
}

const box = () => host.querySelector<HTMLElement>('[data-transcript-window="lines"]')!;
const scroller = () => host.querySelector<HTMLElement>("[data-scroller]")!;
const contentHeight = () => box() ? parseFloat(box().style.height) : [...host.querySelectorAll<HTMLElement>("[data-row]")].reduce((sum, row) => sum + heightOf(row.dataset.row!), 0);
const startOf = (row: HTMLElement) => {
  const placed = row.closest<HTMLElement>("[data-window-row]");
  if (placed) return Number(/translateY\((-?[\d.]+)px\)/.exec(placed.style.transform)![1]);
  const rows = [...host.querySelectorAll<HTMLElement>("[data-row]")];
  return rows.slice(0, rows.indexOf(row)).reduce((sum, one) => sum + heightOf(one.dataset.row!), 0);
};
/** What the reader sees: each drawn row in view with its offset. */
const seen = () => new Map([...host.querySelectorAll<HTMLElement>("[data-row]")].map((row) => [row.dataset.row!, startOf(row) - top] as const)
  .filter(([id, at]) => at < VIEW && at + heightOf(id) > 0));
/** One frame: the scroll event, then the sizes that changed. */
const frame = () => {
  act(() => { scroller().dispatchEvent(new Event("scroll")); });
  for (let n = 0; n < 6; n++) act(() => {
    for (const { cb, seen } of observers) {
      const changed = [...seen].filter(([el, was]) => el.isConnected && el.getBoundingClientRect().height !== was);
      for (const [el] of changed) seen.set(el, el.getBoundingClientRect().height);
      if (changed.length) cb(changed.map(([target]) => ({ target, contentRect: target.getBoundingClientRect(), borderBoxSize: [{ blockSize: target.getBoundingClientRect().height, inlineSize: 700 }] })) as unknown as ResizeObserverEntry[], {} as ResizeObserver);
    }
  });
};
const show = (rows: Item[], replaceEpoch?: number) => { act(() => root.render(<Chat rows={rows} replaceEpoch={replaceEpoch} />)); };
const wheel = (deltaY: number) => {
  act(() => { scroller().dispatchEvent(new WheelEvent("wheel", { deltaY, bubbles: true })); });
  scroller().scrollTop = top + deltaY;
  frame();
};

beforeEach(() => {
  forgetRowHeights();
  heights.clear();
  observers = [];
  top = 0;
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduced-motion"), addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal("ResizeObserver", class {
    record: (typeof observers)[number];
    constructor(cb: ResizeObserverCallback) { observers.push(this.record = { cb, seen: new Map() }); }
    observe(el: Element) { this.record.seen.set(el, -1); }
    unobserve(el: Element) { this.record.seen.delete(el); }
    disconnect() { this.record.seen.clear(); }
  });
  const height = (el: HTMLElement): number => el.hasAttribute("data-scroller") ? VIEW
    : el.dataset.windowRow ? heightOf(el.dataset.windowRow) : el.dataset.row ? heightOf(el.dataset.row) : contentHeight();
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return height(this); });
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(VIEW);
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => Math.max(VIEW, contentHeight()));
  vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => top = Math.max(0, Math.min(top, Math.max(VIEW, contentHeight()) - VIEW)));
  vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((to) => { top = Math.max(0, Math.min(to, Math.max(VIEW, contentHeight()) - VIEW)); });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    if (this.hasAttribute("data-scroller")) return new DOMRect(0, 0, 700, VIEW);
    const row = this.dataset.row ? this : this.dataset.windowRow ? this.querySelector<HTMLElement>("[data-row]") : null;
    return new DOMRect(0, (row ? startOf(row) : 0) - top, 700, height(this));
  });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("keeps what is read in place as older pages land and the list becomes a window", () => {
  show(items(200, 220));
  frame();
  expect(box()).toBeNull();
  wheel(-1500);
  for (let from = 180; from >= 100; from -= 20) {
    const before = [...seen()][0];
    show(items(from, 220));
    expect(seen().get(before[0])).toBe(before[1]); // already before the first paint
    frame();
    expect(seen().get(before[0])).toBe(before[1]);
    wheel(-300);
  }
  expect(box()).not.toBeNull();
});

it("shows the rows of the place it is thrown to, before and after its scroll event", () => {
  show(items(0, 120));
  frame();
  wheel(-900);
  for (const to of [60, 15_000, 400, 22_000, 0]) {
    top = to; // something else moves the view; an update of the chat comes before the event that says so
    show(items(0, 120));
    frame();
    const drawn = [...seen()];
    expect(Math.min(...drawn.map(([, at]) => at))).toBeLessThanOrEqual(0); // no gap at the top, nor at the bottom
    expect(Math.max(...drawn.map(([id, at]) => at + heightOf(id)))).toBeGreaterThanOrEqual(VIEW);
    frame();
    expect([...seen()]).toEqual(drawn); // and it rests there
  }
});

it("stays with a row it was sent to while the rows above it turn out taller", () => {
  show(items(0, 80));
  frame();
  wheel(-900);
  act(() => { expect(view.mountLine("r30", "start")).toBe(true); });
  frame();
  act(() => view.landRow(host.querySelector<HTMLElement>('[data-row="r30"]')!, -12));
  frame();
  expect(seen().get("r30")).toBe(12);
  heights.set("r28", 900);
  frame();
  frame();
  expect(seen().get("r30")).toBe(12);
});

it("finds what was read in a replaced history, wherever its window has that row now", () => {
  show(items(100, 160));
  frame();
  wheel(-4000);
  const [id, at] = [...seen()][0];
  show(items(20, 160), 1);
  frame();
  expect(seen().get(id)).toBe(at);
});

it("goes to the end of a replaced history that no longer has what was read", () => {
  show(items(100, 160));
  frame();
  wheel(-4000);
  show(items(300, 360), 1);
  frame();
  expect(view.isFollowing()).toBe(true);
  expect(seen().has("r359")).toBe(true);
  expect(top).toBe(scroller().scrollHeight - VIEW);
});
