import { afterEach, beforeEach, expect, it, vi } from "vitest";
import feedSamples from "../../../spec/fixtures/wire/feed.json";
import { setPairedToken } from "./api";
import { FEED_WINDOW_FEATURE, getFeedState, loadFeed, loadFeedNotices, loadOlderFeed, lookupDispatchFeed, type FeedItem, type TaskPlan } from "./feed";
import { noteConversation, resetManagerChoice } from "./manager-choice";
import { READ_RETRIES } from "./read-retry";
import { connect, flushPushes, getState, markConversationDeleted, reset } from "./store";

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
  vi.useRealTimers();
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

async function openWindow() {
  Object.assign(getState(), { features: [FEED_WINDOW_FEATURE] });
  const requests: { query: URLSearchParams; signal?: AbortSignal | null; reply: (response: Response) => void }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://example.test");
    if (!path.pathname.endsWith("/feed")) return Response.json({});
    const pending = deferred<Response>();
    requests.push({ query: path.searchParams, signal: init?.signal, reply: pending.resolve });
    return pending.promise;
  }));
  const opening = loadFeed(conversation);
  requests.shift()!.reply(Response.json({ items: [{ ...item, id: "head" }], order: "desc", next_cursor: "older" }));
  await opening;
  return requests;
}

const saved = { ...item, kind: "plan", ref: plan.id, after_seq: 9, body: { plan } };
const live = { ...saved, after_seq: undefined, body: { text: "Live revision" } };
const stalePage = { items: [saved], plans: { [plan.id]: plan }, next_cursor: "" };

function pushRevision() {
  FeedSocket.latest.push({ type: "assistant_feed", item: live });
  FeedSocket.latest.push({ type: "task_plan", plan: { ...plan, state: "dismissed" } });
}

it("keeps a push over a standalone older page and takes only its missing anchor", async () => {
  const requests = await openWindow();
  const reading = loadOlderFeed(conversation, Date.parse(at));
  pushRevision();
  requests[0].reply(Response.json({ ...stalePage, order: "desc" }));
  await reading;
  expect(getFeedState().plans[plan.id].state).toBe("dismissed");
  expect(getFeedState().feeds[conversation]).toContainEqual({ ...live, after_seq: 9 });
});

it("keeps each overlapping reader's pushes after catch-up finishes, without borrowing lookup coverage", async () => {
  const requests = await openWindow();
  const older = loadOlderFeed(conversation, Date.parse(at));
  const catchUp = loadFeed(conversation);
  const dispatch = lookupDispatchFeed(conversation, { planId: plan.id });
  const notices = loadFeedNotices(conversation);
  pushRevision();
  const notice = { ...item, id: "notice", body: { text: "Live notice" }, after_seq: 0 };
  FeedSocket.latest.push({ type: "assistant_feed", item: notice });

  requests[1].reply(Response.json(stalePage));
  await catchUp;
  requests[3].reply(Response.json({ items: [{ ...notice, body: {}, after_seq: 4 }], next_cursor: "ignored" }));
  await notices;
  expect(getFeedState().feeds[conversation]).toContainEqual(notice);
  requests[2].reply(Response.json({ items: [saved, { ...item, id: "future", at: "2027-01-01T00:00:00Z" }], plans: stalePage.plans }));
  expect(await dispatch).toEqual({ ...live, after_seq: 9 });
  expect(getFeedState().plans[plan.id].state).toBe("dismissed");
  requests[0].reply(Response.json({ ...stalePage, order: "desc" }));
  await older;
  expect(getFeedState().feeds[conversation]).toContainEqual({ ...live, after_seq: 9 });
  expect(getFeedState().plans[plan.id].state).toBe("dismissed");

  const next = loadFeed(conversation);
  expect(Date.parse(requests[4].query.get("since")!)).toBe(Date.parse(at) - 1);
  requests[4].reply(Response.json(stalePage));
  await next;
  expect(getFeedState().plans[plan.id].state).toBe("started");
});

it("drops a previous manager's readers and starts the replacement without its cursor", async () => {
  noteConversation(conversation, "first");
  const requests = await openWindow();
  const reads = [loadOlderFeed(conversation, Date.parse(at)), loadFeed(conversation), lookupDispatchFeed(conversation, { planId: plan.id })];
  noteConversation(conversation, "second");
  const next = loadFeed(conversation);
  expect(requests.slice(0, 3).map((r) => r.signal?.aborted)).toEqual([true, true, true]);
  expect(requests[3]?.query.get("order")).toBe("desc");
  requests[3].reply(Response.json({ order: "desc", ...stalePage, items: [item] }));
  await next;
  for (const request of requests.slice(0, 3)) request.reply(Response.json(stalePage));
  expect(await Promise.all(reads)).toEqual([undefined, undefined, undefined]);
  expect(getFeedState().plans[plan.id].manager).toBe("second");
  expect(getFeedState().feeds[conversation]).toContainEqual(item);
});

it("discards a dispatch reply when a push identifies a different manager", async () => {
  const requests = await openWindow();
  const dispatch = lookupDispatchFeed(conversation, { planId: plan.id });
  FeedSocket.latest.push({ type: "task_plan", manager: "second", plan: { ...plan, state: "dismissed" } });
  requests[0].reply(Response.json(stalePage));
  expect(await dispatch).toBeUndefined();
  expect(getFeedState().plans[plan.id]).toMatchObject({ state: "dismissed", manager: "second" });
  expect(getFeedState().feeds[conversation].map((it) => it.id)).toEqual(["head"]);
});

it("keeps a push from the conversation's own manager before the roster has identified it", async () => {
  const delayed = deferred<Response>();
  vi.stubGlobal("fetch", vi.fn(() => delayed.promise));
  const reading = loadFeed(conversation);
  FeedSocket.latest.push({ type: "assistant_feed", manager: "remote", item: live });
  delayed.resolve(Response.json({ items: [saved], next_cursor: "" }));
  await reading;
  expect(getFeedState().feeds[conversation]).toEqual([{ ...live, after_seq: 9 }]);
});

it.each(["push", "transcript"])("finishes the initial load under the manager learned during the read (%s)", async (source) => {
  const delayed = deferred<Response>();
  const owners: (string | null)[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
    owners.push(new Headers(init?.headers).get("X-Persona-Manager"));
    return owners.length === 1 ? delayed.promise : Response.json({ items: [item], next_cursor: "" });
  }));
  const reading = loadFeed(conversation);
  FeedSocket.latest.push({ type: "task_plan", manager: "remote", plan: { ...plan, state: "dismissed" } });
  if (source === "transcript") await loadOlderFeed(conversation, Date.parse(at));
  delayed.resolve(Response.json(stalePage));
  await reading;
  expect(owners).toEqual([null, "remote"]);
  expect(getFeedState().feeds[conversation]).toEqual([item]);
  expect(getFeedState().plans[plan.id]).toMatchObject({ manager: "remote", state: "dismissed" });
});

it("protects each destination in a mixed legacy page, including matching ids in different conversations", async () => {
  const mixed = deferred<Response>();
  const own = deferred<Response>();
  vi.stubGlobal("fetch", vi.fn().mockReturnValueOnce(mixed.promise).mockReturnValueOnce(own.promise));
  const other = { ...item, conversation: "other" };
  const first = loadFeed(other.conversation);
  const second = loadFeed(conversation);
  pushRevision();
  mixed.resolve(Response.json({ items: [other, saved], plans: stalePage.plans }));
  await first;
  expect(getFeedState().feeds[other.conversation]).toEqual([other]);
  expect(getFeedState().feeds[conversation]).toEqual([{ ...live, after_seq: 9 }]);
  expect(getFeedState().plans[plan.id].state).toBe("dismissed");
  own.resolve(Response.json(stalePage));
  await second;
  expect(getFeedState().feeds[conversation]).toEqual([{ ...live, after_seq: 9 }]);
});

it("resolves the owner again when a scheduled retry starts", async () => {
  vi.useFakeTimers();
  const owners: (string | null)[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (!url.includes("/feed")) return Response.json({});
    owners.push(new Headers(init?.headers).get("X-Persona-Manager"));
    return owners.length === 1 ? Response.json({ error: "offline" }, { status: 503 }) : Response.json({ items: [item] });
  }));
  await loadFeed(conversation);
  FeedSocket.latest.push({ type: "task_plan", manager: "remote", plan });
  await vi.runAllTimersAsync();
  expect(owners).toEqual([null, "remote"]);
  expect(getFeedState().feeds[conversation]).toEqual([item]);
});

it.each(["before", "during"])("reopens the window when ownership changes %s a standalone older read", async (when) => {
  vi.useFakeTimers();
  const requests = await openWindow();
  const replies = [
    { items: [{ ...item, id: "new-head" }], order: "desc", next_cursor: "remote-page" },
    { items: [item], order: "desc", next_cursor: "" },
  ];
  const urls: URLSearchParams[] = [];
  const changeOwner = () => {
    noteConversation(conversation, "remote");
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      expect(new Headers(init?.headers).get("X-Persona-Manager")).toBe("remote");
      urls.push(new URL(url, "http://example.test").searchParams);
      return Response.json(replies.shift());
    }));
  };
  if (when === "before") changeOwner();
  const reading = loadOlderFeed(conversation, Date.parse(at));
  if (when === "during") {
    changeOwner();
    requests[0].reply(Response.json(stalePage));
  }
  await reading;
  // Opening the replacement window starts its first older page in the background.
  await vi.advanceTimersByTimeAsync(0);
  expect(urls.map((q) => q.get("cursor") ?? q.get("order"))).toEqual(["desc", "remote-page"]);
  expect(getFeedState().plans[plan.id]).toBeUndefined();
  expect(getFeedState().feeds[conversation]).toContainEqual(item);
});

it("keeps the newest body when an older request settles after a fresh lookup", async () => {
  const requests = await openWindow();
  const older = loadOlderFeed(conversation, Date.parse(at));
  pushRevision();
  const dispatch = lookupDispatchFeed(conversation, { planId: plan.id });
  const current = { ...saved, after_seq: 0, body: { text: "Revision after the push" } };
  requests[1].reply(Response.json({ items: [current] }));
  expect(await dispatch).toEqual(current);
  requests[0].reply(Response.json(stalePage));
  await older;
  expect(getFeedState().feeds[conversation]).toContainEqual(current);
});

it.each(["credential switch", "deletion"])("cancels older and targeted reads on %s", async (operation) => {
  const requests = await openWindow();
  const reads = [loadOlderFeed(conversation, Date.parse(at)), lookupDispatchFeed(conversation, { planId: plan.id }), loadFeedNotices(conversation)];
  if (operation === "credential switch") setPairedToken("another-credential");
  else markConversationDeleted("example", conversation);
  for (const request of requests) request.reply(Response.json(stalePage));
  expect(await Promise.all(reads)).toEqual([undefined, undefined, undefined]);
  expect(requests.map((r) => r.signal?.aborted)).toEqual([true, true, true]);
  expect(getFeedState().feeds[conversation]).toBeUndefined();
  expect(getFeedState().plans[plan.id]).toBeUndefined();
});

it("replays a legacy server feed behind an updated socket receipt", async () => {
  const { input } = feedSamples.find((s) => s.name === "feed_answered_items")!;
  const row = input.items[0];
  const delayed = deferred<Response>();
  vi.stubGlobal("fetch", vi.fn(() => delayed.promise));
  const reading = loadFeed(row.conversation);
  const revised = { ...row, body: { answer: "Updated" } };
  FeedSocket.latest.push({ type: "assistant_feed", item: revised });
  delayed.resolve(Response.json(input));
  await reading;
  expect(getFeedState().feeds[row.conversation]).toEqual([revised, ...input.items.slice(1)]);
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
