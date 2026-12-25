// @vitest-environment jsdom
// What the screens' own hooks read while the hub pushes the sessions' rows: nothing, but where only the hub can answer.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PUSHED_ROW_MS, useRuntimeSession } from "../runtime-session";
import { useFullAgentSessions, type FullAgentSessions } from "../sessions";
import { connect, getSession, reset } from "../store";
import type { Session } from "../types";
import type { SessionFacts } from "./session-query";
import type { WireRow } from "./wire";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor() { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
}
const push = (value: unknown) => Socket.last.onmessage?.({ data: JSON.stringify(value) });
let requests: URL[];
let answer: (url: URL) => unknown;
let rows: WireRow[];
let host: HTMLDivElement;
let root: Root;
const sessionsAsked = () => requests.filter((url) => url.pathname === "/api/v1/sessions").map((url) => url.search);
const settle = (ms = 100) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const agent = (sid: string, f: SessionFacts = {}, s: Partial<Session> = {}): WireRow => ({
  id: sid, row: { s: { machine_id: "m", session_id: sid, title: sid, cwd: f.project ?? "/one", status: "idle", state: f.state ?? "idle", updated_at: "2030-01-01T00:00:00Z", waiting: false, space_id: f.group, space_name: f.group, ...s }, f: { state: "idle", project: "/one", ...f } },
});
const complete = (sid: string, more: Partial<Session> = {}) => ({ type: "session", session: { machine_id: "m", session_id: sid, title: sid, cwd: "/one", status: "idle", state: "idle", updated_at: "2030-01-01T00:00:00Z", queued: ["Next"], ...more } });
let digest = 0;
const change = (upsert: WireRow[], gone: string[] = []) => ({ type: "rows", kind: "session", scope: "m", base: `d${digest}`, digest: `d${++digest}`, rows: upsert, gone });
async function open(...listed: WireRow[]) {
  rows = listed;
  await act(async () => {
    connect();
    Socket.last.onopen?.();
    push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_page_counts", "sessions_agents_only", "sessions_hierarchy", "sessions_catalog", "rows_v1"], event_stream: "s", event_seq: 1, resumed: false, rows: { sets: [{ kind: "session", scope: "m", digest: "d0" }], legacy: [] } });
  });
  await settle();
}

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  localStorage.setItem("persona.token", "tok");
  digest = 0;
  requests = [];
  answer = () => ({});
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const url = new URL(path, "http://hub");
    requests.push(url);
    if (url.pathname === "/api/v1/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "session", scope: "m", digest: "d0", rows }] });
    return Response.json(answer(url));
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  act(() => reset());
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("the complete list", () => {
  it("is the page's own rows, folded, and only a reader of subagents asks for complete ones", async () => {
    let full: FullAgentSessions | undefined, detailed: FullAgentSessions | undefined;
    const Probe = ({ detail }: { detail: boolean }) => { full = useFullAgentSessions(); detailed = useFullAgentSessions(detail, true); return null; };
    await open(agent("a"), agent("b"), agent("hidden", { hidden: true }, { hidden_by_directory: true }));
    act(() => root.render(<Probe detail={false} />));
    await settle();
    expect(full).toMatchObject({ loaded: true, error: "" });
    expect(full!.sessions.map((s) => s.session_id)).toEqual(["a", "b"]);
    act(() => push(change([agent("c")], ["a"])));
    await settle();
    expect(full!.sessions.map((s) => s.session_id)).toEqual(["b", "c"]);
    expect(sessionsAsked()).toEqual([]);
    answer = () => ({ sessions: [{ ...complete("b").session, subagents: [{ id: "sub" }] }], remove: [], has_more: false, revision: "r1", total: 1 });
    act(() => root.render(<Probe detail />));
    await settle();
    expect(detailed!.sessions[0]!.subagents).toHaveLength(1);
    expect(sessionsAsked()).toHaveLength(1);
  });
});

describe("an open chat", () => {
  let seen: ReturnType<typeof useRuntimeSession>;
  const Chat = ({ sid }: { sid: string }) => { seen = useRuntimeSession("m", sid); return null; };

  it("waits for the complete row the hub pushes, and reads it only when it does not come", async () => {
    await open(agent("s"));
    act(() => root.render(<Chat sid="s" />));
    await settle();
    expect(seen.detail).toMatchObject({ loading: true, missing: false });
    expect(seen.session!.title).toBe("s"); // the pushed summary meanwhile
    act(() => push(complete("s")));
    await settle(PUSHED_ROW_MS * 2);
    expect(seen.detail).toMatchObject({ loading: false, ready: true });
    expect(getSession("m", "s")!.queued).toEqual(["Next"]);
    act(() => push(change([agent("s", { state: "working" })])));
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    await settle(60_000);
    expect(sessionsAsked()).toEqual([]);

    answer = () => ({ sessions: [], remove: [], has_more: false, revision: "r1", total: 0 });
    act(() => push(change([], ["s"])));
    await settle();
    expect(sessionsAsked()).toHaveLength(1); // gone from the list: only the hub can say whether it is gone
    expect(seen.detail.missing).toBe(true);
  });

  it("looks up a conversation the hub has no row of, and one whose push never came", async () => {
    answer = (url) => ({ sessions: [complete(url.searchParams.get("session_id")!).session], remove: [], has_more: false, revision: "r1", total: 1 });
    await open(agent("s"));
    act(() => root.render(<Chat sid="archived" />));
    await settle(0);
    expect(sessionsAsked()).toHaveLength(1);
    act(() => root.render(<Chat sid="s" />));
    await settle(PUSHED_ROW_MS - 1);
    expect(sessionsAsked()).toHaveLength(1);
    await settle(1);
    expect(sessionsAsked()).toHaveLength(2);
    expect(seen.detail.ready).toBe(true);
  });
});
