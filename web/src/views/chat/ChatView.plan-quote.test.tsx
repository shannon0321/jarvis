// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";
import { isolateBlock, patched } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const planStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const media = vi.hoisted(() => {
  const state = new Map<string, { matches: boolean; listeners: Set<() => void> }>();
  const entry = (q: string) => {
    let e = state.get(q);
    if (!e) state.set(q, (e = { matches: false, listeners: new Set() }));
    return e;
  };
  const g = globalThis as Record<string, unknown>;
  planStubs.matchMedia = (q: string) => ({
    get matches() {
      return entry(q).matches;
    },
    media: q,
    addEventListener: (_: string, l: () => void) => entry(q).listeners.add(l),
    removeEventListener: (_: string, l: () => void) => entry(q).listeners.delete(l),
  });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  // jsdom has no CSS namespace
  g.CSS ??= { escape: (s: string) => s.replace(/["\\]/g, "\\$&") };
  // The plan is outside the visible scroller in these checks.
  planStubs.IntersectionObserver = class {
    constructor(private readonly callback: (entries: { target: Element; isIntersecting: boolean }[]) => void) {}
    observe(target: Element) {
      if (target.hasAttribute("data-plan-id")) this.callback([{ target, isIntersecting: false }]);
    }
    unobserve() {}
    disconnect() {}
    takeRecords() { return []; }
  };
  return {
    set(q: string, matches: boolean) {
      const e = entry(q);
      e.matches = matches;
      e.listeners.forEach((l) => l());
    },
  };
});
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null }));
const { ChatView } = await import("./ChatView");
const { reset, upsertSession } = await import("../../lib/store");
const { SHORT } = await import("../../lib/viewport");
const quoteScrollStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  quoteScrollStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  quoteScrollStubs.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  g.CSS ??= { escape: (s: string) => s.replace(/["\\]/g, "\\$&") };
});
const { addQuote, setQuotes } = await import("../../lib/drafts");
const { t } = await import("../../i18n");
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../../lib/router", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), useRoute: () => ({ name: "session", mid: "m", sid: "s" }) }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The plan's pill above the composer (#5156): it keeps its place in the dock when "Jump to bottom" comes beside it or
// the phone turns on its side, so a flyout pinned open on it stays; and the pinned flyout's Esc closes it without
// stopping the running turn.
describe("plan", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = planStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => patched(globalThis, "IntersectionObserver", () => {
    (globalThis as unknown as Record<string, unknown>).IntersectionObserver = planStubs.IntersectionObserver;
  }));

  const ts = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

  const todos = [
    { content: "读代码", status: "completed", activeForm: "读代码" },
    { content: "改实现", status: "in_progress", activeForm: "改实现" },
    { content: "补测试", status: "pending", activeForm: "补测试" },
  ];

  const items: Item[] = [
    { id: "u1#0", seq: 1, role: "user", kind: "text", text: "按计划改", ts: ts(5) },
    { id: "tw#0", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "c-tw", facets: { tool: { kind: "plan", name: "checklist", status: "running" } }, ts: ts(4) },
    { id: "tw-r#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "c-tw", facets: { plan: { mode: "replace", entries: todos.map(({ content, status, activeForm }) => ({ title: content, status, active_form: activeForm })) } }, ts: ts(4) },
    { id: "b#0", seq: 4, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "c-b", tool_input: { command: "go test ./..." }, ts: ts(1) },
  ];

  let host: HTMLDivElement;

  let root: Root;

  let fetcher: ReturnType<typeof vi.fn>;

  // the pill loads lazily (PlanCard.tsx): wait for that import too
  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
    await act(async () => { await vi.dynamicImportSettled(); });
    await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  const pill = () => host.querySelector<HTMLButtonElement>("[data-plan-pill]");

  const flyout = () => document.querySelector<HTMLElement>("[data-plan-flyout]");

  const interrupts = () => fetcher.mock.calls.filter(([url]) => String(url).includes("/interrupt"));

  beforeEach(() => {
    localStorage.clear();
    transcript.items = items;
    upsertSession({ machine_id: "m", session_id: "s", title: "改实现", status: "working", state: "working", agent: "claude", cwd: "/work" } as Session);
    fetcher = vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetcher);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    media.set(SHORT, false);
    vi.unstubAllGlobals();
  });

  describe("the plan's pill in the dock (#5156)", () => {
    it("keeps a pinned flyout when Jump to bottom comes beside it and when the phone turns", async () => {
      act(() => root.render(<ChatView mid="m" sid="s" />));
      await flush();
      const before = pill();
      expect(before?.textContent).toBe("第 2 / 3 步");
      await act(async () => before!.click());
      expect(flyout()?.dataset.planFlyout).toBe("pinned");

      // the reader scrolls up: "Jump to bottom" goes beside the pill
      const sc = host.querySelector<HTMLElement>("[data-chat-scroll]")!;
      Object.defineProperty(sc, "scrollHeight", { configurable: true, value: 3000 });
      Object.defineProperty(sc, "clientHeight", { configurable: true, value: 500 });
      await act(async () => sc.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true })));
      await flush();
      expect(host.querySelector("[data-plan-pills] [data-jump-pill]")).not.toBeNull();
      expect(pill()).toBe(before);
      expect(flyout()?.dataset.planFlyout).toBe("pinned");

      // the phone on its side: the pill shares a line with the run's status
      await act(async () => media.set(SHORT, true));
      await flush();
      expect(pill()).toBe(before);
      expect(flyout()?.dataset.planFlyout).toBe("pinned");
    });

    it("pinned, Esc closes the flyout and does not stop the running turn", async () => {
      act(() => root.render(<ChatView mid="m" sid="s" />));
      await flush();
      await act(async () => pill()!.click());
      expect(flyout()).not.toBeNull();
      await act(async () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
      await flush();
      expect(flyout()).toBeNull();
      expect(interrupts()).toHaveLength(0);
      // held down, that same press goes on to nothing
      await act(async () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", repeat: true, bubbles: true, cancelable: true })));
      await flush();
      expect(interrupts()).toHaveLength(0);
      // closed, Esc is the chat's again: it stops the turn
      await act(async () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
      await flush();
      expect(interrupts()).toHaveLength(1);
    });
  });
});

// A quote reply answers something above the newest end (#10346): sending it must not pull an earlier reader away.
// Ordinary sends keep their existing follow-to-end behavior, including a hand-written Markdown blockquote.
describe("quote scroll", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = quoteScrollStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => patched(globalThis, "IntersectionObserver", () => {
    (globalThis as unknown as Record<string, unknown>).IntersectionObserver = quoteScrollStubs.IntersectionObserver;
  }));

  const KEY = "m/s";

  const items: Item[] = [
    { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Earlier question", ts: "2026-01-01T00:00:00Z" },
    { id: "a2#0", seq: 2, role: "assistant", kind: "text", text: "The earlier answer to quote", ts: "2026-01-01T00:01:00Z" },
    { id: "a3#0", seq: 3, role: "assistant", kind: "text", text: "The newest answer", ts: "2026-01-01T00:02:00Z" },
  ];

  let host: HTMLDivElement;

  let root: Root;

  let fetcher: ReturnType<typeof vi.fn>;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
    await act(async () => { await vi.dynamicImportSettled(); });
  };

  const scroller = () => host.querySelector<HTMLElement>("[data-chat-scroll]")!;

  const sendButton = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!;

  async function mountChat() {
    act(() => root.render(<ChatView mid="m" sid="s" />));
    await flush();
    // The mount effect marks the initial transcript for following. Commit one transcript revision, as the live load does,
    // so this test starts from a settled chat rather than sending during that initial landing.
    transcript.items = [...items];
    await act(async () => root.render(<ChatView mid="m" sid="s" />));
    const sc = scroller();
    Object.defineProperty(sc, "scrollHeight", { configurable: true, value: 3000 });
    Object.defineProperty(sc, "clientHeight", { configurable: true, value: 500 });
    sc.scrollTop = 3000;
    await act(async () => sc.dispatchEvent(new Event("scroll", { bubbles: true })));
  }

  async function readEarlier() {
    const sc = scroller();
    sc.scrollTop = 1200;
    await act(async () => sc.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true })));
    expect(host.querySelector("[data-jump-pill]")).not.toBeNull();
  }

  async function send(text: string, quote = false) {
    act(() => {
      const box = host.querySelector("textarea")!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box, text);
      box.dispatchEvent(new Event("input", { bubbles: true }));
      // A real Quote action joins the box after its words are typed; do not use draft replacement, which means Edit.
      if (quote) addQuote(KEY, { text: "The earlier answer to quote" });
    });
    await act(async () => sendButton().click());
    await flush();
    expect(fetcher.mock.calls.some(([url]) => String(url).endsWith("/sessions/m/s/messages"))).toBe(true);
  }

  beforeEach(() => {
    localStorage.clear();
    setQuotes(KEY, []);
    transcript.items = items;
    upsertSession({ machine_id: "m", session_id: "s", title: "Quoted replies", status: "idle", state: "idle", agent: "claude", cwd: "/work" } as Session);
    fetcher = vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetcher);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    setQuotes(KEY, []);
    reset();
    vi.unstubAllGlobals();
  });

  describe("sending while reading an earlier message (#10346)", () => {
    it("keeps the reader's place for a genuine Composer quote reply", async () => {
      await mountChat();
      await readEarlier();
      await send("Answering the earlier point", true);
      expect(scroller().scrollTop).toBe(1200);
    });

    it("still follows a quote reply sent from the bottom", async () => {
      await mountChat();
      await send("Answering from the newest end", true);
      expect(scroller().scrollTop).toBe(3000);
    });

    it("still follows an ordinary send, including hand-written Markdown quotes", async () => {
      await mountChat();
      await readEarlier();
      await send("> A hand-written blockquote\n\nAn ordinary reply");
      expect(scroller().scrollTop).toBe(3000);
    });
  });
});
