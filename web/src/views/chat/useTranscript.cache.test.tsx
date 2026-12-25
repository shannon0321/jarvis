// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearFeedCache, FEED_CACHE_MAX_BYTES, feedCacheScope, readFeedCache, readMemoryPage, writeFeedCache, type FeedCache } from "../../lib/feed-cache";
import { getState, markConversationDeleted, type listenSession, type ItemsEvent } from "../../lib/store";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { decodedPage } from "../../lib/item-upserts";
import type { Item, ItemsPage } from "../../lib/types";
import { FEED_CACHE_SAVE_MS } from "./transcript-cache";
import { useTranscript, type Transcript } from "./useTranscript";

interface Pending {
  path: string;
  resolve: (page: ItemsPage) => void;
  reject: (reason: Error) => void;
}
const calls: Pending[] = [];
type Listener = Parameters<typeof listenSession>[2];
let listener: Listener | undefined;
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: (path: string) => new Promise((resolve, reject) => calls.push({ path, resolve, reject })),
}));
vi.mock("../../lib/store", async (original) => ({
  ...(await original<typeof import("../../lib/store")>()),
  listenSession: (_mid: string, _sid: string, next: Listener) => {
    listener = next;
    return () => { listener = undefined; };
  },
  send: () => {},
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root;
let shown: Transcript;
let renders: Transcript[];
let scope: string;
const item = (id: string, seq: number, text = id, role: Item["role"] = "assistant"): Item => ({ id, seq, role, kind: "text", text });
const saved = (patch: Partial<FeedCache> = {}): FeedCache => ({
  machineID: "m", sessionID: "main", items: [item("question", 10, "Question", "user"), item("answer", 11, "Cached answer")], hasMore: true, history: "v1", ...patch,
});
function Probe({ sid = "main", main = true, manager = "" }: { sid?: string; main?: boolean; manager?: string }) {
  shown = useTranscript("m", sid, { cache: main ? { scope, manager } : undefined });
  renders.push(shown);
  return <div>{shown.items.map((row) => row.text).join("|")}</div>;
}
const render = (props: Parameters<typeof Probe>[0] = {}) => act(() => root.render(<Probe {...props} />));
const answer = (page: ItemsPage, index = 0) => act(async () => calls.splice(index, 1)[0].resolve(page));
const fail = () => act(async () => calls.shift()!.reject(new Error("offline")));
const push = (page: Partial<ItemsEvent>) => act(() => listener!.items!(page as ItemsEvent));
const ids = () => shown.items.map((row) => row.id);

beforeEach(() => {
  resetManagerChoice();
  Object.assign(getState(), { assistant: null });
  localStorage.clear();
  clearFeedCache();
  localStorage.setItem("persona.token", "test-credential");
  scope = feedCacheScope()!;
  calls.length = 0;
  renders = [];
  root = createRoot(document.createElement("div"));
});
afterEach(() => {
  act(() => root.unmount());
  localStorage.clear();
  Object.assign(getState(), { assistant: null });
  resetManagerChoice();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("main conversation first-screen cache", () => {
  it("renders cached items immediately and reports the first read only when the hub answers", async () => {
    writeFeedCache(scope, saved());
    render();
    expect(renders[0]).toMatchObject({ items: saved().items, loading: false, firstRead: false, hasMore: true });
    expect(calls).toHaveLength(1);
    expect(shown.firstRead).toBe(false);
    await answer({ items: [item("question", 10, "Question", "user"), item("answer", 11, "Cached answer")], history: "v1" });
    expect(shown.firstRead).toBe(true);
  });

  it("isolates rows, live text and receipts from the first render of a different session", async () => {
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    act(() => listener!.delta!("Still working."));
    act(() => listener!.rollover!({
      type: "session_rollover", machine_id: "m", from_session_id: "before", to_session_id: "main",
      rollover_id: "r", at: "2026-01-01T00:00:00Z",
    }));
    expect(shown.preview?.getSnapshot()).toBe("Still working.");
    expect(shown.rollover?.rollover_id).toBe("r");
    renders.length = 0;
    render({ sid: "other" });
    expect(renders.length).toBeGreaterThan(0);
    for (const snapshot of renders) {
      expect(snapshot).toMatchObject({ items: [], history: "", firstRead: false, preview: null, loading: true });
      expect(snapshot.rollover).toBeUndefined();
      expect(snapshot.previewInput).toBeUndefined();
    }
  });

  it("keeps cached content and storage after failure and while retrying", async () => {
    writeFeedCache(scope, saved());
    render();
    const before = readFeedCache(scope);
    await fail();
    expect(shown.error).toContain("offline");
    expect(shown.items[1].text).toBe("Cached answer");
    expect(readFeedCache(scope)).toEqual(before);
    act(() => shown.reload());
    expect(shown.loading).toBe(false);
    expect(shown.items[1].text).toBe("Cached answer");
    await answer({ items: [item("answer", 11, "Updated answer")], history: "v1", has_more: true });
    expect(shown.error).toBe("");
    expect(shown.items[1].text).toBe("Updated answer");
  });

  it("merges by id and keeps a newer push over an older HTTP answer", async () => {
    writeFeedCache(scope, saved());
    render();
    push({ items: [item("answer", 11, "Pushed answer"), item("live", 12)], history: "v1", to_seq: 12 });
    await answer({ items: [item("question", 10, "Updated question", "user"), item("answer", 11, "HTTP answer")], history: "v1", has_more: true, to_seq: 11 });
    expect(ids()).toEqual(["question", "answer", "live"]);
    expect(shown.items[0].text).toBe("Updated question");
    expect(shown.items[1].text).toBe("Pushed answer");
    expect(readFeedCache(scope)?.items.map((row) => row.text)).toEqual(["Updated question", "Pushed answer", "live"]);
  });

  it.each([
    { items: [item("rewritten", 1)], history: "v2", has_more: false },
    { items: [], history: "v1", has_more: false },
  ])("replaces stale cached history with an authoritative page: %j", async (page) => {
    writeFeedCache(scope, saved());
    render();
    await answer(page);
    expect(shown.items).toEqual(page.items);
    expect(readFeedCache(scope)?.items).toEqual(page.items);
  });

  it("does not persist older pages or expanded folds", async () => {
    vi.useFakeTimers();
    const fold: Item = { id: "fold", seq: 11, role: "assistant", kind: "fold", fold: { through_seq: 15, items: 4, tools: 4, thoughts: 0 } };
    render();
    await answer({ items: [item("question", 10, "Question", "user"), fold, item("answer", 16)], has_more: true, history: "v1" });
    const before = readFeedCache(scope);
    act(() => { void shown.loadEarlier(); });
    await answer({ items: [item("older", 1, "Older question", "user")], has_more: false });
    act(() => { void shown.expandFold(fold); });
    await answer({ items: [{ ...item("tool", 15), kind: "tool_use", tool_name: "Read" }] });
    expect(ids()).toEqual(["older", "question", "tool", "answer"]);
    expect(readFeedCache(scope)).toEqual(before);
    push({ items: [item("later", 17)], history: "v1", to_seq: 17 });
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS); });
    expect(readFeedCache(scope)?.items.map((row) => row.id)).toEqual(["question", "fold", "answer", "later"]);
  });

  it("preserves fetched history, exhausted pagination and a manually expanded fold on a newest-page replay", async () => {
    vi.useFakeTimers();
    writeFeedCache(scope, saved());
    render();
    await answer({ items: saved().items, history: "v1", has_more: true, to_seq: 11 });
    act(() => { void shown.loadEarlier(); });
    await answer({ items: [item("old", 1, "Old turn", "user")], history: "v1", has_more: false });
    const fold: Item = { id: "fold", seq: 15, role: "assistant", kind: "fold", fold: { through_seq: 16, items: 1, tools: 1, thoughts: 0 } };
    const newest = [item("u2", 12, "Next", "user"), item("a2", 13), item("u3", 14, "Last", "user"), fold, item("a3", 17)];
    push({ items: newest, history: "v1", from_seq: 11, to_seq: 17 });
    act(() => { void shown.expandFold(fold); });
    await answer({ items: [{ ...item("tool", 16), kind: "tool_use", tool_name: "Read" }] });
    push({ items: newest, history: "v1", has_more: true, to_seq: 17 });
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS); });
    expect(ids()).toEqual(["old", "question", "answer", "u2", "a2", "u3", "tool", "a3"]);
    expect(shown.hasMore).toBe(false);
    expect(readFeedCache(scope)?.items.map(i => i.id)).toContain("fold");
  });

  it("repairs only the hidden range in older history when a canonical update revises it", async () => {
    vi.useFakeTimers();
    const state = getState();
    const features = state.features;
    state.features = ["folded_work_range_v1"];
    try {
      const fold: Item = { id: "fold:t2#0", seq: 2, role: "assistant", kind: "fold",
        fold: { through_seq: 4, through_id: "r4#0", items: 3, tools: 1, thoughts: 0,
          activity: { read_files: 0, edited_files: 1 } } };
      render();
      await answer({ items: saved().items, history: "v1", has_more: true, to_seq: 11 });
      act(() => { void shown.loadEarlier(); });
      await answer({ items: [item("old", 1, "Old turn", "user"), fold], history: "v1", has_more: false });
      const revision: Item = { id: "r4#0", seq: 4, role: "user", kind: "tool_result", tool_use_id: "edit", is_error: true };
      push({ items: [revision], history: "v1", from_seq: 11, to_seq: 11, item_cursor: "v1:1" });
      expect(ids()).toEqual(["old", fold.id, "question", "answer"]);
      expect(calls).toHaveLength(1);
      const request = new URL(calls[0].path, "https://example.com");
      expect(request.pathname).toBe("/sessions/m/main/items");
      expect(Object.fromEntries(request.searchParams)).toEqual({
        fold_work: "1", from_seq: "2", through_seq: "4", from_id: "t2#0", through_id: "r4#0", lazy_images: "1",
      });
      const corrected: Item = { ...fold, fold: { ...fold.fold!, activity: { read_files: 0, edited_files: 0 } } };
      await answer({ items: [corrected], history: "v1", folded_range: true, to_seq: 4 });
      expect(shown.items[1]).toEqual(corrected);
      push({ items: [revision], history: "v1", from_seq: 11, to_seq: 11, item_cursor: "v1:1" });
      expect(calls).toHaveLength(0);
      act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS); });
      expect(readFeedCache(scope)?.items).toEqual(saved().items);
    } finally {
      state.features = features;
    }
  });

  it("does not hydrate or write a non-main conversation", async () => {
    writeFeedCache(scope, saved());
    const before = readFeedCache(scope);
    render({ main: false });
    expect(shown.items).toEqual([]);
    expect(shown.loading).toBe(true);
    await answer({ items: [item("other", 1)] });
    expect(readFeedCache(scope)).toEqual(before);
  });

  it("does not hydrate another session or manager", () => {
    writeFeedCache(scope, saved());
    render({ sid: "other" });
    expect(shown.items).toEqual([]);
    render({ sid: "main", manager: "other-manager" });
    expect(shown.items).toEqual([]);
  });

  it("drops a pending old-account response after the auth scope changes", async () => {
    writeFeedCache(scope, saved());
    render();
    clearFeedCache();
    localStorage.setItem("persona.token", "another-test-credential");
    scope = feedCacheScope()!;
    render();
    await answer({ items: [item("private-old", 1)] });
    expect(shown.items).toEqual([]);
    expect(readFeedCache(scope)).toBeNull();
    await answer({ items: [item("new-account", 1)] });
    expect(readFeedCache(scope)?.items.map((row) => row.id)).toEqual(["new-account"]);
  });

  it("does not recreate the old main cache after the store accepts a different main", async () => {
    writeFeedCache(scope, saved());
    render();
    Object.assign(getState(), { assistant: { main: "new-main", machine_id: "m", conversations: [] } });
    // The store discards this cache before notifying React; the old request can finish in between.
    const { discardFeedCache } = await import("../../lib/feed-cache");
    discardFeedCache(scope);
    await answer({ items: saved().items, history: "v1" });
    expect(readFeedCache(scope)).toBeNull();
  });

  it("does not write the old manager's feed after a manager switch", async () => {
    writeFeedCache(scope, saved());
    render();
    chooseManager("another-manager");
    const before = readFeedCache(scope);
    await answer({ items: [item("old-manager", 20)], history: "v1" });
    expect(readFeedCache(scope)).toEqual(before);
  });

  it("ignores a stale HTTP response that resolves during a rewrite push", async () => {
    writeFeedCache(scope, saved());
    render();
    await act(async () => {
      listener!.items!({ machine_id: "m", session_id: "main", items: [], history: "v2" });
      calls.shift()!.resolve({ items: saved().items, history: "v1" });
    });
    expect(ids()).toEqual(["question", "answer"]);
    expect(shown.loading).toBe(false);
    expect(readFeedCache(scope)).toBeNull();
    await answer({ items: [item("new-history", 1)], history: "v2" });
    expect(ids()).toEqual(["new-history"]);
  });

  it.each(["active", "earlier", "unobserved"])("does not let an old %s turn end a replacement turn at the same position", async (old) => {
    const input = (id: string, seq = 5) => ({ ...item(id, seq, id, "user"), client_msg_id: id });
    const turn = (started: boolean, clientMessageID?: string, seq = 5) =>
      act(() => listener!.turn!(started, seq, { inputSeq: seq, clientMessageID }));
    render();
    await answer({ items: [input("old-input")], history: "v1" });
    if (old !== "unobserved") turn(true, "old-input");
    if (old === "earlier") {
      turn(false);
      push({ items: [input("later-input", 9)], history: "v1" });
      turn(true, "later-input", 9);
    }

    push({ items: [], history: "v2" });
    turn(false);
    await answer({ items: [input("new-input")], history: "v2" });
    expect(shown.foregroundEnded).toBe(false);
    turn(true, "new-input");
    turn(false);
    turn(false, "old-input");
    expect(shown.foregroundEnded).toBe(false);
    turn(false, "new-input");
    expect(shown.foregroundEnded).toBe(true);
  });

  it("keeps the visible page on rewrite and read failure without caching stale history", async () => {
    writeFeedCache(scope, saved());
    render();
    await answer({ items: saved().items, history: "v1", has_more: true });
    push({ items: [item("new-history", 1)], history: "v2" });
    expect(ids()).toEqual(["question", "answer"]);
    expect(shown.loading).toBe(false);
    expect(readFeedCache(scope)).toBeNull();
    push({ items: [item("during-read", 2)], history: "v2", to_seq: 2 });
    await fail();
    expect(ids()).toEqual(["question", "answer"]);
    act(() => shown.reload());
    await answer({ items: [item("new-history", 1)], history: "v2", to_seq: 1 });
    expect(ids()).toEqual(["new-history", "during-read"]);
    expect(shown.history).toBe("v2");
  });

  it("buffers replacement pushes across reconnect and ignores superseded histories and earlier HTTP replies", async () => {
    render();
    await answer({ items: saved().items, history: "v1", has_more: true, to_seq: 11 });
    push({ items: [item("v2", 20)], history: "v2", to_seq: 20 });
    const obsolete = calls.shift()!;
    push({ items: [], history: "v3" });
    push({ items: [item("later", 3)], history: "v3", to_seq: 3 });
    push({ items: [item("backlog", 1)], history: "v3", to_seq: 1, has_more: false });
    expect(ids()).toEqual(["question", "answer"]);
    await act(async () => obsolete.resolve({ items: [item("obsolete", 6)], history: "v2" }));
    expect(ids()).toEqual(["question", "answer"]);
    await answer({ items: [item("backlog", 1), item("second", 2)], history: "v3", to_seq: 2 });
    expect(ids()).toEqual(["backlog", "second", "later"]);
  });

  it("resolves a first-read history conflict without retrying indefinitely or merging the wrong push", async () => {
    render();
    push({ items: [item("unconfirmed", 8)], history: "v1", to_seq: 8 });
    await answer({ items: [item("new-file", 1)], history: "v2", to_seq: 1 });
    expect(calls).toHaveLength(1);
    await answer({ items: [item("new-file", 1)], history: "v2", to_seq: 1 });
    expect(ids()).toEqual(["new-file"]);
    expect(calls).toHaveLength(0);
  });

  it("checks the newest page on reconnect even if the rewritten file has no lines beyond the old cursor", async () => {
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    act(() => listener!.reconnected!());
    expect(ids()).toEqual(["question", "answer"]);
    expect(calls[0].path).toContain("turns=6");
    await answer({ items: [item("short-file", 1)], history: "v2", to_seq: 1 });
    expect(ids()).toEqual(["short-file"]);
    expect(listener!.watchCursor?.()).toBe(1);
  });

  it("recovers a failed replacement from a newest-page replay and isolates a later session switch", async () => {
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    push({ items: [], history: "v2" });
    await fail();
    expect(ids()).toEqual(["question", "answer"]);
    push({ items: [item("replacement", 1)], history: "v2", has_more: false, to_seq: 1 });
    expect(ids()).toEqual(["replacement"]);
    push({ items: [], history: "v3" });
    render({ sid: "other" });
    await answer({ items: [item("late-old", 1)], history: "v3" });
    expect(ids()).toEqual([]);
    await answer({ items: [item("other-session", 1)] });
    expect(ids()).toEqual(["other-session"]);
  });

  it("drops an older page that resolves after a rewrite push but before effect cleanup", async () => {
    render();
    await answer({ items: saved().items, history: "v1", has_more: true });
    let read!: Promise<symbol | undefined>;
    act(() => { read = shown.loadEarlier(); });
    const older = calls.shift()!;
    expect(older.path).toContain("before_seq=10");

    await act(async () => {
      listener!.items!({ machine_id: "m", session_id: "main", items: [], history: "v2" });
      expect(calls).toHaveLength(1); // the same socket is already collecting replacement history
      older.resolve({ items: [item("stale-older", 5)], history: "v1", has_more: true });
      expect(await read).toBeUndefined();
    });

    expect(renders.some(({ items }) => items.some((row) => row.id === "stale-older"))).toBe(false);
    await answer({ items: [item("replacement", 1)], history: "v2" });
    expect(ids()).toEqual(["replacement"]);
    expect(shown.loadingEarlier).toBe(false);
  });

  it("retains the visible page when an older read finds a rewrite and the replacement fails", async () => {
    writeFeedCache(scope, saved());
    render();
    await answer({ items: saved().items, history: "v1", has_more: true });
    act(() => { void shown.loadEarlier(); });
    expect(calls[0].path).toContain("before_seq=10");
    await answer({ items: [item("older-v2", 1)], history: "v2", has_more: true });
    expect(ids()).toEqual(["question", "answer"]);
    expect(shown.loading).toBe(false);
    expect(readFeedCache(scope)).toBeNull();
    await fail();
    expect(ids()).toEqual(["question", "answer"]);
    expect(shown.loading).toBe(false);
    expect(readFeedCache(scope)).toBeNull();
  });

  it("saves a multi-page gap fill only after the continuation closes", async () => {
    vi.useFakeTimers();
    render();
    await answer({ items: [item("u100", 100, "u100", "user")], history: "v1", to_seq: 100 });
    push({ items: [item("u150", 150, "u150", "user")], history: "v1", from_seq: 150, to_seq: 150 });
    await act(async () => { vi.advanceTimersByTime(1600); await Promise.resolve(); });
    await answer({ items: [item("u150", 150, "u150", "user")], history: "v1", from_seq: 149, to_seq: 150, has_more: true });
    expect(calls[0].path).toContain("after_seq=100");
    await answer({
      items: [item("u110", 110, "u110", "user"), item("u111", 111, "u111", "user")],
      history: "v1", to_seq: 111, more_after: true,
    });
    expect(calls[0].path).toContain("after_seq=111");
    expect(readFeedCache(scope)?.items.map((row) => row.id)).toEqual(["u100"]);

    calls.shift(); // leave the continuation unanswered while the chat remounts
    act(() => root.unmount());
    root = createRoot(document.createElement("div"));
    renders = [];
    render();
    await answer({
      items: [item("u140", 140, "u140", "user"), item("u141", 141, "u141"), item("u150", 150, "u150", "user")],
      history: "v1", to_seq: 150, has_more: true,
    });
    expect(ids()).toEqual(["u140", "u141", "u150"]);
    act(() => { void shown.loadEarlier(); });
    expect(calls[0].path).toContain("before_seq=140");
  });

  it("coalesces rapid WS item pushes into one deferred write and schedules via requestIdleCallback when available", async () => {
    vi.useFakeTimers();
    const setItemSpy = vi.spyOn(Storage.prototype, "setItem");
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    expect(setItemSpy).toHaveBeenCalledTimes(1);
    setItemSpy.mockClear();

    for (let seq = 12; seq <= 21; seq++) {
      push({ items: [item(`live-${seq}`, seq)], history: "v1", from_seq: seq - 1, to_seq: seq });
    }
    expect(setItemSpy).not.toHaveBeenCalled();
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS - 1); });
    expect(setItemSpy).not.toHaveBeenCalled();
    act(() => { vi.advanceTimersByTime(1); });
    expect(setItemSpy).toHaveBeenCalledTimes(1);
    expect(readFeedCache(scope)?.items.at(-1)?.id).toBe("live-21");

    // When requestIdleCallback is available, the timer hands off serialization to an idle slot.
    setItemSpy.mockClear();
    const idleCallbacks: IdleRequestCallback[] = [];
    const origRic = window.requestIdleCallback;
    const origCic = window.cancelIdleCallback;
    window.requestIdleCallback = vi.fn((cb: IdleRequestCallback) => {
      idleCallbacks.push(cb);
      return idleCallbacks.length;
    }) as typeof window.requestIdleCallback;
    window.cancelIdleCallback = vi.fn();
    try {
      push({ items: [item("idle-22", 22)], history: "v1", from_seq: 21, to_seq: 22 });
      push({ items: [item("idle-23", 23)], history: "v1", from_seq: 22, to_seq: 23 });
      act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS); });
      expect(window.requestIdleCallback).toHaveBeenCalledTimes(1);
      expect(setItemSpy).not.toHaveBeenCalled();
      act(() => { idleCallbacks[0]({ didTimeout: false, timeRemaining: () => 50 }); });
      expect(setItemSpy).toHaveBeenCalledTimes(1);
      expect(readFeedCache(scope)?.items.at(-1)?.id).toBe("idle-23");
    } finally {
      window.requestIdleCallback = origRic;
      window.cancelIdleCallback = origCic;
    }
  });

  it("flushes pending live writes on hidden tab, pagehide and unmount without duplicate writes", async () => {
    vi.useFakeTimers();
    const setItemSpy = vi.spyOn(Storage.prototype, "setItem");
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    setItemSpy.mockClear();

    push({ items: [item("hide-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    const visSpy = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    act(() => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(setItemSpy).toHaveBeenCalledTimes(1);
    expect(readFeedCache(scope)?.items.at(-1)?.id).toBe("hide-12");
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(setItemSpy).toHaveBeenCalledTimes(1);
    visSpy.mockReturnValue("visible");

    push({ items: [item("pagehide-13", 13)], history: "v1", from_seq: 12, to_seq: 13 });
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(setItemSpy).toHaveBeenCalledTimes(2);
    expect(readFeedCache(scope)?.items.at(-1)?.id).toBe("pagehide-13");

    push({ items: [item("unmount-14", 14)], history: "v1", from_seq: 13, to_seq: 14 });
    act(() => root.unmount());
    expect(setItemSpy).toHaveBeenCalledTimes(3);
    expect(readFeedCache(scope)?.items.at(-1)?.id).toBe("unmount-14");
    root = createRoot(document.createElement("div"));
  });

  it("cancels pending deferred writes on rewrite, gap, deletion, logout, manager switch and main change", async () => {
    vi.useFakeTimers();
    // 1) Rewrite cancels pending write and keeps discarded cache empty.
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    push({ items: [item("pending-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    push({ items: [], history: "v2" });
    expect(readFeedCache(scope)).toBeNull();
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(readFeedCache(scope)).toBeNull();
    await answer({ items: [item("v2-1", 1)], history: "v2", to_seq: 1 });

    // 2) Gap cancels an already-pending write so items after a hole are never persisted before gap fill.
    push({ items: [item("v2-2", 2)], history: "v2", from_seq: 1, to_seq: 2 });
    push({ items: [item("v2-50", 50)], history: "v2", from_seq: 50, to_seq: 50 });
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS); });
    expect(readFeedCache(scope)?.items.map((row) => row.id)).toEqual(["v2-1"]);

    calls.length = 0; // the gap repair is still pending when its owning chat unmounts

    // 3) Manager switch prevents pending flush on unmount from overwriting storage.
    act(() => root.unmount());
    root = createRoot(document.createElement("div"));
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    const beforeSwitch = readFeedCache(scope);
    push({ items: [item("old-mgr-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    chooseManager("other-manager");
    act(() => root.unmount());
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(readFeedCache(scope)).toEqual(beforeSwitch);

    // 4) Store switching to a new main prevents pending flush from recreating discarded cache.
    resetManagerChoice();
    root = createRoot(document.createElement("div"));
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    push({ items: [item("old-main-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    Object.assign(getState(), { assistant: { main: "new-main", machine_id: "m", conversations: [] } });
    const { discardFeedCache } = await import("../../lib/feed-cache");
    discardFeedCache(scope);
    act(() => root.unmount());
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(readFeedCache(scope)).toBeNull();

    // 5) Logout / credential change prevents old pending write from persisting.
    Object.assign(getState(), { assistant: null });
    root = createRoot(document.createElement("div"));
    render();
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    push({ items: [item("secret-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    clearFeedCache();
    localStorage.setItem("persona.token", "another-credential");
    const nextScope = feedCacheScope()!;
    act(() => root.unmount());
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(readFeedCache(nextScope)).toBeNull();

    // 6) Conversation deletion cancels pending write and keeps storage empty.
    clearFeedCache();
    localStorage.setItem("persona.token", "test-credential");
    scope = feedCacheScope()!;
    root = createRoot(document.createElement("div"));
    render({ sid: "deletable-main" });
    await answer({ items: saved().items, history: "v1", to_seq: 11 });
    push({ items: [item("del-12", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    act(() => { markConversationDeleted("m", "deletable-main"); });
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(readFeedCache(scope)).toBeNull();
  });

  it("avoids repeated serialization and removeItem calls across pushes in an oversized main conversation", async () => {
    vi.useFakeTimers();
    writeFeedCache(scope, saved());
    const removeSpy = vi.spyOn(Storage.prototype, "removeItem");
    const stringifySpy = vi.spyOn(JSON, "stringify");
    render();
    await answer({
      items: [item("q1", 1, "Question", "user"), item("big", 2, "x".repeat(FEED_CACHE_MAX_BYTES + 4096))],
      history: "v1",
      to_seq: 2,
    });
    expect(readFeedCache(scope)).toBeNull();
    expect(removeSpy).toHaveBeenCalledTimes(1);

    removeSpy.mockClear();
    stringifySpy.mockClear();
    for (let seq = 3; seq <= 12; seq++) {
      push({ items: [item(`step-${seq}`, seq, `Step ${seq}`)], history: "v1", from_seq: seq - 1, to_seq: seq });
    }
    act(() => { vi.advanceTimersByTime(FEED_CACHE_SAVE_MS * 2); });
    expect(removeSpy).not.toHaveBeenCalled();
    expect(stringifySpy.mock.calls.filter(([, replacer]) => typeof replacer === "function")).toHaveLength(0);
  });
});

describe("other chats' memory cache", () => {
  const page = { items: [item("question", 10, "Question", "user"), item("answer", 11, "Answer")], has_more: true, history: "v1", to_seq: 11 };
  const reopen = () => {
    act(() => root.unmount());
    root = createRoot(document.createElement("div"));
    renders = [];
    render({ sid: "agent", main: false });
  };
  const readOnce = async () => {
    render({ sid: "agent", main: false });
    await answer(page);
  };

  it("shows a chat read before at once, then refreshes it in the background", async () => {
    await readOnce();
    reopen();
    expect(renders[0]).toMatchObject({ items: page.items, loading: false });
    expect(shown.hasMore).toBe(true);
    expect(calls).toHaveLength(1);
    await answer({ ...page, items: [item("answer", 11, "Fresh answer"), item("next", 12)], to_seq: 12 });
    expect(ids()).toEqual(["question", "answer", "next"]);
    expect(shown.items[1].text).toBe("Fresh answer");
    expect(readMemoryPage(scope, "m", "agent")?.items.map((row) => row.id)).toEqual(["question", "answer", "next"]);
    expect(readFeedCache(scope)).toBeNull();
  });

  it("keeps the page through a failed read", async () => {
    await readOnce();
    reopen();
    await fail();
    expect(ids()).toEqual(["question", "answer"]);
    expect(shown.loading).toBe(false);
    expect(shown.error).toContain("offline");
  });

  it("merges live pushes over the page and remembers them", async () => {
    await readOnce();
    push({ items: [item("live", 12)], history: "v1", to_seq: 12 });
    reopen();
    expect(ids()).toEqual(["question", "answer", "live"]);
  });

  it("does not show a page across a hole in the transcript", async () => {
    await readOnce();
    reopen();
    await answer({ items: [item("q2", 40, "Later question", "user"), item("a2", 41)], has_more: true, history: "v1", to_seq: 41 });
    expect(ids()).toEqual(["q2", "a2"]);
    expect(shown.hasMore).toBe(true);
  });

  it("lets a fold of the refreshed page stand for raw work the page held", async () => {
    await readOnce();
    const step: Item = { id: "tool", seq: 12, role: "assistant", kind: "tool_use", tool_use_id: "t1" };
    push({ items: [step], history: "v1", to_seq: 12 }); // still running when the reader left
    reopen();
    expect(ids()).toEqual(["question", "answer", "tool"]);
    const fold: Item = { id: "fold:tool", seq: 12, role: "assistant", kind: "fold", fold: { items: 9, tools: 4, thoughts: 1, through_seq: 20 } };
    await answer({ items: [item("question", 10, "Question", "user"), item("answer", 11), fold, item("done", 21)], has_more: true, history: "v1", to_seq: 21 });
    expect(ids()).toEqual(["question", "answer", "fold:tool", "done"]);
  });

  it("drops an older page still on its way when the refresh leaves a hole", async () => {
    await readOnce();
    await act(async () => { void shown.loadEarlier(); await Promise.resolve(); });
    expect(shown.loadingEarlier).toBe(true);
    reopen();
    expect(shown.loadingEarlier).toBe(false);
    await answer({ items: [item("q2", 40, "Later question", "user"), item("a2", 41)], has_more: true, history: "v1", to_seq: 41 }, 1);
    await answer({ items: [item("older", 5, "Older", "user")], has_more: false }, 0);
    expect(ids()).toEqual(["q2", "a2"]);
    expect(shown.hasMore).toBe(true);
  });

  it("does not remember a push that lost the items before it", async () => {
    await readOnce();
    push({ items: [item("after-gap", 50)], history: "v1", from_seq: 30, to_seq: 50 });
    expect(ids()).toContain("after-gap");
    reopen();
    expect(ids()).toEqual(["question", "answer"]);
  });

  it("forgets a page whose transcript was rewritten", async () => {
    await readOnce();
    push({ items: [], history: "v2" });
    expect(readMemoryPage(scope, "m", "agent")).toBeNull();
  });
});

describe("visible transcript window", () => {
  it.each([true, false])("bounds a long stream and restores the history cursor when returning to the tail (main=%s)", async (main) => {
    const exchange = (n: number) => {
      const input = item(`input-${n}`, n * 2 - 1, "Supervision input", "user");
      if (n > 1) input.injected = { kind: "system", state: "supervise", line: "Review" };
      return [input, item(`reply-${n}`, n * 2, "Completed")];
    };
    render({ main });
    const original = Array.from({ length: 32 }, (_, i) => exchange(i + 1)).flat();
    expect(calls[0].path).toContain("turns=6&fold_work=1&lazy_images=1&visible_exchanges=1");
    expect(calls[0].path).not.toContain("turn_telemetry");
    await answer({ items: original, to_seq: 64, history: "v1" });
    expect(shown.items).toEqual(original.slice(-12));
    for (let n = 33; n <= 44; n++) push({ items: exchange(n), from_seq: n * 2 - 2, to_seq: n * 2 });
    expect(shown.items[0].id).toBe("input-37");
    expect(shown.items).toHaveLength(16);
    expect(shown.hasMore).toBe(true);

    act(() => { shown.setFollowing?.(false); void shown.loadEarlier(); });
    expect(calls[0].path).toContain("turns=7&fold_work=1&lazy_images=1&visible_exchanges=1&before_seq=73");
    const older = Array.from({ length: 7 }, (_, i) => exchange(i + 30)).flat();
    await answer({ items: older, has_more: true });
    push({ items: exchange(45), from_seq: 88, to_seq: 90 });
    expect(shown.items[0].id).toBe("input-30");
    act(() => { shown.setFollowing?.(true); });
    expect(shown.items[0].id).toBe("input-38");
    expect(shown.items).toHaveLength(16);
    expect(shown.hasMore).toBe(true);
    push({ items: [{ ...older[0], text: "A late revision to an unloaded input" }], to_seq: 90 });
    expect(shown.items[0].id).toBe("input-38");

    act(() => { shown.setFollowing?.(false); void shown.loadEarlier(); });
    expect(calls[0].path).toContain("before_seq=75");
    act(() => { shown.setFollowing?.(true); });
    await answer({ items: older, has_more: true });
    expect(shown.items[0].id).toBe("input-38");
  });

  it("keeps the newest exchange whole past the row limit, so its first row and its work keep their ids", async () => {
    render();
    const earlier = [item("before", 1, "Before", "user"), item("answered", 2)];
    const question = item("question", 3, "Question", "user");
    await answer({ items: [...earlier, question], to_seq: 3 });
    const steps = Array.from({ length: 1_000 }, (_, i) => item(`step-${i}`, i + 4));
    push({ items: steps.slice(0, 500), from_seq: 3, to_seq: 503 });
    expect(shown.items[0].id).toBe("before");
    push({ items: steps.slice(500), from_seq: 503, to_seq: 1003 });
    expect(shown.items).toHaveLength(1_001);
    expect(shown.items[0]).toBe(question);
    expect(shown.items.at(-1)).toBe(steps.at(-1));
    expect(shown.hasMore).toBe(true);
  });

  it("drops nothing above a reader who scrolled away until they return to the end", async () => {
    const exchange = (n: number) => [item(`input-${n}`, n * 2 - 1, "Question", "user"), item(`reply-${n}`, n * 2)];
    render();
    await answer({ items: Array.from({ length: 6 }, (_, i) => exchange(i + 1)).flat(), to_seq: 12, history: "v1" });
    act(() => { shown.setFollowing?.(false); });
    for (let n = 7; n <= 20; n++) push({ items: exchange(n), from_seq: n * 2 - 2, to_seq: n * 2 });
    expect(shown.items[0].id).toBe("input-1");
    expect(shown.items).toHaveLength(40);
    expect(shown.hasMore).toBe(false);
    act(() => { shown.setFollowing?.(true); });
    expect(shown.items[0].id).toBe("input-13");
    expect(shown.hasMore).toBe(true);
  });
});

describe("a fold opened before the newest page answers", () => {
  const fold: Item = { id: "fold", seq: 11, role: "assistant", kind: "fold", fold: { through_seq: 15, items: 1, tools: 1, thoughts: 0 } };
  const tool: Item = { ...item("tool", 15), kind: "tool_use", tool_name: "Read", tool_use_id: "read" };
  const page = [item("question", 10, "Question", "user"), fold, item("answer", 16)];

  it("stays open when the page lands with it collapsed", async () => {
    writeFeedCache(scope, saved({ items: page }));
    render();
    expect(ids()).toEqual(["question", "fold", "answer"]);
    act(() => { void shown.expandFold(fold); });
    await answer({ items: [tool] }, 1);
    expect(ids()).toEqual(["question", "tool", "answer"]);
    await answer({ items: page, history: "v1", has_more: true, to_seq: 16 });
    expect(ids()).toEqual(["question", "tool", "answer"]);
    expect(shown.authoritative).toBe(true);
  });

  it("is read again when a replaced transcript collapses it", async () => {
    render();
    await answer({ items: page, history: "v1", to_seq: 16 });
    act(() => { void shown.expandFold(fold); });
    await answer({ items: [tool] });
    push({ items: page, history: "v2", has_more: false, to_seq: 16 });
    await answer({ items: page, history: "v2", to_seq: 16 });
    expect(ids()).toEqual(["question", "fold", "answer"]);
    act(() => { void shown.expandFold(fold); });
    await answer({ items: [tool] });
    expect(ids()).toEqual(["question", "tool", "answer"]);
  });
});

describe("recovering from a failed first read", () => {
  it("replaces an offline main cache on reconnect and settles the recovered foreground turn", async () => {
    writeFeedCache(scope, saved());
    render();
    await fail();
    expect(shown.error).toBeTruthy();
    act(() => listener!.reconnected!());
    const input = { ...item("latest", 40, "New request", "user"), client_msg_id: "new-input" };
    push({ items: [input, item("done", 41)], history: "v1", from_seq: 39, to_seq: 41, backlog: true, has_more: true });
    act(() => listener!.turn!(false, 3, { inputSeq: 40, clientMessageID: "new-input" }));
    await fail();
    expect(ids()).toEqual(["latest", "done"]);
    expect(shown.error).toBe("");
    expect(shown.foregroundEnded).toBe(true);
    expect(listener!.watchCursor!()).toBe(41);
    expect(readFeedCache(scope)?.items.map((it) => it.id)).toEqual(ids());
  });

  it("rejects a retry from another history and retires the failed cursor", async () => {
    render();
    await answer({ items: saved().items, history: "v1", has_more: true, to_seq: 11 });
    act(() => { void shown.loadEarlier(); });
    await fail();
    expect(shown.earlierError).toBeTruthy();
    push({ items: [item("new", 12)], history: "v1", from_seq: 11, to_seq: 12 });
    expect(shown.earlierError).toBeTruthy();
    act(() => { void shown.loadEarlier({ retry: true }); });
    expect(calls[0].path).toContain("before_seq=10");
    await answer({ items: [item("foreign", 9)], history: "v2", has_more: false, to_seq: 9 });
    expect(ids()).not.toContain("foreign");
    expect(shown.earlierError).toBeUndefined();
    await answer({ items: [item("replacement", 1)], history: "v2", has_more: false, to_seq: 1 });
    expect(ids()).toEqual(["replacement"]);
  });

  it("takes has_more from the replay, so older history can still load", async () => {
    render({ sid: "agent", main: false });
    await fail();
    expect(shown.hasMore).toBe(false);
    push({ items: [item("question", 10, "Question", "user")], history: "v1", to_seq: 10, backlog: true, has_more: true });
    expect(shown.hasMore).toBe(true);
    expect(shown.error).toBe("");
    act(() => { void shown.loadEarlier(); });
    expect(calls[0].path).toContain("before_seq=10");
  });

  it("does not join a cached page to a replay that starts after it", async () => {
    writeFeedCache(scope, saved());
    render();
    await fail();
    push({ items: [item("later", 30)], history: "v1", to_seq: 30, backlog: true, has_more: true });
    expect(ids()).toEqual(["later"]);
  });
});

it("fills a gap without replacing a newer WebSocket upsert with the HTTP row", async () => {
  vi.useFakeTimers();
  render();
  await answer({ items: [item("prompt", 100)], history: "v1", to_seq: 100 });
  push({ items: [item("result", 103, "first result")], history: "v1", from_seq: 102, to_seq: 103 });
  await act(async () => { vi.advanceTimersByTime(1500); });
  await answer({ items: [item("result", 103, "first result")], from_seq: 102, to_seq: 103, history: "v1", has_more: true });
  expect(calls[0].path).toContain("after_seq=100");
  push({ items: [item("result", 103, "revised result")], history: "v1", from_seq: 103, to_seq: 103 });
  await answer({ items: [item("missing", 102), item("result", 103, "first result")], from_seq: 100, to_seq: 103, history: "v1" });
  expect(ids()).toEqual(["prompt", "missing", "result"]);
  expect(shown.items.at(-1)?.text).toBe("revised result");
  expect(listener!.watchCursor!()).toBe(103);
  expect(calls).toHaveLength(0);
});

it("shows a partial offline preview without advancing the cache and replaces it on a complete replay", async () => {
  render();
  await answer({ items: [item("offline", 9)], history: "v1", partial: true, to_seq: 9 });
  expect(ids()).toEqual(["offline"]);
  expect(shown.error).toBeTruthy();
  push({ items: [item("preview", 10)], history: "v1", partial: true, has_more: false, to_seq: 10 });
  expect(shown.error).toBeTruthy();
  expect(readFeedCache(scope)).toBeFalsy();
  push({ items: [item("complete", 11)], history: "v1", has_more: false, to_seq: 11 });
  expect(ids()).toEqual(["complete"]);
  expect(shown.error).toBe("");
});

it("does not certify an explicitly partial newest or older page", async () => {
  writeFeedCache(scope, saved());
  render();
  const partial = { items: [item("partial", 9)], history: "v1", has_more: false, partial: true };
  await answer(partial);
  expect(ids()).toEqual(["question", "answer"]);
  expect(shown.error).toBeTruthy();
  expect(readFeedCache(scope)?.items).toEqual(saved().items);
  await act(async () => { expect(await shown.loadEarlier()).toBeUndefined(); });
  expect(calls).toHaveLength(0);

  act(() => shown.reload());
  await answer({ items: saved().items, history: "v1", has_more: true, to_seq: 11 });
  act(() => { void shown.loadEarlier(); });
  await answer(partial);
  expect(ids()).toEqual(["question", "answer"]);
  expect(shown.hasMore).toBe(true);
  expect(shown.earlierPage).toBeUndefined();
  expect(shown.earlierError).toBeTruthy();
  expect(shown.error).toBe("");
});

it("ignores a superseded history while replacement pushes span a gap", async () => {
  vi.useFakeTimers();
  render();
  await answer({ items: [item("old", 11)], history: "v1", to_seq: 11 });
  push({ items: [], history: "v2", from_seq: 0, to_seq: 0 });
  push({ items: [item("late-old", 12)], history: "v1", from_seq: 11, to_seq: 12 });
  push({ items: [item("new-tail", 4)], history: "v2", from_seq: 3, to_seq: 4 });
  expect(calls).toHaveLength(1);
  await answer({ items: [item("new-start", 1)], history: "v2", to_seq: 1 });
  expect(ids()).toEqual(["new-start", "new-tail"]);
  expect(listener!.watchCursor!()).toBe(1);
  expect(readFeedCache(scope)).toBeNull();
  await act(async () => { vi.advanceTimersByTime(1500); });
  expect(calls[0].path).toContain("after_seq=1");
  await answer({ items: [item("new-middle", 3)], history: "v2", from_seq: 1, to_seq: 3 });
  expect(listener!.watchCursor!()).toBe(4);
  expect(ids()).toEqual(["new-start", "new-middle", "new-tail"]);
  expect(calls).toHaveLength(0);
});

it("keeps offline inputs through live upserts and retries the newest six exchanges without a baseline", async () => {
  vi.useFakeTimers();
  render();
  const user = item("question", 13162, "Question", "user");
  await answer({ items: [item("earlier", 13160), user], history: "v1", partial: true, to_seq: 13162 });
  const batch = { items: [item("reply", 13163)], history: "v1", from_seq: 13162, to_seq: 13163, item_cursor: "untrusted" };
  push(batch);
  push(batch);
  expect(ids()).toEqual(["earlier", "question", "reply"]);
  expect(listener!.watchCursor!()).toBe(0);
  expect(listener!.itemWatchCursor!()).toBeUndefined();
  expect(shown.authoritative).toBe(false);
  expect(readFeedCache(scope)).toBeNull();
  await act(async () => vi.advanceTimersByTime(1500));
  expect(calls[0].path).toContain("turns=6");
  expect(calls[0].path).not.toContain("after_seq");
  await fail();
  expect(ids()).toEqual(["earlier", "question", "reply"]);
  push({ ...batch, items: [user, ...batch.items], has_more: true, item_cursor: "confirmed" });
  expect(ids()).toEqual(["question", "reply"]);
  expect(listener!.watchCursor!()).toBe(13163);
  expect(shown.authoritative).toBe(true);
});

it("commits a complete replay over a newer live row and retains both parts of a legacy split backlog", async () => {
  render();
  await fail();
  push({ items: [item("live", 104)], history: "v1", from_seq: 103, to_seq: 104 });
  push({ items: [item("a", 101)], history: "v1", backlog: true, has_more: true, from_seq: 100, to_seq: 101 });
  push({ items: [item("b", 102), item("c", 103)], history: "v1", backlog: true, has_more: true, from_seq: 101, to_seq: 103, item_cursor: "h:5" });
  expect(ids()).toEqual(["a", "b", "c", "live"]);
  expect(shown.hasMore).toBe(true);
  expect(listener!.watchCursor!()).toBe(104);
  expect(listener!.itemWatchCursor!()).toBe("h:5");
  expect(readFeedCache(scope)?.items.map((it) => it.id)).toEqual(ids());
  act(() => { void shown.loadEarlier(); });
  expect(calls[0].path).toContain("before_seq=101");
});

it("fences both cursors after an invalid socket row until a verified newest window repairs it", async () => {
  vi.useFakeTimers();
  render();
  await answer({ items: [item("first", 100)], history: "v1", to_seq: 100 });
  push({ items: [], item_cursor: "h:1" });
  push(decodedPage({ items: [{ id: "", seq: 101, kind: "text", role: "assistant" }],
    history: "v1", from_seq: 100, to_seq: 101, item_cursor: "h:2" }));
  push({ items: [item("after", 102)], from_seq: 101, to_seq: 102, item_cursor: "h:3" });
  expect(listener!.watchCursor!()).toBe(100);
  expect(listener!.itemWatchCursor!()).toBe("h:1");
  expect(shown.authoritative).toBe(false);
  await act(async () => vi.advanceTimersByTime(1500));
  await answer({ items: [item("first", 100), item("repaired", 101), item("after", 102)], history: "v1", to_seq: 102 });
  expect(ids()).toEqual(["first", "repaired", "after"]);
  expect(listener!.watchCursor!()).toBe(102);
  expect(shown.authoritative).toBe(true);
});

it("never certifies a successful HTTP response with a missing row identity", async () => {
  render();
  await answer({ items: [item("good", 1), { ...item("broken", 2), kind: undefined } as unknown as Item], history: "v1", to_seq: 2 });
  expect(ids()).toEqual(["good"]);
  expect(shown.error).toBeTruthy();
  expect(listener!.watchCursor!()).toBe(0);
  expect(readFeedCache(scope)).toBeNull();
});
