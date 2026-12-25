// @vitest-environment jsdom
// TranscriptWindow virtualization scroll-stability contracts:
// - Mounting, crossing WINDOW_MIN_ROWS, enabled true->false->true cycles, or swapping scrollers at non-zero
//   scrollTop must never snap to 0 or to a stale offset.
// - Nested TranscriptWindows must not double-adjust scrollTop when their enclosing outer row is above the viewport.
// - Viewport-owned scroll phases (atEnd / anchor / landing / glide) suppress virtualizer adjustments.
// - First measurements compensate rows starting above the fold without stale flat[] snowballing across one commit;
//   re-measurements only compensate rows strictly above the fold.
// - scrollMargin ignores hidden/collapsed layout (display: none / clientHeight === 0) and refreshes when enclosing
//   row transforms, container sizes, or animations settle.
// - Measured heights outlive the window: a remount lays its rows out where they were, not by estimates.
// - A stretch of work crossing WINDOW_MIN_ROWS keeps its rows' elements and their places.
// - reveal(id, "start") only brings the row into range: what keeps it in place across measurements is the chat's place.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { forgetRowHeights } from "./row-heights";
import { TranscriptViewport, TranscriptWindow, WINDOW_MIN_ROWS, type RevealAlign } from "./transcript-window";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface FakeRO {
  cb: ResizeObserverCallback;
  targets: Set<Element>;
}

let observers: FakeRO[] = [];
let rowHeights = new Map<string, number>();
let boxMargins = new WeakMap<HTMLElement, () => number>();
let hiddenBoxes = new WeakSet<HTMLElement>();

function makeRows(count: number, prefix = "row"): { id: string }[] {
  return Array.from({ length: count }, (_, i) => ({ id: `${prefix}-${i}` }));
}

function makeScroller(initialTop = 0, height = 800, scrollHeight = 20_000) {
  const scroller = document.createElement("div");
  const scrollCalls: number[] = [];
  let clientH = height;
  const setClientHeight = (v: number) => { clientH = v; };
  Object.defineProperties(scroller, {
    clientHeight: { configurable: true, get: () => clientH },
    clientWidth: { configurable: true, value: 900 },
    offsetHeight: { configurable: true, get: () => clientH },
    offsetWidth: { configurable: true, value: 900 },
    scrollHeight: { configurable: true, value: scrollHeight, writable: true },
  });
  scroller.getBoundingClientRect = () => ({
    x: 0, y: 0, top: 0, left: 0, right: 900, bottom: clientH, width: 900, height: clientH, toJSON() {},
  });
  scroller.scrollTop = initialTop;
  scroller.scrollTo = ((arg?: ScrollToOptions | number, y?: number) => {
    const top = typeof arg === "number" ? (y ?? 0) : (arg?.top ?? scroller.scrollTop);
    scrollCalls.push(top);
    scroller.scrollTop = Math.max(0, top);
  }) as typeof scroller.scrollTo;
  const content = document.createElement("div");
  scroller.append(content);
  return { scroller, content, scrollCalls, setClientHeight };
}

function triggerResize(target: Element, blockSize?: number) {
  for (const ro of observers) {
    if (!ro.targets.has(target)) continue;
    const entry = {
      target,
      borderBoxSize: blockSize === undefined ? undefined : [{ blockSize, inlineSize: 900 }],
      contentRect: { height: blockSize ?? 0, width: 900 },
    } as unknown as ResizeObserverEntry;
    act(() => {
      ro.cb([entry], {} as ResizeObserver);
    });
  }
}

let host: HTMLDivElement;
let root: Root;
const origOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
const origGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect;

beforeEach(() => {
  forgetRowHeights();
  observers = [];
  rowHeights = new Map();
  boxMargins = new WeakMap();
  hiddenBoxes = new WeakSet();
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class {
    #rec: FakeRO;
    constructor(cb: ResizeObserverCallback) {
      this.#rec = { cb, targets: new Set() };
      observers.push(this.#rec);
    }
    observe(el: Element) { this.#rec.targets.add(el); }
    unobserve(el: Element) { this.#rec.targets.delete(el); }
    disconnect() { this.#rec.targets.clear(); }
  };
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get(this: HTMLElement) {
      const key = this.dataset?.windowRow;
      if (key && rowHeights.has(key)) return rowHeights.get(key)!;
      return origOffsetHeight?.get ? origOffsetHeight.get.call(this) : 0;
    },
  });
  HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
    if (this.dataset?.transcriptWindow || boxMargins.has(this)) {
      if (hiddenBoxes.has(this)) {
        return { x: 0, y: 0, top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, toJSON() {} };
      }
      const scroller = this.parentElement?.closest<HTMLElement>("[data-test-scroller]");
      const margin = boxMargins.get(this)?.() ?? 0;
      const top = margin - (scroller?.scrollTop ?? 0);
      const height = parseFloat(this.style.height) || 1000;
      return { x: 0, y: top, top, left: 0, right: 900, bottom: top + height, width: 900, height, toJSON() {} };
    }
    return origGetBoundingClientRect.call(this);
  };
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  if (origOffsetHeight) Object.defineProperty(HTMLElement.prototype, "offsetHeight", origOffsetHeight);
  HTMLElement.prototype.getBoundingClientRect = origGetBoundingClientRect;
  vi.restoreAllMocks();
});

function attachScroller(initialTop = 0, height = 800, scrollHeight = 20_000) {
  const res = makeScroller(initialTop, height, scrollHeight);
  res.scroller.setAttribute("data-test-scroller", "1");
  host.append(res.scroller);
  return res;
}

describe("TranscriptWindow scroll stability", () => {
  it("preserves non-zero scrollTop on initial mount and when crossing WINDOW_MIN_ROWS", () => {
    const { scroller, content, scrollCalls } = attachScroller(2400);
    const mount = createRoot(content);
    const viewport = { scroller, register: () => () => {} };

    const small = makeRows(WINDOW_MIN_ROWS);
    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={viewport}>
          <TranscriptWindow scope="test" rows={small} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });
    expect(scroller.scrollTop).toBe(2400);
    expect(scrollCalls).toEqual([]);

    const large = makeRows(40);
    for (const r of large) rowHeights.set(r.id, 148);
    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={viewport}>
          <TranscriptWindow scope="test" rows={large} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });
    expect(scroller.scrollTop).toBe(2400);
    expect(scrollCalls).toEqual([]);

    act(() => mount.unmount());
  });

  it("re-seeds scrollOffset across enabled true -> false -> true on the same scroller", () => {
    const { scroller, content, scrollCalls } = attachScroller(3200);
    const mount = createRoot(content);
    const viewport = { scroller, register: () => () => {} };
    const large = makeRows(40);
    const small = makeRows(12);
    for (const r of large) rowHeights.set(r.id, 148);

    const draw = (rows: { id: string }[]) => act(() => {
      mount.render(
        <TranscriptViewport.Provider value={viewport}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });

    // 1. Enabled at scrollTop = 3200.
    draw(large);
    expect(scroller.scrollTop).toBe(3200);
    expect(scrollCalls).toEqual([]);

    // 2. returnToTail trims rows <= WINDOW_MIN_ROWS (enabled: true -> false) and lands at a different offset.
    draw(small);
    scroller.scrollTop = 900;

    // 3. Paginating back past WINDOW_MIN_ROWS (enabled: false -> true) on the SAME scroller must stay at 900,
    //    not jump back to the stale cached scrollOffset (3200).
    draw(large);
    expect(scroller.scrollTop).toBe(900);
    expect(scrollCalls).toEqual([]);

    act(() => mount.unmount());
  });

  it("seeds scrollOffset from the new scroller on scroller swap without jumping to the old offset", () => {
    const first = attachScroller(3000);
    const second = attachScroller(1200);
    const rows = makeRows(35);
    for (const r of rows) rowHeights.set(r.id, 148);

    const renderWith = (scroller: HTMLDivElement) => act(() => {
      root.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {} }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });

    renderWith(first.scroller);
    expect(first.scrollCalls).toEqual([]);
    expect(first.scroller.scrollTop).toBe(3000);

    renderWith(second.scroller);
    expect(second.scrollCalls).toEqual([]);
    expect(second.scroller.scrollTop).toBe(1200);
  });

  it("never snaps a nested TranscriptWindow to 0 and skips double-adjustment when the outer row is above the viewport", () => {
    const { scroller, content, scrollCalls } = attachScroller(2200);
    const mount = createRoot(content);
    const outerRows = makeRows(32, "outer");
    const innerRows = makeRows(30, "inner");
    for (const r of outerRows) rowHeights.set(r.id, 148);
    for (const r of innerRows) rowHeights.set(r.id, 80);

    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {} }}>
          <TranscriptWindow
            scope="outer"
            rows={outerRows}
            idOf={(r) => r.id}
            estimate={() => 148}
            gap={20}
            kind="lines"
            draw={(r, i) => i === 12 ? (
              <TranscriptWindow scope="test" rows={innerRows} idOf={(n) => n.id} estimate={() => 80} gap={6} kind="work" draw={(n) => <div>{n.id}</div>} />
            ) : <div>{r.id}</div>}
          />
        </TranscriptViewport.Provider>,
      );
    });

    expect(scroller.scrollTop).toBe(2200);
    expect(scrollCalls).not.toContain(0);

    const innerBox = content.querySelector<HTMLElement>('[data-transcript-window="work"]')!;
    expect(innerBox).not.toBeNull();
    const outerRow = innerBox.closest<HTMLElement>("[data-window-row]")!;
    outerRow.getBoundingClientRect = () => ({
      x: 0, y: -500, top: -500, left: 0, right: 900, bottom: -50, width: 900, height: 450, toJSON() {},
    });
    const innerItem = innerBox.querySelector<HTMLElement>("[data-window-row]")!;
    expect(innerItem).not.toBeNull();
    const beforeCalls = scrollCalls.length;
    rowHeights.set(innerItem.dataset.windowRow!, 260);
    triggerResize(innerItem, 260);
    expect(scrollCalls.length).toBe(beforeCalls);

    act(() => mount.unmount());
  });

  it("suppresses virtualizer scroll adjustment while viewport owns scroll (atEnd / anchor / landing / glide)", () => {
    const { scroller, content, scrollCalls } = attachScroller(1600);
    const mount = createRoot(content);
    let owned = true;
    const rows = makeRows(35);
    for (const r of rows) rowHeights.set(r.id, 148);
    // Row 8 starts at 8 * 168 = 1344 < 1600 (straddling top edge once measured at 500px -> end 1844).
    rowHeights.set("row-8", 500);

    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {}, ownsScroll: () => owned }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });
    expect(scrollCalls).toEqual([]);
    expect(scroller.scrollTop).toBe(1600);

    // Once user scrolls away (ownsScroll -> false), re-measuring a row strictly above (row-6: 1008..1156 <= 1600) adjusts scrollTop.
    owned = false;
    const row6 = content.querySelector<HTMLElement>('[data-window-row="row-6"]')!;
    const row8 = content.querySelector<HTMLElement>('[data-window-row="row-8"]')!;
    expect(row6).not.toBeNull();
    expect(row8).not.toBeNull();
    rowHeights.set("row-6", 248);
    triggerResize(row6, 248);
    expect(scroller.scrollTop).toBe(1700);

    // Re-measuring row-8 (which straddles the top edge: start 1444 < 1700 < end 1944) must NOT drag the viewport down.
    rowHeights.set("row-8", 700);
    triggerResize(row8, 700);
    expect(scroller.scrollTop).toBe(1700);

    act(() => mount.unmount());
  });

  it("compensates first measurements above scrollOffset without snowballing into rows below in the same commit", () => {
    // Mount initially at scrollTop = 0 so marginReady is true and only rows 0..9 are measured.
    const { scroller, content } = attachScroller(0, 800, 30_000);
    const mount = createRoot(content);
    let registered: ((id: string, align?: RevealAlign) => boolean) | null = null;
    const rows = makeRows(50);
    for (let i = 0; i < 50; i++) rowHeights.set(`row-${i}`, i < 15 ? 148 : 448);

    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{
          scroller,
          register: (fn) => { registered = fn; return () => { registered = null; }; },
          ownsScroll: () => false,
        }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });

    // Programmatically jump to row-25 (start = 25 * 168 = 4200).
    // Overscan mounts unmeasured rows 20..34 in a single React commit, whose sizes then come one after another:
    // Rows 20..24 start strictly below 4200 (5 rows * +300px = +1500px -> scrollTop = 5700).
    // Row 25 starts at 4200 (refreshed to 5700, NOT < 5700), and rows 26..34 start > 5700.
    // Without refreshing flat[] before checking item.start, rows 25..34 would read stale estimates < 5700 and snowball!
    act(() => {
      expect(registered!("row-25", "start")).toBe(true);
    });
    expect(scroller.scrollTop).toBe(4200);
    act(() => {
      scroller.dispatchEvent(new Event("scroll"));
    });
    for (let i = 20; i < 35; i++) triggerResize(content.querySelector(`[data-window-row="row-${i}"]`)!, 448);
    expect(scroller.scrollTop).toBe(5700);

    act(() => mount.unmount());
  });

  it("ignores hidden layout (display: none / clientHeight === 0) and refreshes scrollMargin on transform and resize", async () => {
    const { scroller, content, setClientHeight } = attachScroller(2000);
    const mount = createRoot(content);
    let currentMargin = 1000;
    const rows = makeRows(30);
    for (const r of rows) rowHeights.set(r.id, 100);

    const outerWrapper = document.createElement("div");
    outerWrapper.setAttribute("data-window-row", "outer-0");
    outerWrapper.style.transform = "translateY(1000px)";
    content.append(outerWrapper);
    const innerMount = createRoot(outerWrapper);

    act(() => {
      innerMount.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {} }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 100} gap={10} kind="work" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });

    const box = outerWrapper.querySelector<HTMLElement>('[data-transcript-window="work"]')!;
    expect(box).not.toBeNull();
    boxMargins.set(box, () => currentMargin);
    triggerResize(content);

    // Shift outer wrapper upward by 600px (MutationObserver on [data-window-row] style).
    currentMargin = 400;
    act(() => { outerWrapper.style.transform = "translateY(400px)"; });
    await act(async () => { await Promise.resolve(); });

    const firstMounted = box.querySelector<HTMLElement>("[data-window-row]")!;
    const idx = Number(firstMounted.dataset.index);
    expect(firstMounted.style.transform).toBe(`translateY(${idx * 110}px)`);

    // Simulate display: none (zero rect or clientHeight === 0) while scrolled deep:
    // margin MUST NOT be overwritten with 0 - 0 + scrollTop (2000).
    hiddenBoxes.add(box);
    triggerResize(content);
    hiddenBoxes.delete(box);
    const prevHeight = scroller.clientHeight;
    setClientHeight(0);
    triggerResize(scroller);
    setClientHeight(prevHeight);
    triggerResize(scroller);

    // After hiding/unhiding checks, rows must still reflect the real 400px margin (not a poisoned 2000px margin).
    const mountedAfterHidden = [...box.querySelectorAll<HTMLElement>("[data-window-row]")];
    expect(mountedAfterHidden.some((el) => Number(el.dataset.index) === 15)).toBe(true);

    // Sibling height change notifies content ResizeObserver and refreshes margin so tail rows mount cleanly.
    currentMargin = 150;
    scroller.scrollTop = 3000;
    act(() => { scroller.dispatchEvent(new Event("scroll")); });
    triggerResize(content);
    const mountedAfterResize = [...box.querySelectorAll<HTMLElement>("[data-window-row]")];
    expect(mountedAfterResize.some((el) => Number(el.dataset.index) === 29)).toBe(true);

    act(() => innerMount.unmount());
    act(() => mount.unmount());
  });

  it("brings a row into range on reveal(id, 'start'), then leaves the offset to the chat", () => {
    const { scroller, content, scrollCalls } = attachScroller(0, 800, 20_000);
    const mount = createRoot(content);
    let registered: ((id: string, align?: RevealAlign) => boolean) | null = null;
    const rows = makeRows(40);
    for (const r of rows) rowHeights.set(r.id, 148);

    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{
          scroller,
          register: (fn) => { registered = fn; return () => { registered = null; }; },
        }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });

    expect(registered).not.toBeNull();
    const box = content.querySelector<HTMLElement>('[data-transcript-window="lines"]')!;
    boxMargins.set(box, () => 240);
    triggerResize(content);

    // Row 20 starts at 20 * 168 = 3360 relative to box; with scrollMargin 240:
    // it starts at 3360 + 240 = 3600.
    act(() => {
      const ok = registered!("row-20", "start");
      expect(ok).toBe(true);
    });
    expect(scroller.scrollTop).toBe(3600);

    // Follow-up scroll event mounts row-20 immediately (not dropped as spurious).
    act(() => {
      scroller.dispatchEvent(new Event("scroll"));
    });
    expect(box.querySelector('[data-window-row="row-20"]')).not.toBeNull();
    // Nothing goes on steering towards the row: the view moved by the chat since stays where it was put.
    scroller.scrollTop = 3_400;
    act(() => { scroller.dispatchEvent(new Event("scroll")); });
    expect(scroller.scrollTop).toBe(3_400);
    expect(scrollCalls).toEqual([]);

    act(() => mount.unmount());
  });

  /** Where each mounted row is, by id: its transform in a window. */
  const places = (box: Element) => Object.fromEntries([...box.querySelectorAll<HTMLElement>(":scope > [data-window-row]")]
    .map((el) => [el.dataset.windowRow, Number(/translateY\((-?[\d.]+)px\)/.exec(el.style.transform)![1])]));

  it("lays rows out by the heights measured before it unmounted, not by estimates", () => {
    const { scroller, content, scrollCalls } = attachScroller(0);
    const rows = makeRows(60);
    for (const r of rows) rowHeights.set(r.id, 90);
    const viewport = { scroller, register: () => () => {} };
    const open = (scope: string) => {
      const mount = createRoot(content);
      act(() => {
        mount.render(
          <TranscriptViewport.Provider value={viewport}>
            <TranscriptWindow scope={scope} rows={rows} idOf={(r) => r.id} estimate={() => 35} gap={0} kind="work" draw={(r) => <div>{r.id}</div>} />
          </TranscriptViewport.Provider>,
        );
      });
      return { box: content.querySelector('[data-transcript-window="work"]')!, unmount: () => act(() => mount.unmount()) };
    };
    const first = open("chat/group");
    // while the reader scrolls, new rows are measured by the observer
    for (let top = 0; top <= 4_800; top += 400) {
      act(() => { scroller.scrollTop = top; scroller.dispatchEvent(new Event("scroll")); });
      for (const row of first.box.querySelectorAll("[data-window-row]")) triggerResize(row, 90);
    }
    expect((first.box as HTMLElement).style.height).toBe("5400px");
    first.unmount();

    scroller.scrollTop = 3_600;
    scrollCalls.length = 0;
    const again = open("chat/group");
    expect((again.box as HTMLElement).style.height).toBe("5400px");
    expect(places(again.box)["row-40"]).toBe(3_600);
    expect(scrollCalls).toEqual([]);
    again.unmount();

    // another group with the same row ids has heights of its own
    scroller.scrollTop = 0;
    const other = open("chat/other");
    expect(parseFloat((other.box as HTMLElement).style.height)).toBeLessThan(5_400);
    other.unmount();
  });

  it("takes a row that measured what was expected as measured: a step opened in it does not drag the view", () => {
    const { scroller, content } = attachScroller(1_600);
    const mount = createRoot(content);
    const rows = makeRows(35);
    for (const r of rows) rowHeights.set(r.id, 148);
    act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {}, ownsScroll: () => false }}>
          <TranscriptWindow scope="test" rows={rows} idOf={(r) => r.id} estimate={() => 148} gap={20} kind="lines" draw={(r) => <div>{r.id}</div>} />
        </TranscriptViewport.Provider>,
      );
    });
    // row-9 straddles the top edge: 1512..1660
    const row = content.querySelector<HTMLElement>('[data-window-row="row-9"]')!;
    rowHeights.set("row-9", 500);
    triggerResize(row, 500);
    expect(scroller.scrollTop).toBe(1_600);
    act(() => mount.unmount());
  });

  it("keeps the elements, places and focus of a stretch of work as its 25th step makes it a window", () => {
    const { scroller, content, scrollCalls } = attachScroller(300, 400);
    const mount = createRoot(content);
    const height = (i: number) => (i % 2 ? 36 : 120);
    // in flow the test gives each row its height: jsdom has no layout
    const prior = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight")!;
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", { configurable: true, get(this: HTMLElement) {
      const step = this.dataset.windowRow ?? this.querySelector<HTMLElement>("[data-step]")?.dataset.step;
      return step?.startsWith("step-") ? height(Number(step.slice(5))) : 0;
    } });
    let mounts = 0;
    const draw = (count: number) => act(() => {
      mount.render(
        <TranscriptViewport.Provider value={{ scroller, register: () => () => {}, ownsScroll: () => false }}>
          <TranscriptWindow scope="chat/live" rows={makeRows(count, "step")} idOf={(r) => r.id} estimate={() => 35} gap={0} kind="work"
            draw={(r) => <button type="button" data-step={r.id} ref={(el) => { if (el && !el.dataset.seen) { el.dataset.seen = "1"; mounts++; } }}>{r.id}</button>} />
        </TranscriptViewport.Provider>,
      );
    });
    draw(WINDOW_MIN_ROWS);
    const box = content.firstElementChild as HTMLElement;
    boxMargins.set(box, () => 0);
    expect(box.hasAttribute("data-transcript-window")).toBe(false);
    const step = (i: number) => content.querySelector<HTMLElement>(`[data-step="step-${i}"]`);
    const shown = [4, 5, 6, 7].map(step);
    // the reader is on the last step, below what shows
    act(() => step(23)!.focus());
    const focused = step(23)!;
    mounts = 0;

    draw(WINDOW_MIN_ROWS + 1);
    expect(content.firstElementChild).toBe(box);
    expect(box.getAttribute("data-transcript-window")).toBe("work");
    // what was on screen is not drawn again, and each row is where the ones before it put it
    for (const [i, el] of shown.entries()) expect(step(i + 4)).toBe(el);
    expect(mounts).toBe(0);
    expect(places(box)["step-4"]).toBe(2 * 120 + 2 * 36);
    expect(box.style.height).toBe(`${12 * 156 + 35}px`);
    expect(step(23)).toBe(focused);
    expect(document.activeElement).toBe(focused);
    expect(scroller.scrollTop).toBe(300);
    expect(scrollCalls).toEqual([]);

    act(() => mount.unmount());
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", prior);
  });
});
