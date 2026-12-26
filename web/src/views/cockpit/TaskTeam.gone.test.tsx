// @vitest-environment jsdom
// An Agent whose row the hub no longer pushes (archived, deleted, its transcript no longer listed) is not at work, whatever its task
// says. The owner's report of 2026-12-25: Main had archived two helpers of a task still under way, and the tree showed both at work,
// one spinning and the one on the page with the still dot, while their chats said they are gone. Through the real store and socket.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { connect, getState, reset } from "../../lib/store";
import { stateName } from "../../lib/state-labels";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { SessionFacts } from "../../lib/rows/session-query";
import type { WireRow } from "../../lib/rows/wire";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider, useMissionPart } from "./mission-context";
import { TaskPage } from "./TaskBrief";
import { TaskRow } from "./TaskRow";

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
const settle = () => act(async () => { for (let i = 0; i < 5; i++) await vi.advanceTimersByTimeAsync(100); });
const row = (sid: string, state: "working" | "idle", aliases?: string[]): WireRow => ({
  id: sid, row: { s: { machine_id: "box", session_id: sid, title: sid, cwd: "/w", state, status: state, model: "claude-opus-5-6", updated_at: "2030-01-01T00:00:00Z", waiting: false, aliases }, f: { state, project: "/w" } satisfies SessionFacts },
});
const agent = (id: string, patch: Partial<TodoAgent> = {}) => ({ machine_id: "box", session_id: id, linked_at: "2030-01-01T00:00:00Z", title: id, ...patch }) as TodoAgent;
const helper = (id: string) => agent(id, { source: "spawned", via: "box/work" });
const task: Todo = { id: "t", title: "Serial release", origin: "main", created_at: "2030-01-01T00:00:00Z", updated_at: "2030-01-01T00:00:00Z", view: todoView("agent_running"),
  agents: [agent("work"), helper("web"), helper("server")] } as Todo;

let rows: WireRow[], host: HTMLDivElement, root: Root;
let digest = 0;
const change = (upsert: WireRow[], gone: string[] = []) => ({ type: "rows", kind: "session", scope: "box", base: `d${digest}`, digest: `d${++digest}`, rows: upsert, gone });
/** `listed`: the computer's set the hub has, undefined while the computer has not listed yet. */
async function open(listed: WireRow[] | undefined) {
  rows = listed ?? [];
  await act(async () => {
    connect();
    // the to-do is in the store before the rows are: the Agents of an open one keep their rows (lib/store-sessions.ts)
    Object.assign(getState(), { todos: [task], todosLoaded: true, todosSupported: true, todosError: null });
    Socket.last.onopen?.();
    push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_agents_only", "sessions_hierarchy", "rows_v1"], event_stream: "s", event_seq: 1, resumed: false,
      rows: { sets: listed ? [{ kind: "session", scope: "box", digest: "d0" }] : [], legacy: [] } });
  });
  await settle();
  await act(async () => root.render(<MissionProvider><TaskPage id="t" title="" /></MissionProvider>));
  await settle();
}
const dots = () => host.querySelector<HTMLButtonElement>("[data-fold-dots]");
/** Opens the worker's fold, behind which helpers that are not at work stand. */
const unfold = async () => { if (dots()?.getAttribute("aria-expanded") === "false") await act(async () => dots()!.click()); await settle(); };
/** The tree's lines: whose, its mark, and what is said under it. */
const marks = () => [...host.querySelectorAll<HTMLElement>("[data-task-people] [data-agent-row]")].map((el) => [
  el.dataset.agentRow!.split("/")[1], el.querySelector<HTMLElement>("[data-mark]")!.dataset.mark, el.querySelector("[data-agent-step]")?.textContent ?? ""]);

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  localStorage.setItem("persona.token", "tok");
  history.replaceState(null, "", "/");
  digest = 0;
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const url = new URL(path, "http://hub");
    if (url.pathname === "/api/v1/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "session", scope: "box", digest: "d0", rows }] });
    if (url.pathname === "/api/v1/machines") return Response.json({ machines: [{ id: "box", name: "Build box", online: true }] });
    if (url.pathname === "/api/v1/assistant") return Response.json({ machine_id: "box", main: "main", conversations: [] });
    return Response.json({});
  }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  for (const name of getCockpit().whole) setWhole(name, false);
  await act(async () => root.unmount());
  host.remove();
  act(() => reset());
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("an Agent the hub pushes no row of", () => {
  it("is out of reach and not at work, while the one that is there stays at work", async () => {
    await open([row("work", "working")]);
    const away = stateName("offline");
    expect([marks().length, dots()!.getAttribute("aria-label")]).toEqual([1, `${t("cockpit.fold_more", { count: 2 })} · ${away} 2`]);
    await unfold();
    expect(marks()).toEqual([["work", "live", ""], ["web", "away", expect.stringContaining(away)], ["server", "away", expect.stringContaining(away)]]);
    expect(host.querySelector('[data-task-people] [data-agent-row="box/web"] [data-mark="live"]')).toBeNull();
    expect(host.querySelector('[data-task-people] [data-agent-row="box/web"] [role="img"]')!.getAttribute("aria-label")).toBe(away);
  });

  it("stops turning as soon as the hub takes its row away", async () => {
    await open([row("work", "working"), row("web", "working"), row("server", "idle")]);
    await unfold();
    expect(marks().map(([who, mark]) => [who, mark])).toEqual([["work", "live"], ["web", "live"], ["server", "agent"]]);
    await act(async () => push(change([], ["web"])));
    await settle();
    expect(marks().map(([who, mark]) => [who, mark])).toEqual([["work", "live"], ["web", "away"], ["server", "agent"]]);
  });

  it("is not one whose conversation is listed under another id", async () => {
    await open([row("work", "working"), row("web-2", "working", ["web"]), row("server", "idle")]);
    await unfold();
    expect(marks().map(([who, mark]) => [who, mark])).toEqual([["work", "live"], ["web", "live"], ["server", "agent"]]);
  });

  it("does not turn in the list of all either", async () => {
    // the task's line under its name, as the list of all draws it
    const Listed = () => {
      const listed = useMissionPart(({ tasks }) => tasks.get("t"));
      return listed ? <ul><li><TaskRow row={listed} now={Date.now()} /></li></ul> : null;
    };
    await open([row("web", "idle")]);
    await act(async () => root.render(<MissionProvider><Listed /></MissionProvider>));
    await settle();
    const baton = () => host.querySelector('[data-baton][data-agent-row="box/work"]')!;
    expect(baton().querySelector(".ck-turns")).toBeNull();
    await act(async () => push(change([row("work", "working")])));
    await settle();
    expect(baton().querySelector(".ck-turns")).not.toBeNull();
  });

  it("is as the task says while its computer has not listed its sessions: nothing is known to be gone yet", async () => {
    await open(undefined);
    expect(marks().map(([who, mark]) => [who, mark])).toEqual([["work", "live"], ["web", "live"], ["server", "live"]]);
  });
});
