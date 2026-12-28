// The page's lists over the rows the hub pushes, through the real store and socket. The first story is the hub's own
// (spec/fixtures/wire/rows.json, written by its relay in socket order).
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getCachedDecisions, resetCachedDecisions } from "../decisions";
import { getFeedState, loadFeed } from "../feed";
import { runtimeIdentity, runtimeOrder, runtimeSessions } from "../runtime-list";
import { SessionList } from "../session-list";
import { cardSessionRow, connect, getSession, getState, putTodo, refreshTodos, removeTodo, reset } from "../store";
import { computeNeedsYou } from "../needs-you";
import { placeOf } from "../todo-place";
import type { Todo } from "../todos";
import type { Interaction, Session } from "../types";
import { selectSessions, sessionRowsWork } from "./sessions";
import type { SessionFacts } from "./session-query";
import { sessionQuery } from "./session-query";
import { flushRows } from "./store";
import type { WireRow } from "./wire";

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  sent: Record<string, unknown>[] = [];
  constructor(public url: string) { Socket.last = this; }
  send(data: string) { this.sent.push(JSON.parse(data) as Record<string, unknown>); }
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}

type Answer = (url: URL) => unknown;
let requests: string[];
let answers: Record<string, Answer>;
const asked = (path: string) => requests.filter((url) => new URL(url, "http://hub").pathname === `/api/v1${path}`);
const settle = (ms = 0) => vi.advanceTimersByTimeAsync(ms);
const FRAME = 100;

const FEATURES = ["sessions_list", "sessions_lookup", "sessions_page_counts", "sessions_agents_only", "sessions_hierarchy", "todo_rows_v1", "rows_v1"];
const hello = (rows?: unknown, more: Record<string, unknown> = {}) => ({ type: "hello", features: FEATURES, event_stream: "s", event_seq: 1, resumed: false, ...(rows ? { rows } : {}), ...more });
const set = (kind: string, scope: string, digest: string) => ({ kind, scope, digest });
/** What GET /rows answers: every set named, from the rows the test gives by `kind/scope`. */
const rowsAnswer = (sets: Record<string, { digest: string; rows: WireRow[] }>): Answer => (url) => ({
  event_stream: "s", event_seq: 1,
  sets: url.searchParams.getAll("set").flatMap((name) => { const at = name.indexOf("/"); return sets[name] ? [{ kind: name.slice(0, at), scope: name.slice(at + 1), ...sets[name] }] : []; }),
});

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T00:00:00Z") });
  requests = [];
  answers = {};
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("location", { protocol: "http:", host: "hub" });
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("window", { setTimeout, clearTimeout, setInterval, clearInterval, addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    requests.push(path);
    const url = new URL(path, "http://hub");
    const answer = answers[url.pathname.replace("/api/v1", "")];
    if (!answer) return Response.json({});
    const body = answer(url);
    return body instanceof Response ? body : Response.json(body);
  }));
});
afterEach(() => {
  reset();
  resetCachedDecisions();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const open = async (rows?: unknown, more?: Record<string, unknown>) => {
  connect();
  Socket.last.onopen?.();
  Socket.last.push(hello(rows, more));
  await settle();
  await vi.dynamicImportSettled(); // the reader of to-do rows by request is a chunk of its own
};

describe("the hub's own story of a set", () => {
  const story = JSON.parse(readFileSync(new URL("../../../../spec/fixtures/wire/rows.json", import.meta.url), "utf8")) as { name: string; input: Record<string, unknown> }[];
  const step = (name: string) => {
    const found = story.find((s) => s.name === name);
    if (!found) throw new Error(`the hub's story has no ${name}`);
    return found.input;
  };
  const titles = () => getState().todos.map((todo) => todo.title);

  it("leaves the page with the hub's rows after every step", async () => {
    expect(story.map((s) => s.name)).toEqual(["rows_hello_empty", "rows_ready", "rows_page", "rows_change", "rows_hello_replay", "rows_replay", "rows_legacy", "rows_legacy_over", "rows_off"]);
    answers["/rows"] = () => step("rows_page");
    answers["/todos"] = () => ({ todos: [{ id: "todo_l", title: "Read the old way", manager: "assistant", created_at: "2026-01-02T03:04:05Z", updated_at: "" }] });
    connect();
    expect(Socket.last.url).toContain("rows_v1");
    Socket.last.onopen?.();
    Socket.last.push(step("rows_hello_empty"));
    await settle(FRAME);
    expect(getState().todosLoaded).toBe(false); // no set yet is not an empty list
    Socket.last.push(step("rows_ready"));
    await settle(FRAME * 3);
    expect(asked("/rows")).toEqual(["/api/v1/rows?set=todo%2Fassistant"]);
    expect(titles()).toEqual(["First", "Second"]);
    expect(getState().todos[0]).toMatchObject({ manager: "assistant", light: true });
    Socket.last.push(step("rows_change"));
    await settle(FRAME);
    expect(titles()).toEqual(["First, edited", "Third"]);

    // the connection drops and comes back where it was
    connect();
    expect(Socket.last.url).toContain("event_seq=42");
    Socket.last.onopen?.();
    Socket.last.push(step("rows_hello_replay"));
    Socket.last.push(step("rows_replay"));
    await settle(FRAME);
    expect(titles()).toEqual(["First, edited"]);
    expect(asked("/rows")).toHaveLength(1);
    expect(asked("/todos")).toEqual([]);

    Socket.last.push(step("rows_legacy"));
    await settle(FRAME);
    expect(asked("/todos")).toHaveLength(1);
    expect(titles()).toEqual(["Read the old way"]);
    Socket.last.push(step("rows_legacy_over"));
    await settle(FRAME);
    expect(titles()).toEqual(["First, edited"]);
    Socket.last.push(step("rows_off"));
    await settle(FRAME);
    expect(titles()).toEqual([]);
    expect(getState().todosLoaded).toBe(true);
    expect(asked("/todos")).toHaveLength(1);
  });

  it("takes a rolled-back hub's bare mark for nothing", async () => {
    answers["/rows"] = () => step("rows_page");
    await open({ sets: [step("rows_ready")], legacy: [] });
    await settle(FRAME);
    Socket.last.push({ event_seq: 9, type: "rows" });
    await settle(1_000);
    expect(titles()).toEqual(["First", "Second"]);
    expect(asked("/rows")).toHaveLength(1);
  });
});

describe("to-dos as rows", () => {
  const todo = (id: string, more: Record<string, unknown> = {}): WireRow => ({ id, row: { id, title: id, created_at: "2030-01-01T00:00:00Z", updated_at: "2030-01-01T00:00:00Z", spaces: [], ...more } });
  const change = (base: string, digest: string, rows: WireRow[], gone: string[] = []) => ({ type: "rows", kind: "todo", scope: "assistant", base, digest, rows, gone });
  const start = async (...rows: WireRow[]) => {
    answers["/rows"] = rowsAnswer({ "todo/assistant": { digest: "d1", rows } });
    await open({ sets: [set("todo", "assistant", "d1")], legacy: [] });
    await settle(FRAME);
  };
  const shown = () => getState().todos.map((t) => `${t.id}:${t.title}`);

  it("orders managers and rows as the merged list does, and reads nothing for a push or a refresh", async () => {
    answers["/rows"] = rowsAnswer({
      "todo/zeta": { digest: "z", rows: [todo("z1")] },
      "todo/assistant": { digest: "a", rows: [todo("b"), todo("old", { created_at: "2029-01-01T00:00:00Z" }), todo("a"), todo("fine", { created_at: "2030-01-01T00:00:00.000001Z" })] },
    });
    await open({ sets: [set("todo", "zeta", "z"), set("todo", "assistant", "a")], legacy: [] });
    await settle(FRAME);
    expect(getState().todos.map((t) => t.id)).toEqual(["fine", "a", "b", "old", "z1"]);
    const before = getState().todos;
    Socket.last.push({ type: "todos" });
    await refreshTodos();
    await settle(5_000);
    expect(asked("/todos")).toEqual([]);
    expect(getState().todos).toBe(before);
  });

  it("keeps a confirmed write over an older push, until the push that carries it", async () => {
    await start(todo("t"), todo("u"));
    putTodo({ id: "t", title: "written", updated_at: "2030-01-01T00:00:09Z" } as Todo);
    expect(shown()).toEqual(["t:written", "u:u"]);
    // another row's push, then one of the same row from before the write
    Socket.last.push(change("d1", "d2", [todo("u", { title: "moved" })]));
    await settle(FRAME);
    expect(shown()).toEqual(["t:written", "u:moved"]);
    Socket.last.push(change("d2", "d3", [todo("t", { title: "older", updated_at: "2030-01-01T00:00:05Z" })]));
    await settle(FRAME);
    expect(shown()).toEqual(["t:written", "u:moved"]);
    Socket.last.push(change("d3", "d4", [todo("t", { title: "written, and more", updated_at: "2030-01-01T00:00:09Z" })]));
    await settle(FRAME);
    expect(shown()).toEqual(["t:written, and more", "u:moved"]);
    // an answer slower than the push that carried its write changes nothing
    putTodo({ id: "t", title: "late answer", updated_at: "2030-01-01T00:00:08Z" } as Todo);
    expect(shown()[0]).toBe("t:written, and more");
    // nor one as new as the pushed row: the answer to a reopening has no view, and the row files it already
    const view = { phase: "needs_you", section: "needs_you", next_actor: "owner", reason: "", rank: 0 };
    Socket.last.push(change("d4", "d5", [todo("t", { title: "reopened", updated_at: "2030-01-01T00:00:10Z", view })]));
    await settle(FRAME);
    putTodo({ id: "t", title: "reopened", updated_at: "2030-01-01T00:00:10Z", view: undefined } as Todo);
    expect(placeOf(getState().todos[0]!, Date.now()).zone).toBe("needs_you");
  });

  it("hides a deleted to-do while older rows of it still come, and gives up a write no push ever carried", async () => {
    await start(todo("t"), todo("u"));
    removeTodo(getState().todos[0]!);
    expect(shown()).toEqual(["u:u"]);
    Socket.last.push(change("d1", "d2", [todo("t", { title: "older" })]));
    await settle(FRAME);
    expect(shown()).toEqual(["u:u"]);
    Socket.last.push(change("d2", "d3", [], ["t"]));
    putTodo({ ...getState().todos[0]!, title: "never pushed", updated_at: "2030-01-01T00:00:01Z" });
    await settle(FRAME);
    expect(shown()).toEqual(["u:never pushed"]);
    // nothing heard since: with the live connection down no push can come, and the change stands
    await settle(10_000);
    expect(shown()).toEqual(["u:never pushed"]);
    Socket.last.push({ type: "pong" });
    await settle(10_000);
    expect(shown()).toEqual(["u:u"]);
  });

  it("reads the list once when no row comes, with the real error, and lets the rows take over", async () => {
    answers["/todos"] = () => Response.json({ error: "The assistant is offline" }, { status: 503 });
    await open({ sets: [], legacy: [] });
    await settle(2_900);
    expect(asked("/todos")).toEqual([]);
    expect(getState().todosLoaded).toBe(false);
    await settle(200);
    await vi.dynamicImportSettled();
    await settle();
    expect(asked("/todos")).toHaveLength(1);
    expect(getState().todosError).toContain("offline");
    answers["/rows"] = rowsAnswer({ "todo/assistant": { digest: "d1", rows: [todo("t")] } });
    Socket.last.push({ type: "rows", ...set("todo", "assistant", "d1"), ready: true });
    await settle(FRAME * 3);
    expect(shown()).toEqual(["t:t"]);
    expect(getState().todosError).toBeNull();
    expect(asked("/todos")).toHaveLength(1);
  });

  it("asks for no to-dos before the hello, not for Main's feed either, and reads them once after it", async () => {
    const main = "main-chat";
    vi.stubGlobal("localStorage", { getItem: () => "own-login", setItem: () => {}, removeItem: () => {} }); // the feed it reads goes with it
    answers["/assistant"] = () => ({ manager: "assistant", machine_id: "box", main, conversations: [] });
    answers[`/assistant/conversations/${main}/feed`] = () => ({ items: [{ id: "f1", conversation: main, at: "2030-01-01T00:00:00Z", kind: "receipt", ref: "t", body: { title: "t", state: "done" } }], plans: [] });
    answers["/rows"] = rowsAnswer({ "todo/assistant": { digest: "d1", rows: [todo("t")] } });
    connect();
    Socket.last.onopen?.();
    await settle(300);
    expect(getState().assistant?.main).toBe(main); // Main is drawn from the request
    await loadFeed(main);
    expect(getFeedState().feeds[main]).toHaveLength(1);
    await settle(5_000);
    expect(asked("/todos")).toEqual([]);
    Socket.last.push(hello({ sets: [set("todo", "assistant", "d1")], legacy: [] }));
    await settle(FRAME);
    expect(shown()).toEqual(["t:t"]);
    await settle(10_000);
    expect(asked("/rows")).toHaveLength(1);
    expect(asked("/todos")).toEqual([]);
  });

  it("asks for nothing a second time while the rows are on their way", async () => {
    let arrive = () => {};
    answers["/rows"] = (url) => new Response(new ReadableStream({ start(body) {
      const page = rowsAnswer({ "todo/assistant": { digest: "d1", rows: [todo("t")] }, "decision/assistant": { digest: "d", rows: [] }, "pairing/assistant": { digest: "p", rows: [] }, "session/m": { digest: "s", rows: [] } })(url);
      arrive = () => { body.enqueue(new TextEncoder().encode(JSON.stringify(page))); body.close(); };
    } }), { headers: { "Content-Type": "application/json" } });
    await open({ sets: [set("todo", "assistant", "d1"), set("decision", "assistant", "d"), set("pairing", "assistant", "p"), set("session", "m", "s")], legacy: [] });
    const lists = () => ["/todos", "/decisions", "/a2a/pairing-requests", "/sessions"].flatMap(asked);
    await settle(30_000);
    await vi.dynamicImportSettled();
    await settle();
    expect(lists()).toEqual([]);
    arrive();
    await settle(FRAME);
    expect(shown()).toEqual(["t:t"]);
    await settle(10_000);
    expect(lists()).toEqual([]);
    expect(asked("/rows")).toHaveLength(1);
  });

  it("keeps a loaded list through a failed read by request, and asks again quietly a few times", async () => {
    let down = false;
    answers["/todos"] = () => down ? Response.json({ error: "gone" }, { status: 503 }) : { todos: [todo("t").row] };
    await open(undefined, { features: ["sessions_list"] });
    await settle(FRAME);
    expect(shown()).toEqual(["t:t"]);
    down = true;
    Socket.last.push({ type: "todos" });
    await settle(10 * 60_000);
    expect(shown()).toEqual(["t:t"]);
    expect(getState().todosError).toBeNull();
    expect(asked("/todos")).toHaveLength(6); // the first, the push's, and four more tries
  });

  // The pushed row carries the manager's view, the view alone files the to-do, and a card its Agent left behind stops
  // needing the owner with the row that closes it.
  it("files a to-do by the view its row brings, and lets go of its Agent's card as the row closes it", async () => {
    const at = "2030-01-01T00:00:00Z", over = "2030-01-01T00:00:01Z";
    const agent = { machine_id: "box", session_id: "worker", linked_at: at };
    const view = (section: string, phase: string, next_actor: string, more = {}) => ({ view: { section, phase, next_actor, reason: "", rank: 0, ...more } });
    const card = { id: "ix", manager: "assistant", machine_id: "box", session_id: "worker", kind: "permission", tool_name: "Bash", created_at: at } as Interaction;
    const seen = () => {
      const { todos } = getState();
      const { count, entries } = computeNeedsYou({ todos, sessions: [], interactions: [card], decisionsNeeds: [], pairingRequests: [], now: Date.parse(over) });
      return [placeOf(todos[0]!, Date.parse(over)).zone, count, entries.needsYou.length];
    };
    await start(todo("t", { origin: "main", agents: [agent], ...view("needs_you", "needs_you", "owner", { reason: "agent_asks" }) }));
    expect(seen()).toEqual(["needs_you", 1, 1]);
    Socket.last.push(change("d1", "d2", [todo("t", { origin: "main", agents: [agent], updated_at: over, done_at: over, ...view("just_finished", "done", "none") })]));
    await settle(FRAME);
    expect(seen()).toEqual(["done", 0, 0]);
    expect(asked("/todos")).toEqual([]);
  });
});

describe("decisions as rows", () => {
  it("wakes a snoozed decision by the page's own clock and never asks for the list", async () => {
    const decision = (id: string, more: Record<string, unknown> = {}): WireRow => ({ id, row: { id, source: "demo", state: "pending", card: { title: id, actions: [] }, created_at: "2030-01-01T00:00:00Z", updated_at: "2030-01-01T00:00:00Z", ...more } });
    answers["/rows"] = rowsAnswer({ "decision/assistant": { digest: "d", rows: [decision("b"), decision("a"), decision("s", { state: "snoozed", snooze_until: "2030-01-01T00:10:00Z", updated_at: "2030-01-01T00:01:00Z" })] } });
    await open({ sets: [set("decision", "assistant", "d")], legacy: [] });
    await settle(FRAME);
    const states = () => getCachedDecisions().map((d) => `${d.id}:${d.state}`);
    expect(states()).toEqual(["s:snoozed", "a:pending", "b:pending"]);
    const before = getCachedDecisions();
    await settle(9 * 60_000);
    expect(getCachedDecisions()).toBe(before);
    await settle(61_000);
    expect(states()).toEqual(["s:pending", "a:pending", "b:pending"]);
    expect(asked("/decisions")).toEqual([]);
  });
});

describe("sessions as rows", () => {
  const at = (minute: number) => new Date(Date.parse("2030-01-01T00:00:00Z") + minute * 60_000).toISOString();
  const agent = (sid: string, minute: number, f: SessionFacts = {}, s: Partial<Session> = {}): WireRow => ({
    id: sid, row: { s: { machine_id: "m", session_id: sid, title: sid, cwd: "/demo", status: "idle", state: f.state ?? "idle", updated_at: at(minute), waiting: false, ...s }, f: { state: "idle", project: "/demo", ...f } },
  });
  const start = async (rows: WireRow[]) => {
    answers["/rows"] = rowsAnswer({ "session/m": { digest: "d1", rows } });
    await open({ sets: [set("session", "m", "d1")], legacy: [] });
    await settle(FRAME);
  };
  const change = (base: string, digest: string, rows: WireRow[], gone: string[] = []) => ({ type: "rows", kind: "session", scope: "m", base, digest, rows, gone });
  const AGENTS = "/sessions?agents_only=1";
  const ids = (list: SessionList<Session>) => list.getSnapshot().rows.map((row) => row.session_id);

  it("serves every list, count and lookup from the one copy, with no request", async () => {
    await start([...Array.from({ length: 120 }, (_, i) => agent(`s${i}`, i, { state: i === 7 ? "needs_you" : "idle" })), agent("child", 500, { root: "s1" }), agent("chat", 600, { assistant: true }, { assistant: true })]);
    const agents = new SessionList<Session>(AGENTS, runtimeIdentity, runtimeOrder, undefined, undefined, { roots: true }), off = agents.subscribe(() => {});
    await agents.load();
    expect(ids(agents).slice(0, 2)).toEqual(["s119", "s118"]);
    expect(agents.getSnapshot()).toMatchObject({ loaded: true, loading: false, total: 120, hasMore: true, error: null });
    expect(agents.getSnapshot().counts!.state).toEqual({ idle: 119, needs_you: 1 });
    expect(runtimeSessions.getSnapshot().total).toBe(121);
    expect(getState().sessionSummaries[0]!.session_id).toBe("chat");
    // one no page of any list has reached, and a folded one
    expect(getSession("m", "s0")!.title).toBe("s0");
    expect(cardSessionRow("m", "child")!.title).toBe("child");
    await agents.more();
    expect(ids(agents)).toHaveLength(100);

    const needs = new SessionList<Session>(AGENTS, runtimeIdentity, runtimeOrder, undefined, undefined, { roots: true });
    const offNeeds = needs.subscribe(() => {});
    await needs.setFilters({ state: "needs_you" });
    expect(ids(needs)).toEqual(["s7"]);
    Socket.last.push(change("d1", "d2", [agent("s3", 700, { state: "needs_you" }), agent("s7", 7)], ["s119"]));
    await settle(FRAME);
    expect(ids(needs)).toEqual(["s3"]);
    expect(ids(agents).slice(0, 2)).toEqual(["s3", "s118"]);
    expect(agents.getSnapshot().total).toBe(119);
    expect(getSession("m", "s119")).toBeUndefined();
    await settle(60_000);
    expect(asked("/sessions")).toEqual([]);
    expect(asked("/rows")).toHaveLength(1);
    off(); offNeeds(); needs.reset(); agents.reset();
  });

  it("never writes a summary over the complete row of an open chat", async () => {
    await start([agent("s", 1)]);
    Socket.last.push({ type: "session", session: { machine_id: "m", session_id: "s", title: "s", cwd: "/demo", status: "working", state: "working", updated_at: at(2), queued: ["Next"] } });
    Socket.last.push(change("d1", "d2", [agent("s", 3, { state: "working" })]));
    await settle(FRAME);
    expect(getState().sessions.m![0]).toMatchObject({ queued: ["Next"] });
    expect(asked("/sessions")).toEqual([]);
  });

  it("asks the hub for words, and again only when a row it answered with changed", async () => {
    await start([agent("a", 1), agent("b", 2)]);
    answers["/sessions"] = () => ({ sessions: [agent("a", 1).row.s], remove: [], total: 1, has_more: false, revision: "r1" });
    const list = new SessionList<Session>("/sessions", runtimeIdentity, runtimeOrder, undefined, undefined, { counts: false });
    const off = list.subscribe(() => {});
    await list.setFilters({ q: "a" });
    expect(ids(list)).toEqual(["a"]);
    Socket.last.push(change("d1", "d2", [agent("b", 5)]));
    await settle(10_000);
    expect(asked("/sessions")).toHaveLength(1);
    Socket.last.push(change("d2", "d3", [agent("a", 6)]));
    await settle(10_000);
    expect(asked("/sessions")).toHaveLength(2);
    off(); list.reset();
  });

  it("goes back to requests when the hub stops pushing them, keeping what is on screen until the answer", async () => {
    await start([agent("a", 1)]);
    let release: (value: unknown) => void = () => {};
    const waits = new Promise((done) => { release = done; });
    answers["/sessions"] = () => new Response(new ReadableStream({ async start(body) { await waits; body.enqueue(new TextEncoder().encode(JSON.stringify({ sessions: [agent("z", 9).row.s], remove: [], total: 1, has_more: false, revision: "r1" }))); body.close(); } }), { headers: { "Content-Type": "application/json" } });
    Socket.last.push({ type: "rows", legacy: ["session"] });
    await settle(FRAME);
    expect(ids(runtimeSessions)).toEqual(["a"]);
    release(undefined);
    await settle(FRAME);
    expect(ids(runtimeSessions)).toEqual(["z"]);
    Socket.last.push({ type: "rows", legacy: [] });
    Socket.last.push({ type: "rows", ...set("session", "m", "d1"), ready: true });
    await settle(FRAME * 3);
    expect(ids(runtimeSessions)).toEqual(["a"]);
  });

  it("does the work of a change once for all the lists it concerns, at 5,000 sessions", async () => {
    const many = 5_000;
    await start(Array.from({ length: many }, (_, i) => agent(`s${i}`, i, { state: i % 2 ? "idle" : "working", project: `/p${i % 40}` })));
    const lists = Array.from({ length: 12 }, () => new SessionList<Session>("/sessions?roots=1", runtimeIdentity, runtimeOrder));
    const offs = lists.map((list) => list.subscribe(() => {}));
    for (const list of lists) await list.setFilters({ state: "idle" });
    const working = sessionQuery(new URLSearchParams("state=working&project=/p2"))!;
    const kept = selectSessions(working);
    sessionRowsWork.derived = sessionRowsWork.matched = 0;
    let rows: WireRow[] = [];
    for (let i = 0; i < 10; i++) rows = [...rows, agent(`s${2 * i + 1}`, 9_000 + i, { project: "/p1" })];
    // ten frames in one animation frame
    rows.forEach((row, i) => Socket.last.push(change(`d${i + 1}`, `d${i + 2}`, [row])));
    await settle(FRAME);
    // the shared list and the twelve alike: two different selections, each walked once
    expect(sessionRowsWork.derived).toBe(2);
    expect(sessionRowsWork.matched).toBeLessThan(2 * many + 200);
    expect(ids(lists[0]!)[0]).toBe("s19");
    // a selection no changed row is in is kept without looking at the others
    sessionRowsWork.matched = 0;
    expect(selectSessions(working)).toBe(kept);
    expect(sessionRowsWork.matched).toBeLessThanOrEqual(20);
    offs.forEach((off) => off()); lists.forEach((list) => list.reset());
  });

  it("asks for nothing between two logins", async () => {
    await start([agent("a", 1)]);
    requests = [];
    reset();
    flushRows();
    await settle(10_000);
    expect(asked("/sessions")).toEqual([]);
    expect(getSession("m", "a")).toBeUndefined();
  });
});
