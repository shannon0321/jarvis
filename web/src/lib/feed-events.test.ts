import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { setPairedToken } from "./api";
import { getFeedState, loadFeed, type FeedItem, type TaskPlan } from "./feed";
import { resetManagerChoice } from "./manager-choice";
import { READ_RETRIES } from "./read-retry";
import { connect, flushPushes, markConversationDeleted, reset } from "./store";

const conversation = "feed-event-chat";
const at = "2026-11-11T08:00:00Z";
const item: FeedItem = { id: "progress", conversation, at, kind: "notice", body: { text: "Snapshot progress" } };
const plan: TaskPlan = {
  id: "plan-event", conversation, state: "started",
  tasks: [{ title: "Check the log", prompt: "Read the test log", machine: "example", cwd: "/work" }],
};

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

class FeedSocket {
  static latest: FeedSocket;
  readyState = 0;
  onopen?: () => void;
  onmessage?: (event: MessageEvent<string>) => void;

  constructor() { FeedSocket.latest = this; }
  send() {}
  close() { this.readyState = 3; }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  push(frame: Record<string, unknown>) {
    this.onmessage?.(new MessageEvent("message", { data: JSON.stringify(frame) }));
    flushPushes();
  }
}

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => { storage.set(key, value); },
    removeItem: (key: string) => { storage.delete(key); },
  });
  reset();
  resetManagerChoice();
  setPairedToken("example-credential");
  vi.stubGlobal("location", { protocol: "http:", host: "example.test" });
  vi.stubGlobal("window", { setTimeout: (fn: () => void, ms: number) => setTimeout(fn, ms), clearTimeout: (t: ReturnType<typeof setTimeout>) => clearTimeout(t) });
  vi.stubGlobal("WebSocket", FeedSocket);
  vi.stubGlobal("fetch", vi.fn(async (_url: string) => Response.json({})));
  connect();
  FeedSocket.latest.open();
});

afterEach(() => {
  reset();
  vi.unstubAllGlobals();
});

it("publishes valid Feed and plan pushes from a background conversation and rejects malformed frames", () => {
  const socket = FeedSocket.latest;
  socket.push({ type: "assistant_feed", conversation, item: { ...item, after_seq: 0 }, future_flag: true });
  socket.push({ type: "task_plan", manager: "background-manager", plan: { ...plan, future_flag: true } });
  expect(getFeedState().feeds[conversation]).toEqual([{ ...item, after_seq: 0 }]);
  expect(getFeedState().plans[plan.id]).toMatchObject({ ...plan, manager: "background-manager" });

  const before = getFeedState();
  for (const invalid of [
    { ...item, kind: "future-kind" },
    { ...item, at: "0" },
    { ...item, conversation: "__proto__" },
    { ...item, after_seq: "4" },
    { ...item, body: [] },
    { ...item, kind: "plan", body: { plan: { ...plan, tasks: [null] } } },
  ]) socket.push({ type: "assistant_feed", item: invalid });
  socket.push({ type: "assistant_feed", conversation: "another-conversation", item });
  for (const invalid of [
    { ...plan, state: "future-state" },
    { ...plan, tasks: [null] },
    { ...plan, tasks: [{ ...plan.tasks[0], queue: { blockers: [10] } }] },
    { ...plan, id: "constructor" },
  ]) socket.push({ type: "task_plan", plan: invalid });
  socket.push({ type: "task_plan", manager: [], plan });
  expect(getFeedState()).toBe(before);
});

it("keeps newer WebSocket rows and plans through snapshot continuation and takes its next window from HTTP", async () => {
  const continuation = deferred<Response>();
  const continuationStarted = deferred<void>();
  const queries: URLSearchParams[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    const path = new URL(url, "http://example.test");
    if (!path.pathname.endsWith("/feed")) return Response.json({});
    queries.push(path.searchParams);
    if (queries.length === 1) return Response.json({ items: [], next_cursor: "next-page" });
    if (queries.length === 2) {
      continuationStarted.resolve();
      return continuation.promise;
    }
    return Response.json({ items: [{ ...item, id: "same-time-followup" }], next_cursor: "" });
  }));
  const reading = loadFeed(conversation);
  const socket = FeedSocket.latest;
  socket.push({ type: "assistant_feed", item: { ...item, body: { text: "Live revision" } } });
  socket.push({ type: "task_plan", plan: { ...plan, state: "dismissed" } });
  await continuationStarted.promise;
  socket.push({ type: "assistant_feed", item: { ...item, id: "clock-ahead", at: "2026-11-12T08:00:00Z" } });
  continuation.resolve(Response.json({ items: [{ ...item, after_seq: 10 }], plans: { [plan.id]: plan }, next_cursor: "" }));
  await reading;

  expect(getFeedState().feeds[conversation]?.[0]).toMatchObject({ after_seq: 10, body: { text: "Live revision" } });
  expect(getFeedState().plans[plan.id]?.state).toBe("dismissed");
  await loadFeed(conversation);
  expect(queries.map((query) => query.get("cursor"))).toEqual([null, "next-page", null]);
  expect(new Date(queries[2].get("since") ?? "").getTime()).toBe(Date.parse(at) - 1);
  expect(getFeedState().feeds[conversation]?.map((row) => row.id)).toEqual(["progress", "same-time-followup", "clock-ahead"]);
});

it("resumes a bounded read from the same cursor and retains pushes while that snapshot is paused", async () => {
  const cursors: (string | null)[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    const path = new URL(url, "http://example.test");
    if (!path.pathname.endsWith("/feed")) return Response.json({});
    cursors.push(path.searchParams.get("cursor"));
    const page = cursors.length;
    return Response.json(page <= 40
      ? { items: [], next_cursor: `page-${page + 1}` }
      : { items: [item], next_cursor: "" });
  }));
  await loadFeed(conversation);
  expect(cursors).toHaveLength(40);
  const live = { ...item, body: { text: "Updated while the snapshot was paused" } };
  FeedSocket.latest.push({ type: "assistant_feed", item: live });
  await loadFeed(conversation);
  expect(cursors).toHaveLength(41);
  expect(cursors[40]).toBe("page-41");
  expect(getFeedState().feeds[conversation]).toEqual([live]);
});

it.each(["credential switch", "deletion"])("cancels a pending continuation on %s", async (operation) => {
  const late = deferred<Response>();
  const continuation = deferred<AbortSignal | null | undefined>();
  const queries: URLSearchParams[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://example.test");
    if (!path.pathname.endsWith("/feed")) return Response.json({});
    queries.push(path.searchParams);
    if (queries.length === 1) return Response.json({ items: [item], next_cursor: "old-cursor" });
    if (queries.length === 2) {
      continuation.resolve(init?.signal);
      return late.promise;
    }
    return Response.json({ items: [{ ...item, id: "new-account" }], next_cursor: "" });
  }));

  const reading = loadFeed(conversation);
  const signal = await continuation.promise;
  if (operation === "credential switch") setPairedToken("replacement-credential");
  else markConversationDeleted("example", conversation);
  expect(signal?.aborted).toBe(true);
  expect(getFeedState().feeds[conversation]).toBeUndefined();
  if (operation === "credential switch") await loadFeed(conversation);
  late.resolve(Response.json({ items: [{ ...item, id: "late" }], plans: { [plan.id]: plan }, next_cursor: "stale-cursor" }));
  await reading;
  expect(getFeedState().plans[plan.id]).toBeUndefined();
  expect(queries.at(1)?.get("cursor")).toBe("old-cursor");
  if (operation === "credential switch") {
    expect(queries).toHaveLength(3);
    expect(queries[2].toString()).toBe("paginate=1");
    expect(getFeedState().feeds[conversation]?.map((row) => row.id)).toEqual(["new-account"]);
  } else {
    expect(queries).toHaveLength(2);
    expect(getFeedState().feeds[conversation]).toBeUndefined();
  }
});

// Each release restarts the manager behind an open page, and a phone loses its network in the middle of a catch-up. The
// socket stays or resumes, so no hello has the feed read again: the read does it by itself.
it.each([
  ["the manager is away", () => Response.json({ code: "assistant_offline", error: "offline" }, { status: 503 })],
  ["the network is gone", () => { throw new TypeError("Failed to fetch"); }],
])("reads a feed again by itself when %s", async (_why, fail) => {
  vi.useFakeTimers();
  try {
    let away = true;
    let asked = 0;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (!new URL(url, "http://example.test").pathname.endsWith("/feed")) return Response.json({});
      asked++;
      return away ? fail() : Response.json({ items: [item], next_cursor: "" });
    }));
    await loadFeed(conversation);
    expect(getFeedState().feeds[conversation]).toBeUndefined();
    away = false;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getFeedState().feeds[conversation]).toEqual([item]);
    expect(asked).toBe(2);

    // Away for good: tried a few times, each after a longer wait, and then not until there is a reason.
    away = true;
    asked = 0;
    await loadFeed(conversation);
    await vi.advanceTimersByTimeAsync(60 * 60_000);
    expect(asked).toBe(1 + READ_RETRIES);
    await loadFeed(conversation);
    markConversationDeleted("example", conversation);
    asked = 0;
    await vi.advanceTimersByTimeAsync(60 * 60_000);
    expect(asked).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});

it("does not ask again for a feed the hub refuses", async () => {
  vi.useFakeTimers();
  try {
    let asked = 0;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (!new URL(url, "http://example.test").pathname.endsWith("/feed")) return Response.json({});
      asked++;
      return Response.json({ error: "not found" }, { status: 404 });
    }));
    await loadFeed(conversation);
    await vi.advanceTimersByTimeAsync(60 * 60_000);
    expect(asked).toBe(1);
  } finally {
    vi.useRealTimers();
  }
});
