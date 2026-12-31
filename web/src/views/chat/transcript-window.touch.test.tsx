// @vitest-environment jsdom
// On iOS a scrollTop write during a touch or its momentum is ignored or ends the gesture, so a height learned then is
// corrected in two steps: the rows are drawn shifted back by it at once, and scrollTop takes it once the momentum is over.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { forgetRowHeights } from "./row-heights";
import { TranscriptViewport, TranscriptWindow } from "./transcript-window";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let scroller: HTMLDivElement;
let resized: { cb: ResizeObserverCallback; targets: Set<Element> }[];
const heights = new Map<string, number>();
const rows = (prefix: string, count: number) => Array.from({ length: count }, (_, i) => ({ id: `${prefix}-${i}` }));
const row = (id: string) => scroller.querySelector<HTMLElement>(`[data-window-row="${id}"]`)!;
const at = (id: string) => Number(/translateY\((-?[\d.]+)px\)/.exec(row(id).style.transform)![1]);
/** Where a row shows, from the top of the view. */
const seen = (id: string) => at(id) - scroller.scrollTop;
const scrollTo = (top: number) => act(() => { scroller.scrollTop = top; scroller.dispatchEvent(new Event("scroll")); });
const touch = (type: string) => act(() => { scroller.dispatchEvent(new Event(type)); });
function resize(id: string, size: number) {
  heights.set(id, size);
  const target = row(id);
  act(() => {
    for (const { cb, targets } of resized) {
      if (targets.has(target)) cb([{ target, borderBoxSize: [{ blockSize: size, inlineSize: 390 }] } as unknown as ResizeObserverEntry], {} as ResizeObserver);
    }
  });
}

beforeEach(() => {
  vi.useFakeTimers();
  forgetRowHeights();
  heights.clear();
  resized = [];
  vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)");
  vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal("ResizeObserver", class {
    record: (typeof resized)[number];
    constructor(cb: ResizeObserverCallback) { resized.push(this.record = { cb, targets: new Set() }); }
    observe(el: Element) { this.record.targets.add(el); }
    unobserve(el: Element) { this.record.targets.delete(el); }
    disconnect() { this.record.targets.clear(); }
  });
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) {
    return heights.get(this.dataset.windowRow ?? "") ?? 100;
  });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    let top = -scroller.scrollTop;
    for (let el: HTMLElement | null = this; el && el !== scroller; el = el.parentElement) {
      top += Number(/translateY\((-?[\d.]+)px\)/.exec(el.style.transform)?.[1] ?? 0);
    }
    const height = this === scroller ? 600 : parseFloat(this.style.height) || heights.get(this.dataset.windowRow ?? "") || 100;
    return { x: 0, y: top, top: this === scroller ? 0 : top, left: 0, right: 390, bottom: (this === scroller ? 0 : top) + height, width: 390, height, toJSON() {} };
  });
  scroller = document.createElement("div");
  Object.defineProperties(scroller, { clientHeight: { value: 600 }, clientWidth: { value: 390 }, scrollHeight: { value: 50_000 } });
  scroller.scrollTo = ((to: ScrollToOptions) => { scroller.scrollTop = to.top!; }) as typeof scroller.scrollTo;
  const content = document.createElement("div");
  scroller.append(content);
  document.body.append(scroller);
  root = createRoot(content);
});

afterEach(() => {
  act(() => root.unmount());
  scroller.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("holds a correction through a fling without moving what is read, then writes it", () => {
  scroller.scrollTop = 2_000;
  act(() => root.render(
    <TranscriptViewport.Provider value={{ scroller, register: () => () => {}, ownsScroll: () => false }}>
      <TranscriptWindow scope="chat" rows={rows("row", 60)} idOf={(r) => r.id} estimate={() => 100} gap={0} kind="lines" draw={(r) => <p>{r.id}</p>} />
    </TranscriptViewport.Provider>,
  ));
  touch("touchstart");
  scrollTo(1_990);
  touch("touchend");
  scrollTo(1_950);
  const before = seen("row-21");
  resize("row-16", 340); // a step above the view turns out taller
  expect(scroller.scrollTop).toBe(1_950); // the fling is left alone
  expect(seen("row-21")).toBe(before); // and nothing jumps
  scrollTo(1_900);
  expect(seen("row-21")).toBe(before + 50);
  act(() => { vi.advanceTimersByTime(400); });
  expect(scroller.scrollTop).toBe(1_900 + 240);
  expect(seen("row-21")).toBe(before + 50);
});

it("writes both corrections when the chat and an open stretch of work in it each held one", () => {
  scroller.scrollTop = 2_600;
  heights.set("line-20", 4_000);
  act(() => root.render(
    <TranscriptViewport.Provider value={{ scroller, register: () => () => {}, ownsScroll: () => false }}>
      <TranscriptWindow scope="chat" rows={rows("line", 40)} idOf={(r) => r.id} estimate={(r) => heights.get(r.id) ?? 100} gap={0} kind="lines" draw={(r) => r.id === "line-20" ? (
        <TranscriptWindow scope="chat/work" rows={rows("step", 40)} idOf={(s) => s.id} estimate={() => 100} gap={0} kind="work" draw={(s) => <p>{s.id}</p>} />
      ) : <p>{r.id}</p>} />
    </TranscriptViewport.Provider>,
  ));
  // a drag that comes to rest before the finger lifts: no momentum, and no scroll event after it
  touch("touchstart");
  scrollTo(2_590);
  scrollTo(2_550);
  resize("line-18", 160); // +60 in the chat, above the stretch
  resize("step-3", 130); // +30 in the stretch, above the view
  act(() => { vi.advanceTimersByTime(400); });
  expect(scroller.scrollTop).toBe(2_550);
  touch("touchend");
  act(() => { vi.advanceTimersByTime(400); });
  expect(scroller.scrollTop).toBe(2_550 + 60 + 30);
});

it("keeps the unread row measurable beyond overscan without moving the tail or mounting its neighbors", () => {
  scroller.scrollTop = 4_000;
  act(() => root.render(
    <TranscriptViewport.Provider value={{ scroller, register: () => () => {} }}>
      <TranscriptWindow scope="chat" rows={rows("row", 60)} pin="row-2" idOf={(r) => r.id} estimate={() => 100} gap={0} kind="lines" draw={(r) => <p>{r.id}</p>} />
    </TranscriptViewport.Provider>,
  ));
  expect(seen("row-2")).toBe(-3_800);
  expect(row("row-3")).toBeNull();
  expect(seen("row-40")).toBe(0);
});
