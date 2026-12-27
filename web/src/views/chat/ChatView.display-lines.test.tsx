// @vitest-environment jsdom
// Memoizing loadedFrom and displayLines in ChatView keeps streaming frames and scroll-state flips
// from walking the full historical feed on every render of a long Assistant conversation.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { FeedItem } from "../../lib/feed";
import type { Item, Session } from "../../lib/types";
import { createLiveTextSource } from "./live-preview";
import type { Transcript } from "./useTranscript";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  (g.CSS as { escape?: (s: string) => string } | undefined) ?? (g.CSS = {});
  (g.CSS as { escape?: (s: string) => string }).escape ??= (s: string) => s;
});

const chatRenders = vi.hoisted(() => vi.fn());
const transcriptState = vi.hoisted(() => {
  const initial: Transcript = {
    items: [],
    loading: false,
    firstRead: true,
    authoritative: true,
    error: "",
    hasMore: true,
    loadingEarlier: false,
    preview: null,
    streamEnded: false,
    loadEarlier: async () => undefined,
    expandFold: async () => true,
    reload: () => {},
  };
  let current: Transcript = initial;
  const listeners = new Set<() => void>();
  return {
    get: () => current,
    subscribe: (l: () => void) => {
      listeners.add(l);
      return () => { listeners.delete(l); };
    },
    reset(patch: Partial<Transcript> = {}) {
      current = { ...initial, ...patch };
    },
    update(patch: Partial<Transcript>) {
      current = { ...current, ...patch };
      listeners.forEach((l) => l());
    },
    clearListeners() {
      listeners.clear();
    },
  };
});

const feedSpies = vi.hoisted(() => ({
  displayLines: vi.fn(),
  loadedFrom: vi.fn(),
}));
const feedState = vi.hoisted(() => ({
  items: [] as FeedItem[],
  listeners: new Set<() => void>(),
  set(next: FeedItem[]) {
    feedState.items = next;
    feedState.listeners.forEach((l) => l());
  },
}));

vi.mock("./useTranscript", async () => {
  const { useSyncExternalStore } = await import("react");
  return {
    useTranscript: () => {
      chatRenders();
      return useSyncExternalStore(transcriptState.subscribe, transcriptState.get, transcriptState.get);
    },
  };
});
vi.mock("../../lib/panel", async (orig) => ({ ...(await orig<typeof import("../../lib/panel")>()), usePanel: () => null }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
vi.mock("../../lib/feed", async (orig) => {
  const real = await orig<typeof import("../../lib/feed")>();
  const { useSyncExternalStore } = await import("react");
  return {
    ...real,
    loadFeed: async () => {},
    loadToday: async () => {},
    useFeed: <T,>(select: (s: ReturnType<typeof real.getFeedState>) => T): T =>
      useSyncExternalStore(
        (l) => {
          feedState.listeners.add(l);
          return () => feedState.listeners.delete(l);
        },
        () => select({ ...real.getFeedState(), feeds: { main: feedState.items } }),
        () => select({ ...real.getFeedState(), feeds: { main: feedState.items } }),
      ),
    displayLines: (...args: Parameters<typeof real.displayLines>) => {
      feedSpies.displayLines(...args);
      return real.displayLines(...args);
    },
    loadedFrom: (...args: Parameters<typeof real.loadedFrom>) => {
      feedSpies.loadedFrom(...args);
      return real.loadedFrom(...args);
    },
  };
});

const { ChatView } = await import("./ChatView");
const { getState, reset, upsertSession } = await import("../../lib/store");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const oldFeedItem: FeedItem = {
  id: "old-notice",
  conversation: "main",
  at: "2026-11-10T09:00:00Z",
  kind: "notice",
  body: { text: "Older historical notice" },
};
const currentFeedItem: FeedItem = {
  id: "current-notice",
  conversation: "main",
  at: "2026-11-15T10:05:00Z",
  kind: "notice",
  body: { text: "Current page notice" },
};
const baseItems: Item[] = [
  { id: "u1", seq: 100, role: "user", kind: "text", text: "Hello", ts: "2026-11-15T10:00:00Z" },
];

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-11-15T12:00:00Z"));
  localStorage.clear();
  feedSpies.displayLines.mockClear();
  feedSpies.loadedFrom.mockClear();
  transcriptState.reset({ items: baseItems, hasMore: true, preview: null, streamEnded: false });
  feedState.items = [oldFeedItem, currentFeedItem];
  Object.assign(getState(), {
    loaded: true,
    assistant: { machine_id: "m", main: "main", conversations: [] },
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } })));
  upsertSession({ machine_id: "m", session_id: "main", title: "Persona", status: "working", state: "working", assistant: true } as Session);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  transcriptState.clearListeners();
  feedState.listeners.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("ChatView assistant displayLines memoization", () => {
  it("skips displayLines and loadedFrom during streaming and scroll-state re-renders, and recomputes when lines, feed, or hasMore change", async () => {
    await act(async () => {
      root.render(<ChatView mid="m" sid="main" />);
      await vi.advanceTimersByTimeAsync(100);
    });
    expect(host.textContent).toContain("Current page notice");
    expect(host.textContent).not.toContain("Older historical notice");
    expect(feedSpies.displayLines).toHaveBeenCalledTimes(1);
    expect(feedSpies.loadedFrom).toHaveBeenCalledTimes(1);

    feedSpies.displayLines.mockClear();
    feedSpies.loadedFrom.mockClear();

    const preview = createLiveTextSource("Streaming reply step 0");
    await act(async () => transcriptState.update({ preview }));
    chatRenders.mockClear();
    feedSpies.displayLines.mockClear();
    feedSpies.loadedFrom.mockClear();
    for (let i = 1; i <= 10; i++) {
      await act(async () => {
        preview.publish(`Streaming reply step ${i}`);
        await vi.advanceTimersByTimeAsync(100);
      });
      expect(host.textContent).toContain(`Streaming reply step ${i}`);
    }
    expect(chatRenders).not.toHaveBeenCalled();
    expect(feedSpies.displayLines).not.toHaveBeenCalled();
    expect(feedSpies.loadedFrom).not.toHaveBeenCalled();

    // Leaving the bottom flips `away` state (rendering the JumpPill) without recomputing displayLines.
    const scroller = host.querySelector<HTMLDivElement>("[data-chat-scroll]")!;
    Object.defineProperty(scroller, "scrollHeight", { value: 2000, configurable: true });
    Object.defineProperty(scroller, "clientHeight", { value: 500, configurable: true });
    await act(async () => {
      scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -120, bubbles: true }));
    });
    expect(host.querySelector("[data-jump-pill]")).not.toBeNull();
    expect(feedSpies.displayLines).not.toHaveBeenCalled();
    expect(feedSpies.loadedFrom).not.toHaveBeenCalled();

    // Appending a new transcript item updates lines and recomputes displayLines once.
    await act(async () => {
      transcriptState.update({
        preview: null,
        items: [...baseItems, { id: "a1", seq: 101, role: "assistant", kind: "text", text: "Final reply", ts: "2026-11-15T10:02:00Z" }],
      });
      await vi.advanceTimersByTimeAsync(100);
    });
    expect(host.textContent).toContain("Final reply");
    expect(feedSpies.displayLines).toHaveBeenCalledTimes(1);

    // Pushing a new feed item recomputes displayLines and renders the new card.
    feedSpies.displayLines.mockClear();
    const newerNotice: FeedItem = { id: "newer-notice", conversation: "main", at: "2026-11-15T10:10:00Z", kind: "notice", body: { text: "Fresh live notice" } };
    await act(async () => {
      feedState.set([oldFeedItem, currentFeedItem, newerNotice]);
    });
    expect(host.textContent).toContain("Fresh live notice");
    expect(feedSpies.displayLines).toHaveBeenCalledTimes(1);

    // Exhausting history (hasMore -> false) drops loadedFrom gating and reveals older feed items.
    feedSpies.displayLines.mockClear();
    await act(async () => {
      transcriptState.update({ hasMore: false });
    });
    expect(host.textContent).toContain("Older historical notice");
    expect(feedSpies.displayLines).toHaveBeenCalledTimes(1);
  });
});

it.each([["m", true], ["other", false]] as const)("projects an exact message link on %s with Main identity %s", async (mid, isMain) => {
  Object.assign(getState(), { assistant: { machine_id: "other", main_machine_id: "m", main: "main", conversations: [] } });
  upsertSession({ machine_id: mid, session_id: "main", title: "Conversation", status: "working", state: "working", assistant: isMain } as Session);
  transcriptState.reset({ items: [{
    ...baseItems[0], source: { kind: "supervision", origin: { kind: "supervision", transport: "relay", visibility: "internal", notify: "silent" } },
  }] });
  await act(async () => {
    root.render(<ChatView mid={mid} sid="main" inPage landAt="u1" />);
    await vi.advanceTimersByTimeAsync(100);
  });
  if (isMain) {
    await act(() => vi.dynamicImportSettled());
    expect(host.querySelector("[data-supervision]")).toBeNull();
    // the report's own line says it is at work: no second line, and no message of yours being sent
    expect(host.querySelector("[data-supervision-report] [data-work-group='live']")).not.toBeNull();
    expect(host.querySelectorAll("[data-work-group]")).toHaveLength(1);
    expect(host.textContent).not.toContain(t("chat-segmentview.sending"));
    expect(host.textContent).toContain("Current page notice");
  } else {
    expect(host.querySelector('[data-supervision="running"]')).not.toBeNull();
  }
});

it("keeps each turn update above the reply through streaming, late feed delivery and history replay", async () => {
  const work: Item[] = [
    { ...baseItems[0], source: { kind: "scheduled_task", title: "Review" } },
    { id: "read", seq: 101, role: "assistant", kind: "tool_use", tool_use_id: "read", tool_name: "Read", tool_input: { file_path: "guide.md" } },
    { id: "result", seq: 102, role: "user", kind: "tool_result", tool_use_id: "read", text: "Draft" },
  ];
  const reply: Item = { id: "reply", seq: 103, role: "assistant", kind: "text", text: "Final reply", ts: "2026-11-15T10:03:00Z" };
  const at = "2026-11-15T10:05:00Z";
  const event = (kind: FeedItem["kind"], body: FeedItem["body"], id = String(kind)): FeedItem =>
    ({ id, kind, conversation: "main", at, after_seq: 104, body });
  const page = event("memory", { action: "updated", title: "Page title", page: "qa:page", summary: "Revised summary" });
  const records = [
    page, event("rule", { rule: "One rule", action: "added" }), event("brief", { title: "Morning briefing" }),
    event("notice", { text: "Sync report" }, "instruction-conflict-first"),
    event("notice", { text: "Sync report" }, "instruction-conflict-second"),
    event("answered", { by: "assistant", answer: "Agent answer" }), event("routed", { from: "assistant", text: "Sent echo" }),
    ...(["report", "review", "receipt"] as const).map((kind) => event(kind, { text: "Follow-up echo" })),
    { ...event("plan", { plan: { id: "p", conversation: "main", tasks: [{ title: "Check", todo_id: "t" }], state: "started" } }), ref: "p" },
    { ...event("task", {}), ref: "t" },
  ];
  feedState.items = [page];
  transcriptState.reset({ items: work, preview: createLiveTextSource(reply.text!) });
  await act(async () => root.render(<ChatView mid="m" sid="main" />));
  await act(() => vi.dynamicImportSettled());
  const order = () => [...host.querySelectorAll("[data-work-group], [data-testid=memory-line], [data-testid=rule-line], [data-testid=brief-card], [data-answer], [data-testid=feed-notice]")]
    .map((el) => el.getAttribute("data-testid") ?? (el.hasAttribute("data-answer") ? "answer" : "work"));
  expect(order()).toEqual(["work", "memory-line", "answer"]);
  await act(async () => transcriptState.update({ items: [...work, reply], preview: null }));
  for (const copy of [[...records, page], [...records].reverse()]) {
    await act(async () => feedState.set(copy));
    await act(() => vi.dynamicImportSettled());
    expect(order()).toEqual(["work", "brief-card", "memory-line", "rule-line", "answer"]);
    expect(host.textContent).not.toMatch(/Sync report|Sent echo|Agent answer|Follow-up echo/);
    expect(host.textContent?.match(/Final reply/g)).toHaveLength(1);
  }
});
