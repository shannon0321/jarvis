// @vitest-environment jsdom
// Viewing a chat marks it seen locally and on the hub, even across stale pushes and reconnects.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "./api";
import { connect, flushPushes, getSession, getState, markResultSeen, markSeen, reset, subscribe, upsertSession } from "./store";
import { viewSession as openView } from "../views/chat/result-seen";
import { runtimeIdentity, runtimeSessions } from "./runtime-list";
import { SEEN_CONFIRM_MS } from "./seen-outbox";
import { stateOf } from "./format";
import type { Session } from "./types";

vi.mock("./api", async (original) => ({ ...await original<typeof import("./api")>(), api: vi.fn() }));

class Socket {
  static OPEN = 1;
  static all: Socket[] = [];
  readyState = 0;
  sent: string[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() { Socket.all.push(this); }
  send(s: string) { this.sent.push(s); }
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.(); }
  push(msg: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(msg) });
    flushPushes();
  }
  seen() { return this.sent.map((s) => JSON.parse(s)).filter((m) => m.type === "seen"); }
}
const sock = () => Socket.all[Socket.all.length - 1];

const T0 = "2026-01-01T00:00:00Z";
const unread = (patch: Partial<Session> = {}): Session => ({
  machine_id: "mac", session_id: "s1", title: "Fix the tests", cwd: "/code", status: "done", state: "unread",
  updated_at: "2025-12-31T23:59:00Z", seen_at: "0001-01-01T00:00:00Z", ...patch,
});
const seenPosts = () => vi.mocked(api).mock.calls.filter(([path]) => String(path).split("?")[0].endsWith("/seen"));
let visibility: DocumentVisibilityState = "visible";
Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visibility });
const toFront = () => { visibility = "visible"; document.dispatchEvent(new Event("visibilitychange")); };
// every view a test opens is closed after it: the registry of chats on screen lives as long as the module
const opened: Array<() => void> = [];
const viewSession = (mid: string, sid: string, reads = (_row: Session) => true) => {
  const release = openView(mid, sid, reads);
  let done = false;
  const once = () => { if (!done) { done = true; release(); } };
  opened.push(once);
  return once;
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(T0));
  Socket.all = [];
  visibility = "visible";
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("location", { protocol: "https:", host: "hub.example.com" });
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem: () => {}, removeItem: () => {} });
  reset();
  vi.mocked(api).mockReset().mockResolvedValue({});
});
afterEach(() => {
  opened.splice(0).forEach((release) => release());
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

/** A connected page with the hub's hello, the machine's list pushed (a hub with sessions_delta). */
function online(rows: Session[] = [unread()]) {
  connect();
  sock().open();
  sock().push({ type: "hello", features: ["sessions_delta"], event_stream: "e", event_seq: 1 });
  sock().push({ type: "sessions", machine_id: "mac", sessions: rows });
  return sock();
}
const shown = () => stateOf(getSession("mac", "s1")!);
const ID = runtimeIdentity(unread());

describe("viewing a chat marks it seen", () => {
  it("marks a chat immediately and retries over HTTP when the next list still says unread", () => {
    const s = online();
    viewSession("mac", "s1");
    expect(shown()).toBe("idle");
    expect(s.seen()).toEqual([{ type: "seen", machine_id: "mac", session_id: "s1" }]);
    // another machine's push, or a list the hub made before it read the seen: the agent is still unread there
    s.push({ type: "sessions", machine_id: "mac", sessions: [unread({ title: "Fix the tests (renamed)" })] });
    expect(shown()).toBe("idle");
    // nothing from the hub says it took the socket's seen: it goes again over HTTP, which answers
    vi.advanceTimersByTime(SEEN_CONFIRM_MS + 10);
    expect(seenPosts().map(([path]) => path)).toEqual(["/sessions/mac/s1/seen"]);
  });

  it("is sent once the socket is back when the chat opened while it was still connecting", async () => {
    connect(); // a reload or a chat link: the socket is not open yet
    upsertSession(unread());
    viewSession("mac", "s1");
    expect(shown()).toBe("idle");
    // the socket could not take it: HTTP did
    expect(seenPosts().map(([path]) => path)).toEqual(["/sessions/mac/s1/seen"]);
    vi.mocked(api).mockClear();
    sock().open();
    sock().push({ type: "hello", features: ["sessions_delta"], event_stream: "e", event_seq: 1 });
    // the HTTP answer had not come when the socket came back: sent again there too
    await Promise.resolve();
    expect(sock().seen().length + seenPosts().length).toBeGreaterThan(0);
  });

  it("goes again by itself when the manager is away and the socket stays up", async () => {
    const s = online();
    vi.mocked(api).mockImplementation(async (path) => {
      if (String(path).split("?")[0].endsWith("/seen")) throw new ApiError(503, "offline", { code: "assistant_offline" });
      return {} as never;
    });
    const done = { completed_at: "2025-12-31T23:59:00Z" }; // a receipt with its turn's time goes over HTTP at once
    s.push({ type: "sessions", machine_id: "mac", sessions: [unread(done), unread({ ...done, session_id: "s2" })] });
    markSeen([unread(done), unread({ ...done, session_id: "s2" })]);
    await vi.advanceTimersByTimeAsync(0);
    expect(seenPosts()).toHaveLength(2);
    vi.mocked(api).mockResolvedValue({} as never); // the manager is back; no hello says so
    await vi.advanceTimersByTimeAsync(10_000);
    expect(seenPosts()).toHaveLength(4);
    expect(Object.values(getState().seen).map((m) => m.answered)).toEqual([true, true]);
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(seenPosts()).toHaveLength(4);
  });

  it("lets go once the hub records it, and a new turn after that is unread again", () => {
    const s = online();
    viewSession("mac", "s1")();
    s.push({ type: "sessions", machine_id: "mac", sessions: [unread({ state: "idle", seen_at: "2026-01-01T00:00:01Z" })] });
    // recorded: nothing goes again, over the socket or HTTP
    expect(getState().seen[ID].recordedAt).toBeDefined();
    s.sent = [];
    vi.advanceTimersByTime(SEEN_CONFIRM_MS + 10);
    expect(seenPosts()).toEqual([]);
    expect(s.seen()).toEqual([]);
    s.push({ type: "sessions", machine_id: "mac", sessions: [unread({ updated_at: "2026-01-01T00:05:00Z", seen_at: "2026-01-01T00:00:01Z" })] });
    expect(getState().seen).toEqual({});
    expect(shown()).toBe("unread");
  });

  it("does not mark from a background tab, and does when it comes to the front", () => {
    const s = online();
    visibility = "hidden";
    viewSession("mac", "s1");
    expect(shown()).toBe("unread");
    expect(s.seen()).toEqual([]);
    toFront();
    expect(shown()).toBe("idle");
    expect(s.seen().length).toBe(1);
  });

  it("keeps a turn that ends while the chat is on screen from lighting up", () => {
    const s = online([unread({ state: "working", status: "working" })]);
    const release = viewSession("mac", "s1");
    s.sent = [];
    // the turn ends: the push that says unread is shown seen in the same update
    s.push({ type: "sessions_delta", machine_id: "mac", upsert: [unread({ updated_at: "2026-01-01T00:01:00Z" })], remove: [] });
    expect(shown()).toBe("idle");
    expect(s.seen()).toEqual([{ type: "seen", machine_id: "mac", session_id: "s1" }]);
    // once the chat is closed, the next finished turn is unread as before
    release();
    s.push({ type: "sessions_delta", machine_id: "mac", upsert: [unread({ state: "working", status: "working", updated_at: "2026-01-01T00:02:00Z" })], remove: [] });
    s.push({ type: "sessions_delta", machine_id: "mac", upsert: [unread({ updated_at: "2026-01-01T00:03:00Z" })], remove: [] });
    expect(shown()).toBe("unread");
  });

  it("does not mark a background tab's chat whose turn ends", () => {
    const s = online([unread({ state: "working", status: "working" })]);
    viewSession("mac", "s1");
    visibility = "hidden";
    s.sent = [];
    s.push({ type: "sessions_delta", machine_id: "mac", upsert: [unread({ updated_at: "2026-01-01T00:01:00Z" })], remove: [] });
    expect(shown()).toBe("unread");
    expect(s.seen()).toEqual([]);
  });

  const completion = "2026-01-01T00:01:00.120001Z";
  it("keeps the sequence and generation with the observed completion across reconnects", () => {
    const row = unread({ completed_at: completion });
    const socket = online([row]);
    const hello = { type: "hello", features: ["sessions_delta", "session_read_cursor"], event_stream: "e", event_seq: 1 };
    socket.push(hello);
    markResultSeen(row, { seq: 7, history: "history-a" });
    expect(shown()).toBe("idle");
    socket.push(hello);
    const path = `/sessions/mac/s1/seen?completed_at=${encodeURIComponent(completion)}&last_read_seq=7&history=history-a`;
    expect(seenPosts().map(([url]) => url)).toEqual([path, path]);
  });

  it("sends the completed position once while a newer turn is working", () => {
    const row = unread({ completed_at: completion, state: "working", status: "working" });
    const socket = online([row]);
    socket.push({ type: "hello", features: ["sessions_delta", "session_read_cursor"], event_stream: "e", event_seq: 1 });
    markResultSeen(row, { seq: 7, history: "history-a" });
    markResultSeen(row, { seq: 8, history: "history-a" });
    expect(shown()).toBe("working");
    expect(seenPosts().map(([url]) => url)).toEqual([
      `/sessions/mac/s1/seen?completed_at=${encodeURIComponent(completion)}&last_read_seq=7&history=history-a`,
    ]);
  });

  const completed = () => unread({ status: "idle", seen_at: "2026-01-01T00:01:00.12Z", completed_at: completion });
  const working = () => unread({ status: "working", state: "working" });
  const finish = (s: Socket, row = completed()) => s.push({ type: "sessions", machine_id: "mac", sessions: [row] });

  it("keeps a completion unread after switching chats and refreshing until the result is viewed", () => {
    const s = online([working()]);
    const leave = viewSession("mac", "s1");
    expect(s.seen()).toEqual([]);
    leave();
    viewSession("mac", "main");
    finish(s);
    expect(shown()).toBe("unread");
    expect(s.seen()).toEqual([]);

    reset();
    const reopened = online([completed()]);
    expect(shown()).toBe("unread");
    viewSession("mac", "s1");
    expect(shown()).toBe("idle");
    expect(reopened.seen()).toEqual([]);
    expect(seenPosts().map(([path]) => path)).toEqual([`/sessions/mac/s1/seen?completed_at=${encodeURIComponent(completion)}`]);
    finish(reopened, completed());
    expect(shown()).toBe("idle");
    expect(getState().seen[ID].recordedAt).toBeUndefined();
    finish(reopened, { ...completed(), state: "idle", seen_at: completion });
    expect(getState().seen[ID].recordedAt).toBeDefined();
  });

  it("waits for visibility and the transcript to reach the completed result", () => {
    const s = online([working()]);
    let ready = false;
    const release = viewSession("mac", "s1", () => ready);
    visibility = "hidden";
    finish(s);
    expect(shown()).toBe("unread");
    toFront();
    expect(shown()).toBe("unread");
    expect(s.seen()).toEqual([]);
    release();
    ready = true;
    viewSession("mac", "s1", () => ready);
    expect(shown()).toBe("idle");
    expect(seenPosts().map(([path]) => path)).toEqual([`/sessions/mac/s1/seen?completed_at=${encodeURIComponent(completion)}`]);
  });

  it("does not hold a subsequent completion in the same millisecond seen", () => {
    const s = online([completed()]);
    viewSession("mac", "s1")();
    finish(s, { ...completed(), completed_at: "2026-01-01T00:01:00.120002Z" });
    expect(shown()).toBe("unread");
    expect(getState().seen[ID]).toBeUndefined();
  });

  it("acknowledges each result once when a child lives only in its parent's page", () => {
    const first = { ...completed(), parent_session_id: "parent", is_subagent: true };
    const second = { ...first, completed_at: "2026-01-01T00:01:00.120002Z" };
    for (const row of [first, first, second, first, second]) markResultSeen(row);
    expect(seenPosts().map(([path]) => path)).toEqual([first, second].map((row) =>
      "/sessions/mac/s1/seen?completed_at=" + encodeURIComponent(row.completed_at!)));
    expect(getState().seen[ID]?.completedAt).toBe(second.completed_at);
  });

  it("keeps the completion receipt while a paged list still has the previous working row", () => {
    online([completed()]);
    viewSession("mac", "s1")();
    (runtimeSessions as unknown as { publish: (p: object) => void }).publish({
      rows: [{ ...working(), waiting: false }], loaded: true,
    });
    expect(getState().seen[ID]?.completedAt).toBe(completion);
  });

  it("does not repeatedly mark a visible completed chat after the summary reports another turn", () => {
    const s = online([completed()]);
    runtimeSessions.setSummary(true);
    (runtimeSessions as unknown as { publish: (p: object) => void }).publish({
      rows: [{ ...working(), completed_at: completion, waiting: false }], loaded: true,
    });
    expect(shown()).toBe("unread");
    expect(() => viewSession("mac", "s1")).not.toThrow();
    expect(seenPosts().map(([path]) => path)).toEqual(["/sessions/mac/s1/seen?completed_at=" + encodeURIComponent(completion)]);

    finish(s, working());
    const next = "2026-01-01T00:02:00Z";
    (runtimeSessions as unknown as { publish: (p: object) => void }).publish({
      rows: [{ ...completed(), completed_at: next, waiting: false }],
    });
    finish(s, { ...completed(), completed_at: next });
    expect(seenPosts().map(([path]) => path)).toEqual([completion, next].map((at) =>
      "/sessions/mac/s1/seen?completed_at=" + encodeURIComponent(at)));
  });

  it("holds the paged list's summary rows seen too", () => {
    const s = online();
    // a paging hub: the sidebar draws the list's own rows (state.sessionSummaries), which the list refetches
    const listed = { ...unread(), waiting: false };
    // the list's first page lands with the row still unread after the look
    viewSession("mac", "s1");
    (runtimeSessions as unknown as { publish: (p: object) => void }).publish({ rows: [listed], loaded: true });
    expect(stateOf(getState().sessionSummaries[0])).toBe("idle");
    expect(s.seen().length).toBe(1);
  });
});

describe("mark all as seen", () => {
  it("holds them seen against a stale list from the hub", () => {
    const s = online([unread(), unread({ session_id: "s2" })]);
    markSeen(getState().sessions.mac);
    s.push({ type: "sessions", machine_id: "mac", sessions: [unread(), unread({ session_id: "s2" })] });
    expect(getState().sessions.mac.map(stateOf)).toEqual(["idle", "idle"]);
  });
});

describe("marking fallback-only sessions seen", () => {
  const row = (session_id: string, patch: Partial<Session> = {}): Session => ({
    machine_id: "demo", session_id, title: session_id, cwd: "/demo", status: "idle", state: "unread", ...patch,
  });

  it("sends each supplied unread identity once and retains only acted-on rows in one update", () => {
    const first = row("agent-64");
    const second = row("agent-70");
    const untouched = row("retained");
    upsertSession(untouched);
    const changed = vi.fn();
    const off = subscribe(changed);
    markSeen([first, second, first]);
    off();

    expect(vi.mocked(api).mock.calls).toEqual([
      ["/sessions/demo/agent-64/seen", { method: "POST" }],
      ["/sessions/demo/agent-70/seen", { method: "POST" }],
    ]);
    expect(getState().sessions.demo).toEqual([
      untouched,
      { ...first, state: "idle", seen_at: "2026-01-01T00:00:00.000Z" },
      { ...second, state: "idle", seen_at: "2026-01-01T00:00:00.000Z" },
    ]);
    expect(getState().sessions.demo[0]).toBe(untouched);
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("uses retained current state and skips agents no longer unread", () => {
    const working = row("working", { state: "working", status: "working" });
    const current = row("changed", { title: "Current title" });
    upsertSession(working);
    upsertSession(current);
    markSeen([row("working"), row("changed"), row("already-seen", { state: "idle" })]);

    expect(vi.mocked(api).mock.calls).toEqual([["/sessions/demo/changed/seen", { method: "POST" }]]);
    expect(getState().sessions.demo).toEqual([
      working,
      { ...current, state: "idle", seen_at: "2026-01-01T00:00:00.000Z" },
    ]);
    markSeen([row("changed")]);
    expect(api).toHaveBeenCalledTimes(1);
  });

  it("sends fallback rows over the connected socket and distinguishes composite identities", () => {
    connect();
    const socket = sock();
    socket.open();
    const before = socket.sent.length;
    const left = row("part/agent", { machine_id: "demo" });
    const right = row("agent", { machine_id: "demo/part" });
    markSeen([left, right, left]);

    expect(socket.sent.slice(before).map((message) => JSON.parse(message))).toEqual([
      { type: "seen", machine_id: left.machine_id, session_id: left.session_id },
      { type: "seen", machine_id: right.machine_id, session_id: right.session_id },
    ]);
    expect(api).not.toHaveBeenCalled();
    expect(getState().sessions.demo[0].state).toBe("idle");
    expect(getState().sessions["demo/part"][0].state).toBe("idle");
  });

  it("does not let an older detail cache suppress a newly unread full snapshot", () => {
    upsertSession(row("updated", { state: "idle", updated_at: "2025-12-30T00:00:00Z", seen_at: "2025-12-30T01:00:00Z" }));
    const latest = row("updated", { title: "Latest result", updated_at: "2025-12-31T00:00:00Z", state_since: "2025-12-31T00:00:01Z" });
    markSeen([latest]);
    expect(vi.mocked(api).mock.calls).toEqual([["/sessions/demo/updated/seen", { method: "POST" }]]);
    expect(getState().sessions.demo[0]).toEqual({ ...latest, state: "idle", seen_at: "2026-01-01T00:00:00.000Z" });
  });
});
