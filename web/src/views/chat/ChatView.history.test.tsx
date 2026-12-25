// @vitest-environment jsdom
import { createLiveTextSource } from "./live-preview";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";
import { END, leaveAt } from "./chat-scroll-place";
import type { NavRail } from "./NavRail";
import { applyCompleteSessions, reset } from "../../lib/store";
import { isolateBlock, patched } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const fillStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const contentResize = vi.hoisted(() => new WeakMap<Element, () => void>());
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: q.includes("pointer: fine"), addEventListener() {}, removeEventListener() {} });
  fillStubs.ResizeObserver = class {
    constructor(private callback: ResizeObserverCallback) {}
    observe(target: Element) {
      if (target.hasAttribute("data-chat-content")) contentResize.set(target, () => this.callback([], this));
    }
    unobserve(target: Element) { contentResize.delete(target); }
    disconnect() {}
  };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const transcript = vi.hoisted(() => ({
  items: [] as Item[],
  loading: false,
  error: "",
  hasMore: true,
  loadingEarlier: false,
  earlierPage: undefined as symbol | undefined,
  preview: null as ReturnType<typeof createLiveTextSource> | null,
  loadEarlier: (() => Promise.resolve(undefined)) as () => Promise<symbol | undefined>,
}));
const rail = vi.hoisted(() => ({ props: null as React.ComponentProps<typeof NavRail> | null }));
const { ChatView } = await import("./ChatView");
const historyRewriteStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: q.includes("pointer: fine"), addEventListener() {}, removeEventListener() {} });
  historyRewriteStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const transcriptHistoryRewrite = vi.hoisted(() => ({
  items: [] as Item[],
  history: "" as string | undefined,
  replaceEpoch: 0,
  loading: false,
  error: "",
  hasMore: true,
  loadingEarlier: false,
  earlierPage: undefined as symbol | undefined,
  preview: null,
  loadEarlier: (() => Promise.resolve(undefined)) as () => Promise<symbol | undefined>,
}));
vi.mock("./Composer", async (importOriginal) => ({ ...await importOriginal<typeof import("./Composer")>(), Composer: () => null }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
vi.mock("./useTranscript", () => swapped.mock("./useTranscript", {}, ["useTranscript"]));
vi.mock("./NavRail", async (importOriginal) => swapped.mock("./NavRail", await importOriginal<object>(), ["NavRail"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Older pages load when the reader reaches the top. A first page shorter than the view never scrolls, so that top was
// never reached and the chat stayed at its newest page: the main conversation's newest rounds are often two folded
// background rounds, a couple of lines. Older pages now load until the view is full.
describe("fill", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcript }))());
  });

  beforeAll(async () => {
    swapped.current.set("./NavRail", await (async (importOriginal) => ({
      ...await importOriginal<typeof import("./NavRail")>(),
      NavRail: (props: React.ComponentProps<typeof NavRail>) => { rail.props = props; return null; },
    }))(<T,>() => vi.importActual<T>("./NavRail")));
  });

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver = fillStubs.ResizeObserver;
  }));

  let host: HTMLDivElement;

  let root: Root;

  let size = { scrollHeight: 0, clientHeight: 0 };

  beforeEach(() => {
    vi.useFakeTimers();
    rail.props = null;
    localStorage.clear();
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("{}", { status: 200 }))));
    vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => size.scrollHeight);
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => size.clientHeight);
    // as a browser clamps it: a view with nothing to scroll stays at 0
    let top = 0;
    vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => top);
    vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((v: number) => { top = Math.max(0, Math.min(v, size.scrollHeight - size.clientHeight)); });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.restoreAllMocks();
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const row = { machine_id: "mac", session_id: "s1", title: "s1", cwd: "/code", status: "idle", state: "idle" } as Session;

  const background: Item[] = [
    { id: "u1#0", seq: 10, ts: "2026-11-11T08:00:00Z", role: "user", kind: "text", text: "a report from another conversation" },
    { id: "a1#0", seq: 11, ts: "2026-11-11T08:00:30Z", role: "assistant", kind: "text", text: "noted" },
  ];

  async function open(view: { scrollHeight: number; clientHeight: number }, hasMore = true) {
    size = view;
    const loadEarlier = vi.fn(() => Promise.resolve(undefined));
    Object.assign(transcript, { items: [], hasMore: false, loading: true, loadingEarlier: false, earlierPage: undefined, preview: null, loadEarlier });
    act(() => applyCompleteSessions([row]));
    act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
    // the hub's first page comes in
    Object.assign(transcript, { items: background, hasMore, loading: false });
    act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
    for (let i = 0; i < 3; i++) await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    return loadEarlier;
  }

  describe("ChatView opened at one message", () => {
    const render = (patch: Partial<typeof transcript>) => {
      Object.assign(transcript, patch);
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage landAt="a1#0" />));
    };
    const outOfSight = () => host.querySelector("[data-chat-content]")!.classList.contains("invisible");
    const pass = async (ms: number) => {
      await act(async () => { await vi.dynamicImportSettled(); });
      await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    };
    beforeEach(() => {
      size = { scrollHeight: 6_000, clientHeight: 800 };
      HTMLElement.prototype.scrollIntoView = vi.fn();
      act(() => applyCompleteSessions([row]));
      render({ items: [], error: "", hasMore: false, loading: true, loadingEarlier: false, earlierPage: undefined, preview: null });
    });

    afterEach(() => {
      act(() => root.unmount());
      leaveAt("s1", END);
    });

    it("comes into view where the message stands and is lit, never at its end first", async () => {
      expect(outOfSight()).toBe(true);
      render({ items: background, loading: false });
      expect(outOfSight()).toBe(true);
      await pass(300);
      expect(outOfSight()).toBe(false);
      const lit = host.querySelector<HTMLElement>("[data-search-hit]");
      expect(lit?.dataset.items).toBe("a1#0");
      expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledOnce();
      await pass(3_000);
      expect(host.querySelector("[data-search-hit]")).toBeNull();
    });

    it("shows why it cannot be read, and still goes there once a retry has it", async () => {
      render({ error: "The computer is offline", loading: false });
      await pass(300);
      expect(outOfSight()).toBe(false);
      expect(host.textContent).toContain("The computer is offline");
      render({ error: "", items: background });
      await pass(300);
      expect(host.querySelector<HTMLElement>("[data-search-hit]")?.dataset.items).toBe("a1#0");
    });

    it("shows as far as it is after two seconds in any case", async () => {
      await pass(1_900);
      expect(outOfSight()).toBe(true);
      await pass(200);
      expect(outOfSight()).toBe(false);
    });
  });

  describe("ChatView older pages", () => {
    it("requests exactly one page on upward input on a short first screen", async () => {
      const loadEarlier = await open({ scrollHeight: 400, clientHeight: 800 });
      expect(loadEarlier).not.toHaveBeenCalled();
      const scroller = host.querySelector("[data-chat-scroll]")!;
      act(() => scroller.dispatchEvent(new Event("scroll")));
      expect(loadEarlier).not.toHaveBeenCalled();
      act(() => scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true })));
      expect(loadEarlier).toHaveBeenCalledOnce();
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
      act(() => scroller.dispatchEvent(new Event("scroll")));
      expect(loadEarlier).toHaveBeenCalledOnce();
    });

    it("waits for the reader to scroll up when the page fills the view", async () => {
      const loadEarlier = await open({ scrollHeight: 6000, clientHeight: 800 });
      expect(loadEarlier).not.toHaveBeenCalled();
    });

    it("asks for nothing once the history is complete", async () => {
      const loadEarlier = await open({ scrollHeight: 400, clientHeight: 800 }, false);
      expect(loadEarlier).not.toHaveBeenCalled();
    });

    it("follows actual content growth after streaming rather than measuring each text update", async () => {
      await open({ scrollHeight: 6_000, clientHeight: 800 }, false);
      const scroller = host.querySelector<HTMLElement>("[data-chat-scroll]")!;
      const content = host.querySelector<HTMLElement>("[data-chat-content]")!;
      expect(scroller.scrollTop).toBe(5_200);
      size.scrollHeight = 6_150;
      transcript.preview = createLiveTextSource("A live reply");
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
      expect(scroller.scrollTop).toBe(5_200);
      act(contentResize.get(content)!);
      expect(scroller.scrollTop).toBe(5_350);
    });

    it("anchors a prepended page when the rail joins a read started elsewhere", async () => {
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => new Response(JSON.stringify(
        String(input).includes("user_inputs=1") ? { total: 3, history: "", inputs: [
          { id: "distant#0", seq: 1 }, { id: "intermediate#0", seq: 5 }, { id: "u1#0", seq: 10 },
        ] } : {},
      ), { headers: { "Content-Type": "application/json" } })));
      await open({ scrollHeight: 6_000, clientHeight: 800 });
      // Advancing the viewport timers does not wait for the lazy rail module.
      await act(async () => { await vi.dynamicImportSettled(); });
      expect(rail.props?.ticks.map((tick) => tick.id)).toContain("seg:distant#0");
      const scroller = host.querySelector<HTMLElement>("[data-chat-scroll]")!;
      let readAt = 3_200; // where the row being read starts in the content
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        return new DOMRect(0, this === scroller ? 0 : readAt - scroller.scrollTop, 800, 100);
      });
      act(() => { scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true })); });
      scroller.scrollTop = 3_200;
      act(() => { scroller.dispatchEvent(new Event("scroll")); });
      let release!: (page: symbol) => void;
      const pending = new Promise<symbol>((resolve) => { release = resolve; });
      const loadEarlier = vi.fn(() => pending);
      // The underlying read started outside the scroll loader, so it did not take an anchor.
      Object.assign(transcript, { loadEarlier, loadingEarlier: true });
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
      act(() => { void rail.props!.onJump("seg:distant#0"); });
      expect(loadEarlier).toHaveBeenCalledOnce();
      expect(scroller.scrollTop).toBe(3_200);

      // New text below the reading position must neither consume the anchor nor count as a prepend.
      size.scrollHeight = 6_150;
      transcript.preview = createLiveTextSource("A live reply");
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
      act(contentResize.get(host.querySelector("[data-chat-content]")!)!);
      expect(scroller.scrollTop).toBe(3_200);
      scroller.scrollTop = 3_250;
      act(() => scroller.dispatchEvent(new Event("scroll")));

      // Complete the HTTP read in a separate commit while React still shows the old rows.
      const page = Symbol();
      await act(async () => { release(page); });
      expect(scroller.scrollTop).toBe(3_250);
      await act(async () => { await vi.advanceTimersByTimeAsync(16); });

      // A live render can still arrive between HTTP completion and the older rows' layout commit.
      size.scrollHeight = 6_300;
      act(() => transcript.preview!.publish("A live reply that has grown"));
      act(contentResize.get(host.querySelector("[data-chat-content]")!)!);
      expect(scroller.scrollTop).toBe(3_250);

      // Only the intermediate page has arrived. Its prepended height must be offset before
      // navigation is allowed to jump to the (still absent) selected input.
      size.scrollHeight = 6_850;
      readAt += 550;
      Object.assign(transcript, {
        items: [{ ...background[0], id: "intermediate#0", seq: 5 }, ...background],
        hasMore: false,
        earlierPage: page,
        loadingEarlier: false,
      });
      act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
      expect(scroller.scrollTop).toBe(3_800);
    });
  });
});

// When a transcript's history token changes (e.g. compaction or rewind) and the replacement page
// shrinks to the latest turns, ChatView must not leave scrollTop clamped below 300px or trigger
// cascading loadEarlierNearTop() calls that pull the viewport to the start of the conversation.
describe("history rewrite", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcriptHistoryRewrite }))());
  });

  beforeAll(async () => {
    swapped.current.set("./NavRail", await (async (importOriginal) => ({
      ...await importOriginal<typeof import("./NavRail")>(),
      NavRail: () => null,
    }))(<T,>() => vi.importActual<T>("./NavRail")));
  });

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver = historyRewriteStubs.ResizeObserver;
  }));

  let host: HTMLDivElement;

  let root: Root;

  let size = { scrollHeight: 0, clientHeight: 0 };

  let top = 0;

  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    leaveAt("s1", END); // each test opens it anew, not where the one before left it
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("{}", { status: 200 }))));
    vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => size.scrollHeight);
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => size.clientHeight);
    top = 0;
    vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => top);
    vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((v: number) => {
      top = Math.max(0, Math.min(v, Math.max(0, size.scrollHeight - size.clientHeight)));
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.restoreAllMocks();
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const row = { machine_id: "mac", session_id: "s1", title: "s1", cwd: "/code", status: "idle", state: "idle" } as Session;

  const olderItems: Item[] = [
    { id: "u1#0", seq: 1, ts: "2026-11-21T08:00:00Z", role: "user", kind: "text", text: "first turn" },
    { id: "a1#0", seq: 2, ts: "2026-11-21T08:00:10Z", role: "assistant", kind: "text", text: "first reply" },
    { id: "u2#0", seq: 10, ts: "2026-11-21T08:01:00Z", role: "user", kind: "text", text: "older turn" },
    { id: "a2#0", seq: 11, ts: "2026-11-21T08:01:10Z", role: "assistant", kind: "text", text: "older reply" },
    { id: "u3#0", seq: 20, ts: "2026-11-21T08:02:00Z", role: "user", kind: "text", text: "latest turn" },
    { id: "a3#0", seq: 21, ts: "2026-11-21T08:02:10Z", role: "assistant", kind: "text", text: "latest reply" },
  ];

  const latestOnly: Item[] = olderItems.slice(4);

  async function openHistory() {
    size = { scrollHeight: 6000, clientHeight: 800 };
    const loadEarlier = vi.fn(() => Promise.resolve(undefined));
    Object.assign(transcriptHistoryRewrite, { items: olderItems, history: "original", replaceEpoch: 0, loadEarlier });
    act(() => applyCompleteSessions([row]));
    await act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
    await act(async () => { await vi.dynamicImportSettled(); });
    return { loadEarlier, scroller: host.querySelector<HTMLElement>("[data-chat-scroll]")! };
  }

  async function rewrite(epoch = 1) {
    Object.assign(transcriptHistoryRewrite, { items: [...latestOnly], history: `rewrite-${epoch}`, replaceEpoch: epoch });
    await act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
  }

  describe("ChatView history rewrite scroll preservation", () => {
    it("settles at the bottom without triggering loadEarlier when a history rewrite drops the old anchor", async () => {
      const { loadEarlier, scroller } = await openHistory();
      expect(scroller.scrollTop).toBe(5200);
      expect(loadEarlier).not.toHaveBeenCalled();

      // User scrolls up slightly while reading an older turn (leaving the bottom).
      act(() => {
        scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true }));
      });
      scroller.scrollTop = 4500;
      act(() => scroller.dispatchEvent(new Event("scroll")));
      expect(loadEarlier).not.toHaveBeenCalled();

      // History token changes and transcript shrinks to the latest 2 turns; browser clamps scrollTop to 200 (< 300).
      size = { scrollHeight: 1000, clientHeight: 800 };
      top = 200;
      await rewrite();
      await act(async () => { await vi.advanceTimersByTimeAsync(100); });

      // Must settle at the bottom (200 = scrollHeight - clientHeight) and NOT trigger loadEarlierNearTop().
      expect(scroller.scrollTop).toBe(200);
      expect(loadEarlier).not.toHaveBeenCalled();

      // Once the user explicitly scrolls up near the top, loadEarlier works normally again.
      act(() => {
        scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true }));
      });
      scroller.scrollTop = 50;
      act(() => scroller.dispatchEvent(new Event("scroll")));
      expect(loadEarlier).toHaveBeenCalledOnce();
    });

    it("restores the visible message anchor on history rewrite without firing loadEarlierNearTop", async () => {
      const { loadEarlier, scroller } = await openHistory();

      // Mock geometry so the latest user line (u3#0) is the first visible line at offset 40px below scroller top.
      const scrollerRect = { top: 100, bottom: 900, left: 0, right: 800, width: 800, height: 800, x: 0, y: 100, toJSON() {} };
      vi.spyOn(scroller, "getBoundingClientRect").mockReturnValue(scrollerRect as DOMRect);
      const findTargetLine = () => [...scroller.querySelectorAll<HTMLElement>("[data-line]")].find((el) => el.dataset.line?.includes("u3#0"));
      const targetBefore = findTargetLine();
      expect(targetBefore).toBeTruthy();
      const targetLineId = targetBefore!.dataset.line!;
      for (const el of scroller.querySelectorAll<HTMLElement>("[data-line]")) {
        const child = el.firstElementChild as HTMLElement | null;
        if (!child) continue;
        const isTarget = el.dataset.line === targetLineId;
        const y = isTarget ? 140 : -500;
        vi.spyOn(child, "getBoundingClientRect").mockReturnValue({
          top: y, bottom: y + 120, left: 0, right: 800, width: 800, height: 120, x: 0, y, toJSON() {},
        } as DOMRect);
      }

      act(() => {
        scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true }));
      });
      scroller.scrollTop = 4800;
      act(() => scroller.dispatchEvent(new Event("scroll")));

      // Rewrite replaces items with latestOnly (targetLineId is still present!), shrinking scrollHeight.
      size = { scrollHeight: 1600, clientHeight: 800 };
      top = 150; // browser-clamped < 300
      await rewrite();
      const u3 = findTargetLine()?.firstElementChild as HTMLElement | null;
      expect(u3).toBeTruthy();
      expect(loadEarlier).not.toHaveBeenCalled();

      // A second rewrite moves u3 down by 100px from the 40px under the view's top where it was read, near the top.
      let readAt = 140 + 180; // where the row starts in the content, under the scroller's own top
      vi.spyOn(u3!, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, readAt - scroller.scrollTop, 800, 120));
      scroller.scrollTop = 180;
      act(() => scroller.dispatchEvent(new Event("scroll")));
      expect(loadEarlier).not.toHaveBeenCalled();
      readAt += 100;
      await rewrite(2);
      await act(async () => { await vi.advanceTimersByTimeAsync(100); });

      // scrollTop followed the row, 180 -> 280, and loadEarlier did NOT fire even though 280 < 300.
      expect(scroller.scrollTop).toBe(280);
      expect(loadEarlier).not.toHaveBeenCalled();
    });

    it("does not trigger cascading loadEarlier when a short rewritten page lands while following the bottom", async () => {
      const { loadEarlier } = await openHistory();
      expect(loadEarlier).not.toHaveBeenCalled();

      // History rewrites to a short page (scrollHeight < clientHeight, so scrollTop clamps to 0 < 300).
      size = { scrollHeight: 400, clientHeight: 800 };
      top = 0;
      await rewrite();
      await act(async () => { await vi.advanceTimersByTimeAsync(100); });

      expect(loadEarlier).not.toHaveBeenCalled();
    });
  });
});
