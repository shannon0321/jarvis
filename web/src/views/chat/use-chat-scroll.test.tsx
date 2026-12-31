// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SEARCH_PAGES } from "../../lib/chat-search";
import type { Item } from "../../lib/types";
import { pullOut } from "../cockpit/pull-out";
import { END, leaveAt, leftAt } from "./chat-scroll-place";
import { useChatScroll } from "./use-chat-scroll";
import type { Stitched } from "./useEarlierStretches";
import type { Transcript } from "./useTranscript";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const firstItem: Item = { id: "example", seq: 10, role: "user", kind: "text", text: "Example" };
const empty: never[] = [];
const loadEarlier = vi.fn<Stitched["loadEarlier"]>();
const setFollowing = vi.fn();
const noop = () => {};
const transcript: Transcript = {
  items: [firstItem], history: "example", loading: false, firstRead: true, error: "", hasMore: true,
  loadingEarlier: false, loadEarlier, setFollowing, expandFold: async () => {}, preview: null, reload: noop,
};
type Scenario = {
  tr?: Partial<Transcript>;
  earlier?: Partial<Stitched>;
  /** The line's row is drawn; without it only a window knows the line. */
  drawn?: boolean;
  /** A new element for the row, as after a remount. */
  rowKey?: string;
  /** Skip restoring a previously saved place (e.g. deep-link `?at=`). */
  skipRestore?: boolean;
  /** Optional reply part inside the row at `metrics.rowStart + partOffset` with `height = 1200`. */
  partOffset?: number;
};

let sid: string | undefined;
let isMain = false;
let root: Root;
let host: HTMLDivElement;
let view: ReturnType<typeof useChatScroll>;
let drawnBy = useChatScroll;
let metrics: { top: number; height: number; viewport: number; rowStart: number };
const observers = new Set<TestResizeObserver>();

class TestResizeObserver {
  targets = new Set<Element>();
  constructor(private notify: ResizeObserverCallback) { observers.add(this); }
  observe(el: Element) { this.targets.add(el); }
  unobserve(el: Element) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); observers.delete(this); }
  resize(el: Element) {
    if (!this.targets.has(el)) return;
    this.notify([{ target: el, contentRect: el.getBoundingClientRect() } as ResizeObserverEntry], this as ResizeObserver);
  }
}

function Probe({ tr: options, earlier, drawn = true, rowKey, skipRestore, partOffset }: Scenario) {
  const [, setHistoryWindow] = useState(0);
  const tr = { ...transcript, ...options };
  view = drawnBy({
    sid, skipRestore, isMain, tr,
    earlier: {
      liveItems: tr.items, liveHasMore: true, stretches: empty, stretchDays: empty,
      hasMore: false, loadingEarlier: false, loadEarlier, host: null, ...earlier,
    },
    pending: empty, outbox: empty, interactionCount: 0, revealLoadedInputs: noop, setHistoryWindow,
  });
  return (
    <div data-scroller ref={view.scrollRef} onScroll={view.onScroll}>
      <div>
        {drawn && (
          <div data-line="example">
            <div key={rowKey} data-disclosure-anchor data-box-height={partOffset !== undefined ? String(partOffset + 1200) : undefined}>
              <button aria-expanded="false">Example</button>
              {partOffset !== undefined && <div data-items="out#0" data-part-offset={String(partOffset)} />}
            </div>
          </div>
        )}
        <textarea />
      </div>
    </div>
  );
}

// the app keeps one list per query, so a list answers for whatever the test last asked for
let screen = { reducedMotion: false, touch: false };
const media = ({ reducedMotion = false, touch = false }) => {
  screen = { reducedMotion, touch };
  vi.stubGlobal("matchMedia", (query: string) => ({
    get matches() { return query.includes("reduced-motion") ? screen.reducedMotion : query.includes("hover") && screen.touch; },
    addEventListener() {}, removeEventListener() {},
  }));
};
const show = (scenario: Scenario = {}) => act(() => root.render(<Probe {...scenario} />));
const scroller = () => host.querySelector<HTMLDivElement>("[data-scroller]")!;
const row = () => host.querySelector<HTMLElement>("[data-disclosure-anchor]")!;
const layout = (changed: Element) => act(() => { for (const ro of observers) ro.resize(changed); });
const scroll = (top: number) => act(() => {
  scroller().scrollTop = top;
  scroller().dispatchEvent(new Event("scroll"));
});
const wheel = (deltaY: number) => act(() => scroller().dispatchEvent(new WheelEvent("wheel", { deltaY, bubbles: true })));
const key = (key: string, target: EventTarget = document.body) =>
  act(() => target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true })));
const touch = (type: string, clientY: number) =>
  act(() => scroller().dispatchEvent(new TouchEvent(type, { touches: [{ clientY } as Touch], bubbles: true })));
const offset = () => row().getBoundingClientRect().top - scroller().getBoundingClientRect().top;
const maxTop = () => Math.max(0, metrics.height - metrics.viewport);

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("ResizeObserver", TestResizeObserver);
  sid = undefined;
  isMain = false;
  media({ reducedMotion: true });
  metrics = { top: 0, height: 2000, viewport: 500, rowStart: 400 };
  vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => metrics.top);
  vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((v) => {
    metrics.top = Math.max(0, Math.min(maxTop(), v));
  });
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => metrics.height);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => metrics.viewport);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    const partOff = this.getAttribute("data-part-offset");
    if (partOff !== null) return new DOMRect(0, 100 + metrics.rowStart + Number(partOff) - metrics.top, 700, 1200);
    const boxH = this.getAttribute("data-box-height");
    const top = this.hasAttribute("data-disclosure-anchor") ? 100 + metrics.rowStart - metrics.top : 100;
    return new DOMRect(0, top, 700, this.hasAttribute("data-scroller") ? metrics.viewport : boxH ? Number(boxH) : 80);
  });
  loadEarlier.mockReset().mockResolvedValue(undefined);
  setFollowing.mockClear();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("holds a jump target through resize without interpreting the jump as a request for earlier history", () => {
  show({ earlier: { hasMore: true } });
  scroll(1000);
  wheel(-25);
  metrics.rowStart = 100;
  act(() => view.landInput(row()));
  scroll(metrics.top);
  expect(offset()).toBe(12);
  expect(document.activeElement).toBe(row());
  expect(loadEarlier).not.toHaveBeenCalled();

  metrics.rowStart += 75;
  layout(scroller().firstElementChild!);
  expect(offset()).toBe(12);
  expect(view.isFollowing()).toBe(false);
  wheel(-25);
  expect(loadEarlier).toHaveBeenCalledTimes(1);
});

it("keeps following through two quick clicks on one row", () => {
  show();
  metrics.rowStart = 1600;
  const button = row().querySelector("button")!;
  act(() => button.click());
  act(() => vi.advanceTimersByTime(100));
  expect(view.away).toBe(false); // no "Jump to bottom" while it unfolds
  act(() => button.click());
  act(() => vi.advanceTimersByTime(300));
  expect(view.isFollowing()).toBe(true);
});

it.each(["dialog", "menu"])("keeps following streamed content while opening a %s from the transcript", (popup) => {
  show();
  const button = row().querySelector("button")!;
  button.setAttribute("aria-haspopup", popup);
  act(() => button.click());
  metrics.height += 120;
  layout(scroller().firstElementChild!);
  expect(view.isFollowing()).toBe(true);
  expect(scroller().scrollTop).toBe(maxTop());
});

it("holds the disclosure row while it expands and resumes following only while the end is near", () => {
  show();
  metrics.rowStart = 1600;
  const button = row().querySelector("button")!;
  act(() => button.click());
  metrics.rowStart += 40;
  metrics.height += 80;
  layout(scroller().firstElementChild!);
  expect(offset()).toBe(100);
  act(() => vi.advanceTimersByTime(300));
  expect(offset()).toBe(100);
  expect(view.isFollowing()).toBe(true);

  // The next content update follows the end, without a second scroll at the end of the animation.
  layout(scroller().firstElementChild!);
  expect(metrics.top).toBe(maxTop());
  act(() => button.click());
  metrics.height += 450;
  layout(scroller().firstElementChild!);
  act(() => vi.advanceTimersByTime(300));
  expect(view.away).toBe(true);
  expect(metrics.top).toBe(1580);
});

it("restores a surviving reading row when a newest-page replacement changes the layout", () => {
  show();
  wheel(-30);
  scroll(370);
  expect(offset()).toBe(30);
  metrics.rowStart = 745;
  show({ tr: { replaceEpoch: 1 }, rowKey: "replaced" });
  expect(metrics.top).toBe(715);
  expect(offset()).toBe(30);
  expect(view.away).toBe(true);
});

it("keeps the row being read in place when a page lands above it, whatever else grew meanwhile", () => {
  show();
  wheel(-30);
  scroll(200);
  expect(offset()).toBe(200);
  metrics.height += 270; // words written below
  layout(scroller().firstElementChild!);
  expect(metrics.top).toBe(200);
  metrics.height += 310; // the older page
  metrics.rowStart += 310;
  show({ tr: { items: [{ ...firstItem, id: "older", seq: 1 }, firstItem] } });
  expect(metrics.top).toBe(510);
  expect(offset()).toBe(200);
});

it("asks the window for the row a landed page pushed out of it, and settles once it is drawn", () => {
  show();
  wheel(-30);
  scroll(370);
  const reveal = vi.fn(() => true);
  act(() => { view.viewport.register(reveal); });
  metrics.height -= 600;
  metrics.rowStart += 65;
  show({ tr: { items: [{ ...firstItem, id: "older", seq: 1 }, firstItem] }, drawn: false });
  expect(reveal).toHaveBeenCalledExactlyOnceWith("example", "start");
  layout(scroller().firstElementChild!);
  expect(reveal).toHaveBeenCalledTimes(1);
  show({ tr: { items: [{ ...firstItem, id: "older", seq: 1 }, firstItem] }, rowKey: "drawn again" });
  act(() => view.viewport.settle());
  expect(metrics.top).toBe(435);
  expect(offset()).toBe(30);
});

it("goes to the end when a rewritten history no longer has the row", () => {
  show();
  wheel(-30);
  scroll(370);
  show({ tr: { replaceEpoch: 1 }, drawn: false });
  expect(view.isFollowing()).toBe(true);
  expect(metrics.top).toBe(maxTop());
});

it("keeps the view where it is when only the row goes", () => {
  show();
  wheel(-30);
  scroll(370);
  show({ tr: { items: [{ ...firstItem, id: "next", seq: 12 }] }, drawn: false });
  expect(view.isFollowing()).toBe(false);
  expect(metrics.top).toBe(370);
});

it("keeps the first row drawn after the reader left an empty view", () => {
  show({ drawn: false });
  wheel(-30);
  metrics.top = 370;
  show({ tr: { items: [firstItem] } });
  metrics.rowStart += 310;
  show({ tr: { items: [{ ...firstItem, id: "older", seq: 1 }, firstItem] } });
  expect(offset()).toBe(30);
});

it("leaves a place the reader scrolled to alone on a touch screen, and still keeps one it was asked for", () => {
  media({ reducedMotion: true, touch: true });
  show();
  touch("touchstart", 100);
  touch("touchmove", 140);
  scroll(370);
  metrics.rowStart += 50;
  layout(scroller().firstElementChild!);
  expect(metrics.top).toBe(370);
  act(() => view.landRow(row(), -12));
  metrics.rowStart += 50;
  layout(scroller().firstElementChild!);
  expect(offset()).toBe(12);
});

it("returns to the place it was at, through the layout closing up behind it", () => {
  show();
  wheel(-30);
  scroll(370);
  const origin = view.here();
  act(() => view.landRow(row(), -12));
  metrics.rowStart += 900;
  metrics.height += 900;
  act(() => { expect(view.goBack(origin)).toBe(true); });
  expect(offset()).toBe(30);
  metrics.rowStart -= 900;
  metrics.height -= 900;
  layout(scroller().firstElementChild!);
  expect(offset()).toBe(30);
  show({ drawn: false });
  act(() => { expect(view.goBack(origin)).toBe(false); });
});

describe("a conversation left for another page", () => {
  /** Left with its line 30 under the view's top. */
  const leave = () => {
    sid = "a";
    leaveAt("a", { kind: "row", line: "example", lineOffset: 30, offset: 12, reading: true });
  };
  afterEach(() => {
    act(() => root.unmount());
    sessionStorage.clear();
    root = createRoot(host);
  });

  it("opens where it was once that line is drawn", () => {
    leave();
    show({ tr: { items: [], loading: true }, drawn: false });
    expect(view.away).toBe(true);
    show();
    expect(offset()).toBe(30);
    act(() => vi.advanceTimersByTime(10_000));
    expect(view.isFollowing()).toBe(false);
  });

  it("opens at the end when the line never comes", () => {
    leave();
    show({ drawn: false });
    act(() => vi.advanceTimersByTime(4_000));
    expect(view.isFollowing()).toBe(true);
    expect(metrics.top).toBe(maxTop());
  });

  it("reads back to a line further up than the page kept of the conversation, one page at a time", () => {
    leave();
    const tr = { items: [], authoritative: true };
    show({ tr: { ...tr, authoritative: false }, earlier: { hasMore: true }, drawn: false });
    expect(loadEarlier).not.toHaveBeenCalled();
    show({ tr, earlier: { hasMore: true }, drawn: false });
    expect(loadEarlier).toHaveBeenCalledTimes(1);
    show({ tr, earlier: { hasMore: true, loadingEarlier: true }, drawn: false });
    expect(loadEarlier).toHaveBeenCalledTimes(1);
    show({ tr, earlier: { hasMore: true }, drawn: false });
    expect(loadEarlier).toHaveBeenCalledTimes(2);
    show({ earlier: { hasMore: true, loadingEarlier: true } });
    expect(offset()).toBe(30);
    show({ earlier: { hasMore: true } });
    expect(loadEarlier).toHaveBeenCalledTimes(2);
  });

  it("waits for the first read and for every older page, however slow, before it takes the line for gone", () => {
    leave();
    show({ tr: { items: [], loading: true, firstRead: false }, drawn: false });
    act(() => vi.advanceTimersByTime(30_000));
    const tr = { items: [], authoritative: true };
    for (let page = 0; page < 3; page++) {
      show({ tr, earlier: { hasMore: true }, drawn: false });
      show({ tr, earlier: { hasMore: true, loadingEarlier: true }, drawn: false });
      act(() => vi.advanceTimersByTime(30_000));
    }
    expect(view.away).toBe(true);
    show();
    expect(offset()).toBe(30);
  });

  it("reads back a bounded number of pages, and then goes to the end", () => {
    leave();
    const tr = { items: [], authoritative: true };
    for (let page = 0; page < 2 * SEARCH_PAGES; page++) {
      show({ tr, earlier: { hasMore: true }, drawn: false });
      show({ tr, earlier: { hasMore: true, loadingEarlier: true }, drawn: false });
    }
    expect(loadEarlier).toHaveBeenCalledTimes(SEARCH_PAGES);
    show({ tr, earlier: { hasMore: true }, drawn: false });
    act(() => vi.advanceTimersByTime(4_000));
    expect(view.isFollowing()).toBe(true);
  });

  it("says there is a new message only when one came meanwhile", () => {
    sid = "a";
    show();
    wheel(-30);
    scroll(380);
    const again = (tr?: Partial<Transcript>) => { act(() => root.unmount()); root = createRoot(host); show({ tr }); return view.newSince; };
    expect(again()).toBe(false);
    const came = { items: [firstItem, { ...firstItem, id: "came", seq: 11 }] };
    expect(again(came)).toBe(true);
    expect(again(came)).toBe(true); // still not read
  });

  describe("and a page that is loaded again", () => {
    const gone: Root[] = [];
    /** The browser takes the page away: nothing of it is unmounted, its memory goes, and the next one starts from what is stored. */
    const reload = async (end: () => void) => {
      end();
      gone.push(root);
      host.remove();
      vi.resetModules();
      drawnBy = (await import("./use-chat-scroll")).useChatScroll;
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
    };
    const pagehide = () => void window.dispatchEvent(new Event("pagehide"));
    const hidden = () => {
      vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
      document.dispatchEvent(new Event("visibilitychange"));
    };
    beforeEach(() => { sid = "a"; });
    afterEach(() => {
      act(() => gone.splice(0).forEach((page) => page.unmount()));
      drawnBy = useChatScroll;
    });

    it.each([["reloads", pagehide], ["is discarded in the background", hidden]])("opens at the row that was read when it %s", async (_, end) => {
      show();
      wheel(-30);
      scroll(370);
      expect(offset()).toBe(30);
      await reload(end);
      metrics.top = 0;
      metrics.rowStart = 700; // more of the conversation is above it now
      show({ tr: { items: [], loading: true }, drawn: false });
      expect(view.away).toBe(true);
      show();
      expect(offset()).toBe(30);
      expect(view.newSince).toBe(false);
    });

    it("opens at the end when it was read there, whatever place an earlier page left", async () => {
      leave();
      show();
      act(() => view.toEnd());
      await reload(pagehide);
      show();
      expect(view.isFollowing()).toBe(true);
      expect(metrics.top).toBe(maxTop());
    });

    it("opens at the end when what the tab kept cannot be read", async () => {
      leave();
      const [key] = Object.keys(sessionStorage);
      for (const broken of ["{", "null", "{\"line\":3}"]) {
        sessionStorage.setItem(key!, broken);
        expect(leftAt("a")).toEqual(END);
      }
    });
  });

  it("leaves another one's at its own end: that one never had the line", () => {
    leave();
    sid = "b";
    show();
    expect(view.isFollowing()).toBe(true);
    expect(metrics.top).toBe(maxTop());
    act(() => root.unmount());
    expect(leftAt("a")).toMatchObject({ kind: "row", line: "example" });
    root = createRoot(host);
  });

  it("is come back to where the reader left it, at the end or further up", () => {
    sid = "a";
    show();
    act(() => root.unmount());
    expect(leftAt("a")).toEqual(END);
    root = createRoot(host);
    show();
    wheel(-30);
    scroll(380);
    const was = offset();
    act(() => root.unmount());
    expect(leftAt("a")).toMatchObject({ kind: "row", line: "example", offset: was });
    root = createRoot(host);
    show();
    expect(offset()).toBe(was);
  });

  it("refreshes lineOffset after restoring via part so a later row remount does not jump", () => {
    sid = "a";
    metrics.height = 4000;
    metrics.rowStart = 100;
    // Saved while a 1000 px work group was expanded above out#0 (lineOffset -1750, part out#0 at -620).
    // After reload, work is folded so out#0 starts only 130 px below the row top.
    leaveAt("a", { kind: "row", line: "example", lineOffset: -1750, offset: -620, part: { name: "out#0", offset: -620 }, reading: true });
    show({ partOffset: 130 });
    // out#0 should stand at -620 => rowStart (100) + partOffset (130) - top = -620 => top = 850.
    expect(metrics.top).toBe(850);
    // Remount the row (replaceEpoch bump): refreshed lineOffset (-750) keeps the exact same scroll position.
    show({ partOffset: 130, rowKey: "remount", tr: { replaceEpoch: 1 } });
    expect(view.isFollowing()).toBe(false);
    expect(metrics.top).toBe(850);
  });

  it("skips restoring a saved place when opening directly to a jump target", () => {
    leave();
    show({ skipRestore: true, earlier: { hasMore: true }, tr: { items: [], authoritative: true }, drawn: false });
    expect(view.isFollowing()).toBe(true);
    expect(loadEarlier).not.toHaveBeenCalled();
  });

  it("cancels an unresolved saved place when beginJump starts", () => {
    leave();
    show({ tr: { items: [], loading: true, firstRead: false }, drawn: false });
    act(() => view.beginJump());
    show({ tr: { items: [], authoritative: true, firstRead: true }, earlier: { hasMore: true }, drawn: false });
    expect(loadEarlier).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(10_000));
    expect(view.isFollowing()).toBe(false);
  });

  it("does not discard a saved place while the scroller is unmeasured (clientHeight 0)", () => {
    leave();
    metrics.viewport = 0;
    show({ drawn: false });
    act(() => vi.advanceTimersByTime(10_000));
    expect(view.isFollowing()).toBe(false);
    metrics.viewport = 500;
    show();
    layout(scroller());
    expect(view.isFollowing()).toBe(false);
    expect(offset()).toBe(30);
  });
});

it("keeps a first screen that fits pinned and follows viewport resizing", () => {
  metrics.height = 400;
  show();
  wheel(-30);
  touch("touchstart", 100);
  touch("touchmove", 140);
  key("PageUp");
  expect(view.isFollowing()).toBe(true);
  expect(metrics.top).toBe(0);
  metrics.viewport = 300;
  layout(scroller());
  expect(metrics.top).toBe(100);
});

it("follows genuine touch and keyboard intent while typing and programmatic scroll events preserve the current mode", () => {
  show();
  key("PageUp", host.querySelector("textarea")!);
  scroll(1400);
  expect(view.isFollowing()).toBe(true);
  touch("touchstart", 100);
  touch("touchmove", 109);
  expect(view.away).toBe(true);
  scroll(1410);
  expect(view.away).toBe(true);
  key("PageDown");
  scroll(1450);
  expect(view.isFollowing()).toBe(true);
  key("Home");
  expect(view.away).toBe(true);
});

it("disconnects resize observation and cancels a disclosure hold and glide on unmount", () => {
  show();
  media({});
  const el = scroller();
  act(() => row().querySelector("button")!.click());
  act(() => view.landRow(row(), -12));
  expect(vi.getTimerCount()).toBeGreaterThan(0);
  expect([...observers].some((ro) => ro.targets.has(el))).toBe(true);
  setFollowing.mockClear();

  act(() => root.render(null));
  expect(view.scroller.current).toBeNull();
  expect(observers.size).toBe(0);
  expect(vi.getTimerCount()).toBe(0);
  key("Home");
  expect(setFollowing).not.toHaveBeenCalled();
});

it("pages down inside a historical window and reserves follow mode for explicit return", () => {
  const loadLater = vi.fn(async () => undefined);
  show();
  act(() => view.beginJump());
  const tr = { items: [{ ...firstItem, id: "historical" }], latestItems: [firstItem], hasLater: true, loadLater };
  show({ tr });
  expect(view.newSince).toBe(false);
  scroll(maxTop() - 180);
  wheel(180);
  scroll(maxTop());
  expect(loadLater).toHaveBeenCalledTimes(1);
  expect(view.isFollowing()).toBe(false);
  show({ tr: { ...tr, latestItems: [firstItem, { ...firstItem, id: "live", seq: 11 }] } });
  expect(view.newSince).toBe(true);
  act(() => view.toEnd());
  expect(setFollowing).toHaveBeenLastCalledWith(true);
  expect(view.newSince).toBe(false);
});

it("receives forward intent even when a detached page fits the viewport", () => {
  const loadLater = vi.fn(async () => undefined);
  metrics.height = 400;
  show();
  act(() => view.beginJump());
  show({ tr: { hasLater: true, latestItems: [firstItem], loadLater } });
  key("PageDown");
  expect(loadLater).toHaveBeenCalledTimes(1);
  expect(view.isFollowing()).toBe(false);
});

describe("a message sent from a task's window", () => {
  let sent = 0;
  const land = () => act(() => { void pullOut(`sent-${++sent}`, document.createElement("textarea"), () => {}, false); });
  const readBack = () => { wheel(-300); scroll(200); expect(view.isFollowing()).toBe(false); };

  it("brings Main to its end from further up, at once under reduced motion", () => {
    isMain = true;
    show();
    readBack();
    land();
    expect(view.isFollowing()).toBe(true);
    expect(metrics.top).toBe(maxTop());
  });

  it("glides there over one screen at most, however far up it was", () => {
    isMain = true;
    media({ reducedMotion: false });
    metrics.height = 9000;
    show();
    readBack();
    land();
    expect(view.isFollowing()).toBe(true);
    expect(metrics.top).toBe(maxTop() - metrics.viewport);
    act(() => vi.advanceTimersByTime(500));
    expect(metrics.top).toBe(maxTop());
  });

  it("leaves every other conversation where it is read", () => {
    show();
    readBack();
    land();
    expect(view.isFollowing()).toBe(false);
    expect(metrics.top).toBe(200);
  });
});
