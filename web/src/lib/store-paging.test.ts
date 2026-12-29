import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import wire from "../../../spec/fixtures/wire/sessions.json";
import { applyCompleteSessions, connect, getSession, getState, rememberSessionRow, reset, upsertSession } from "./store";
import { archiveAgent, appArchiveDeps } from "./agent-archives";
import { RUNTIME_HINT_WINDOW_MS, runtimeSessions } from "./runtime-list";
import { backgroundCount } from "./workflows";
import type { ListCounts } from "./session-list";
import type { Session } from "./types";

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}
const session = (id: string, extra: Partial<Session> = {}): Session => ({ machine_id: "demo", session_id: id, title: id, cwd: "/demo", status: "idle", state: "idle", updated_at: "2026-01-01T00:00:00Z", waiting: false, ...extra });
let requests: URL[];
let inventory: object;
let changed: Session[];
let removed: string[];
let expired: boolean;
let scopedNeeds: number;
let scopedWaiting: number;
let scopedHeld: number;

beforeEach(() => {
  vi.useFakeTimers();
  requests = [];
  inventory = { sessions: [session("legacy")] };
  changed = [];
  removed = [];
  expired = false;
  scopedNeeds = 1;
  scopedWaiting = 0;
  scopedHeld = 0;
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("location", { protocol: "http:", host: "demo" });
  vi.stubGlobal("localStorage", { getItem: () => "demo-token" });
  vi.stubGlobal("window", { setTimeout, clearTimeout });
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const url = new URL(path, "http://demo");
    requests.push(url);
    if (url.pathname === "/api/v1/sessions") {
      if (url.searchParams.has("since") && expired) {
        expired = false;
        return new Response(JSON.stringify({ code: "revision_expired", error: "expired" }), { status: 409 });
      }
      if (url.searchParams.has("counts")) {
        const scoped = url.searchParams.get("agents_only") === "1";
        // The all-sessions aggregate also includes Assistant and health conversations.
        return Response.json({ total: 8000, machine: { demo: 8000 }, project: { "/demo": 8000 }, group: {},
          state: scoped ? { needs_you: scopedNeeds, working: 3, unread: 2 } : { needs_you: 3, working: 5, unread: 4 },
          ...(scoped && scopedWaiting ? { background_waiting: scopedWaiting } : {}),
          ...(scoped && scopedHeld ? { held_needs: scopedHeld } : {}),
          revision: "r2" } satisfies Partial<ListCounts> as ListCounts);
      }
      if (!url.search) return Response.json(inventory);
      if (url.searchParams.has("since")) return Response.json({ sessions: changed, remove: removed, total: 8000, has_more: false, revision: "r2" });
      const full = url.searchParams.get("summary") === "0";
      return Response.json({ sessions: Array.from({ length: 50 }, (_, i) => session(`s${i}`, { waiting: full ? undefined : false, queued: full ? ["Queued demo"] : undefined })), remove: [], total: 8000, has_more: true, next_cursor: "frozen", revision: "r1" });
    }
    if (url.pathname === "/api/v1/agents/sessions") return Response.json({ sessions: [], remove: [], total: 0, has_more: false, revision: "p1", machine: {}, project: {}, group: {}, state: {} });
    return Response.json({});
  }));
});
afterEach(() => { reset(); vi.useRealTimers(); vi.unstubAllGlobals(); });
const settle = () => vi.advanceTimersByTimeAsync(0);
/** Wait for the trailing list read. */
const settleThrottled = () => vi.advanceTimersByTimeAsync(RUNTIME_HINT_WINDOW_MS);
function hello(features: string[]) {
  connect();
  Socket.last.push({ type: "hello", features });
}

describe("negotiated bounded runtime lists", () => {

  it("requests a single 50-row summary page and separate counts, never the complete list", async () => {
    hello(["sessions_list", "sessions_delta", "sessions_lookup"]);
    await settle();
    const pages = requests.filter((r) => r.pathname === "/api/v1/sessions" && r.searchParams.has("limit"));
    expect(pages).toHaveLength(1);
    expect(pages[0].searchParams.get("limit")).toBe("50");
    expect(pages[0].searchParams.get("summary")).toBe("1");
    expect(requests.some((r) => r.pathname === "/api/v1/sessions" && !r.search)).toBe(false);
    expect(getState().sessionSummaries).toHaveLength(50);
    expect(getState().sessionCounts?.total).toBe(8000);
    expect(getState().sessions).toEqual({});
    expect(Socket.last.url).toContain("features=sessions_list,sessions_list_changes,sessions_delta,session_live");
  });

  it("keeps chat details separate and consumes title-only invalidations via since", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    const complete = session("s0", {
      title: "Complete detail title",
      background: [{ id: "bg", kind: "shell", description: "Long detail" }],
      background_ended: [{ id: "done", kind: "shell", status: "completed", ended_at: "2026-01-01T00:01:00Z" }],
    });
    upsertSession(complete);
    changed = [session("s0", { title: "New summary", waiting: true })];
    Socket.last.push({ type: "sessions_list", revision: "not-the-baseline" });
    await settle();
    expect(requests.filter((r) => r.searchParams.has("since")).at(-1)?.searchParams.get("since")).toBe("r1");
    expect(getState().sessionSummaries.find((s) => s.session_id === "s0")?.title).toBe("New summary");
    expect(getSession("demo", "s0")?.background).toEqual(complete.background);
    expect(getSession("demo", "s0")?.background_ended).toEqual(complete.background_ended);
    expect(getSession("demo", "s0")?.title).toBe("Complete detail title");
  });

  it("replaces a compact list row when its optional work state is omitted", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    changed = [session("s0", { waiting: true, background_tasks_count: 1, work: { phase: "working" } })];
    Socket.last.push({ type: "sessions_list", revision: "r2" });
    await settle();
    const listed = () => runtimeSessions.getSnapshot().rows.find((s) => s.session_id === "s0");
    expect(listed()).toMatchObject({ waiting: true, background_tasks_count: 1, work: { phase: "working" } });

    changed = [session("s0", { waiting: false, background_tasks_count: 0 })];
    Socket.last.push({ type: "sessions_list", revision: "r3" });
    await settleThrottled();
    expect(listed()).toEqual(changed[0]);
  });

  it("normalizes runtime tuple removals before applying a loaded-row tombstone", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    const sid = "row/<&>/with/slashes";
    changed = [session(sid, { updated_at: "2027-01-01T00:00:00Z" })];
    Socket.last.push({ type: "sessions_list", revision: "r2" });
    await settleThrottled();
    expect(runtimeSessions.getSnapshot().rows.some((s) => s.session_id === sid)).toBe(true);
    changed = [];
    removed = [JSON.stringify(["demo", sid])];
    Socket.last.push({ type: "sessions_list", revision: "r3" });
    await settleThrottled();
    expect(runtimeSessions.getSnapshot().rows.some((s) => s.session_id === sid)).toBe(false);
  });

  it("clears optimistic summary markers when complete chat info arrives", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    upsertSession({ ...getState().sessionSummaries[0], title: "Optimistic title" });
    applyCompleteSessions([session("s0", { waiting: undefined, background: [{ id: "bg", kind: "shell" }] })]);
    expect(getSession("demo", "s0")?.waiting).toBeUndefined();
    expect(backgroundCount(getSession("demo", "s0"))).toBe(1);
  });

  it("recovers a resumed socket's expired revision with a bounded baseline", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    expired = true;
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup"], resumed: true });
    Socket.last.push({ type: "sessions_list", revision: "new-epoch" });
    await settle();
    expect(requests.filter((r) => r.pathname === "/api/v1/sessions" && r.searchParams.has("limit") && !r.searchParams.has("since"))).toHaveLength(2);
    expect(runtimeSessions.getSnapshot().rows).toHaveLength(50);
    expect(requests.some((r) => r.pathname === "/api/v1/sessions" && !r.search)).toBe(false);
  });

  it("replaces complete snapshots and clears omitted task arrays", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    applyCompleteSessions([session("s0", {
      waiting: undefined,
      background: [{ id: "bg", kind: "shell" }],
      background_ended: [{ id: "done", kind: "shell", status: "completed" }],
      subagents: [], workflows: [], queued: ["Queued task"], permission_mode: "plan",
    })]);
    applyCompleteSessions([session("s0", { waiting: undefined, title: "Complete latest", permission_mode: "default" })]);
    expect(getSession("demo", "s0")?.title).toBe("Complete latest");
    expect(getSession("demo", "s0")?.background).toBeUndefined();
    expect(getSession("demo", "s0")?.background_ended).toBeUndefined();
    expect(getSession("demo", "s0")?.queued).toBeUndefined();
    expect(getSession("demo", "s0")?.permission_mode).toBe("default");
  });
  it("retains a clicked filtered-row hint without treating it as complete detail", async () => {
    hello(["sessions_list", "sessions_lookup"]);
    await settle();
    rememberSessionRow(session("outside-page", { title: "Filtered row", waiting: true }));
    expect(getSession("demo", "outside-page")?.title).toBe("Filtered row");
    expect(getState().sessions.demo).toBeUndefined();
  });
  it("uses bounded complete pages on a paged hub without exact lookup support", async () => {
    hello(["sessions_list"]);
    await settle();
    const pages = requests.filter((r) => r.pathname === "/api/v1/sessions" && r.searchParams.has("limit"));
    expect(pages).toHaveLength(1);
    expect(pages[0].searchParams.get("summary")).toBe("0");
    expect(getSession("demo", "s0")?.queued).toEqual(["Queued demo"]);
    expect(requests.some((r) => r.pathname === "/api/v1/sessions" && !r.search)).toBe(false);
  });

  it("retains full-list behavior on an older hub", async () => {
    hello(["sessions_delta"]);
    await settle();
    expect(getState().sessions.demo.map((s) => s.session_id)).toEqual(["legacy"]);
    expect(getState().sessionSummaries).toEqual([]);
    expect(requests.some((r) => r.pathname === "/api/v1/sessions" && !r.search)).toBe(true);
  });
});

describe("session inventory coverage", () => {
  const history = (id: string) => session(id, { source_kind: "codex_history" });

  it("replays the Hub snapshot and live-to-history delta over a delayed GET", async () => {
    const snapshot = wire.find((sample) => sample.name === "sessions_event")!.input;
    const past = wire.find((sample) => sample.name === "sessions_list")!.input.sessions![1];
    inventory = { sessions: [session("s2", { machine_id: "m1" }), history("past"), history("gone")] };
    hello(["sessions_delta"]);
    Socket.last.push(snapshot);
    expect(getSession("m1", "s2")?.on_demand).toBeUndefined();
    Socket.last.push({ type: "sessions_delta", machine_id: "m1", upsert: [past] });
    Socket.last.push({ type: "sessions_delta", machine_id: "demo", remove: ["gone"] });
    await settle();
    expect(getState().sessions.demo.map((s) => s.session_id)).toEqual(["past"]);
    expect(getSession("m1", "s2")).toMatchObject({ status: "offline", aliases: ["previous"], on_demand: true });
    Socket.last.push({ type: "sessions", machine_id: "m1", sessions: [] });
    expect(getState().sessions.m1.map((s) => s.session_id)).toEqual(["s2"]);
  });

  it.each([true, false])("preserves unlisted rows and drops absent covered history (delta %s)", async (delta) => {
    getState().sessions = { demo: [history("kept"), history("fresh")], other: [session("past", { machine_id: "other", on_demand: true })] };
    inventory = { complete: false, unlisted_machines: ["demo"], sessions: [{ ...history("fresh"), title: "Updated" }] };
    hello(delta ? ["sessions_delta"] : []);
    await settle();
    expect(getState().sessions.demo.map((s) => s.title)).toEqual(["kept", "Updated"]);
    expect(getSession("other", "past")).toBeUndefined();
  });

  it.each(["snapshot", "delta", "single", "partial GET"])("keeps only the current public ID after a rename by %s", async (source) => {
    const prior = history("prior");
    const current = session("current", { aliases: ["prior"] });
    getState().sessions = { demo: [prior, history("unrelated")] };
    inventory = { sessions: [source === "partial GET" ? current : prior], complete: false };
    hello(source === "partial GET" ? [] : ["sessions_delta"]);
    if (source === "single") Socket.last.push({ type: "session", session: current });
    if (source === "snapshot") Socket.last.push({ type: "sessions", machine_id: "demo", sessions: [current] });
    if (source === "delta") Socket.last.push({ type: "sessions_delta", machine_id: "demo", upsert: [current] });
    await settle();
    expect(getState().sessions.demo.map((s) => s.session_id).sort()).toEqual(["current", "unrelated"]);
    expect(getSession("demo", "current")?.aliases).toEqual(["prior"]);
  });

  it("retains ambiguous aliases and keeps alias claims scoped to one machine", async () => {
    getState().sessions = { demo: [history("shared"), history("same")], other: [session("same", { machine_id: "other" })] };
    inventory = { sessions: [session("one", { aliases: ["shared", "same"] }), session("two", { aliases: ["shared"] })], complete: false };
    hello([]);
    await settle();
    expect(getState().sessions.demo.map((s) => s.session_id).sort()).toEqual(["one", "shared", "two"]);
    expect(getSession("other", "same")?.machine_id).toBe("other");
  });

  it.each([
    ["delta", ["b"], [], ["alias", "b", "c"]],
    ["delta", ["c"], [], ["alias", "b", "c"]],
    ["delta", ["b", "c"], [], ["alias", "b", "c"]],
    ["single", ["b"], [], ["alias", "b", "c"]],
    ["partial GET", ["c"], [], ["alias", "b", "c"]],
    ["snapshot", ["b"], [], ["b", "alias", "c"]],
    ["delta", ["b"], ["alias"], ["b", "c"]],
    ["delta", ["b"], ["c"], ["b"]],
  ] as const)("checks all remaining alias owners after %s updates %j and removes %j", async (source, ids, remove, expected) => {
    const owner = (id: string) => session(id, { aliases: ["alias"] });
    const updates = ids.map((id) => ({ ...owner(id), title: "Changed" }));
    getState().sessions = { demo: [history("alias"), owner("b"), { ...owner("c"), on_demand: true }] };
    inventory = { sessions: source === "partial GET" ? updates : [], complete: false };
    hello(source === "partial GET" ? [] : ["sessions_delta"]);
    if (source === "snapshot") Socket.last.push({ type: "sessions", machine_id: "demo", sessions: updates });
    if (source === "single") Socket.last.push({ type: "session", session: updates[0] });
    if (source === "delta") Socket.last.push({ type: "sessions_delta", machine_id: "demo", upsert: updates, remove });
    await settle();
    expect(getState().sessions.demo.map((row) => row.session_id)).toEqual(expected);
    for (const id of ids) expect(getSession("demo", id)?.title).toBe("Changed");
  });

  it("keeps newer pushes and direct questions when a partial GET lacks machine coverage", async () => {
    getState().sessions = { demo: [history("kept")] };
    inventory = { sessions: [history("changed"), history("gone")], complete: false };
    hello(["sessions_delta"]);
    Socket.last.push({ type: "sessions_delta", machine_id: "demo", remove: ["gone"],
      upsert: [session("changed", { title: "Direct question", asking_parent_session_id: "parent", status: "blocked" })] });
    await settle();
    expect(getState().sessions.demo.map((s) => s.title)).toEqual(["kept", "Direct question"]);
  });

  it("uses explicit delivery even on a legacy source, and a complete GET retires unseen history", async () => {
    getState().sessions = { demo: [history("gone")] };
    inventory = { complete: true, sessions: [history("live"), session("another", { on_demand: true })] };
    hello(["sessions_delta"]);
    Socket.last.push({ type: "sessions", machine_id: "demo", sessions: [{ ...history("live"), on_demand: false, title: "Live" }] });
    await settle();
    expect(getState().sessions.demo.map((s) => s.title)).toEqual(["Live", "another"]);
  });
});

describe("archive failure rollback with negotiated lists", () => {
 it.each([
  ["delta", ["sessions_delta"], "legacy"],
  ["paged", ["sessions_list", "sessions_delta", "sessions_lookup"], "s0"],
 ] as const)("restores the removed detail immediately with a %s hub and real refresh", async (_, features, id) => {
  hello([...features]);
  await settle();
  const snapshot = session(id, { title:"Waiting for confirmation", status:"blocked", state:"needs_you", waiting:undefined });
  upsertSession(snapshot);
  const summaries = getState().sessionSummaries;
  let reject!: (error: Error) => void;
  const operation = archiveAgent(snapshot,true,{
   ...appArchiveDeps,
   archive:() => new Promise((_,fail) => { reject=fail; }),
   notify:() => {},
  });
  expect(getState().sessions.demo).toEqual([]);
  reject(new Error("close refused"));
  await settle();
  expect(await operation).toEqual({ok:false});
  expect(getState().sessions.demo).toEqual([snapshot]);
  expect(getSession("demo",id)?.title).toBe("Waiting for confirmation");
  if (features.some(feature => feature === "sessions_list")) {
   expect(getState().sessionSummaries).toEqual(summaries);
   expect(requests.some(r => r.pathname === "/api/v1/sessions" && !r.search)).toBe(false);
  }
 });

 it("does not replace a newer pushed detail when a failed archive rolls back", async () => {
  hello(["sessions_list", "sessions_lookup"]);
  await settle();
  const snapshot = session("s0",{title:"Before close",waiting:undefined});
  upsertSession(snapshot);
  let reject!: (error:Error) => void;
  const operation = archiveAgent(snapshot,true,{...appArchiveDeps,archive:() => new Promise((_,fail) => {reject=fail;}),notify:() => {}});
  const newer: Session = {...snapshot,title:"New work",status:"working",state:"working"};
  upsertSession(newer);
  reject(new Error("close refused"));
  await settle();
  expect(await operation).toEqual({ok:false});
  expect(getState().sessions.demo).toEqual([newer]);
 });

  it("uses the compact background count without needing an array", () => {
    const s = session("s", { waiting: true, background_count: 2, running_workflows: 1, running_subagents: 1 });
    expect(backgroundCount(s)).toBe(2);
  });

  it("tracks hello.push_grading and push_grading events (#11771)", async () => {
    connect();
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_hierarchy", "sessions_agents_only"], push_grading: false });
    await settle();
    expect(getState().pushGrading).toBe(false);

    Socket.last.push({ type: "push_grading", enabled: true });
    expect(getState().pushGrading).toBe(true);

    Socket.last.push({ type: "push_grading", enabled: false });
    expect(getState().pushGrading).toBe(false);
  });
});
