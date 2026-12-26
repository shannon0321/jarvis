// @vitest-environment jsdom
// Thirty and more Agents at work at once, their rows pushed over the hub's socket: a push draws the Agents it brought anew and the
// headings over them, never every heading, and hands on the same questions as before.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});
// A row works out its end each time it is drawn (rowEnd), and every heading is one Section.
const drawn = vi.hoisted(() => ({ rows: new Map<string, number>(), groups: new Map<string, number>(), asks: 0 }));
const count = vi.hoisted(() => (of: Map<string, number>, key: string) => of.set(key, (of.get(key) ?? 0) + 1));
vi.mock("../../lib/row-line", async (load) => {
  const real = await load<typeof import("../../lib/row-line")>();
  return { ...real, rowEnd: (...args: Parameters<typeof real.rowEnd>) => { count(drawn.rows, args[0].session_id); return real.rowEnd(...args); } };
});
vi.mock("../SidebarSection", async (load) => {
  const real = await load<typeof import("../SidebarSection")>();
  return { ...real, Section: (props: Parameters<typeof real.Section>[0]) => { count(drawn.groups, String(props["data-session-computer"] ?? props["data-session-group"] ?? props.title)); return real.Section(props); } };
});
import { setToken } from "../../lib/api";
import { useMissionPart } from "../../lib/mission-store";
import { connect, reset } from "../../lib/store";
import { MissionProvider } from "../cockpit/mission-context";
import { AgentList } from "./AgentList";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  constructor() { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}

const NOW = Date.parse("2030-01-01T12:00:00Z"), at = (ms: number) => new Date(NOW + ms).toISOString();
const COMPUTERS = ["m1", "m2", "m3"], PROJECTS = ["weather", "notes", "atlas", "kite"], AGENTS = Array.from({ length: 32 }, (_, i) => i);
const computerOf = (i: number) => COMPUTERS[i % 3]!;
/** The hub's row of Agent `i`, as it stands after `patch`. */
const row = (i: number, patch: Record<string, unknown> = {}) => {
  const project = `/code/${PROJECTS[i % 4]}`;
  return { id: `s${i}`, row: { s: { machine_id: computerOf(i), session_id: `s${i}`, title: `Task ${i}`, cwd: project, repo_root: project, agent: "claude", status: "working", state: "working", started_at: at(-3_600_000 - i * 1000), updated_at: at(-i * 100), ...patch }, f: { state: "working", project } } };
};
const kept = new Map<string, ReturnType<typeof row>>();
const digests = new Map<string, number>();
const rowsOf = (mid: string) => AGENTS.filter((i) => computerOf(i) === mid).map((i) => kept.get(`s${i}`)!);

let host: HTMLDivElement, root: Root, seq = 1;
const settle = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
/** One change of each of these Agents' rows, as the hub sends a burst: a frame per computer, all before the page draws. */
const push = async (agents: readonly number[], patch: Record<string, unknown>) => {
  const frames = new Map<string, ReturnType<typeof row>[]>();
  for (const i of agents) {
    const next = row(i, patch);
    kept.set(next.id, next);
    frames.set(computerOf(i), [...frames.get(computerOf(i)) ?? [], next]);
  }
  await act(async () => {
    for (const [scope, rows] of frames) {
      const base = digests.get(scope)!;
      digests.set(scope, base + 1);
      Socket.last.push({ type: "rows", kind: "session", scope, base: `${base}`, digest: `${base + 1}`, rows, event_seq: ++seq });
    }
  });
  await settle(150);
};
const zero = () => { drawn.rows.clear(); drawn.groups.clear(); drawn.asks = 0; };
/** The group of a folder on a computer, as the list marks it. */
const group = (computer: string, folder: string) => [...host.querySelectorAll<HTMLElement>("[data-session-group]")].find((g) => g.dataset.sessionGroup!.includes(JSON.stringify([computer, folder])))!;

/** Reads the questions from the mission, as the card over the message box does. */
function Asked() {
  const needs = useMissionPart((mission) => mission.needs);
  drawn.asks++;
  return <p data-asked>{needs.map(({ action }) => action.id).join()}</p>;
}

beforeEach(async () => {
  vi.useFakeTimers({ now: NOW });
  localStorage.clear();
  setToken("tok");
  for (const i of AGENTS) kept.set(`s${i}`, row(i));
  for (const mid of COMPUTERS) digests.set(mid, 1);
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const url = new URL(path, "http://hub");
    if (url.pathname === "/api/v1/machines") return Response.json({ machines: COMPUTERS.map((id) => ({ id, name: id, online: true })) });
    if (url.pathname !== "/api/v1/rows") return Response.json({});
    return Response.json({ event_stream: "s", event_seq: 1, sets: url.searchParams.getAll("set").map((name) => {
      const [kind, scope] = name.split("/") as [string, string];
      return { kind, scope, digest: `${digests.get(scope)}`, rows: rowsOf(scope) };
    }) });
  }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => { root.render(<MissionProvider><AgentList activeKey="" go={() => () => {}} /><Asked /></MissionProvider>); });
  connect();
  Socket.last.onopen?.();
  await act(async () => {
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_hierarchy", "sessions_agents_only", "rows_v1"], event_stream: "s", event_seq: 1, resumed: false,
      rows: { sets: COMPUTERS.map((scope) => ({ kind: "session", scope, digest: "1" })), legacy: ["todo", "decision", "pairing"] } });
  });
  await settle(2_000);
  await act(() => vi.dynamicImportSettled());
  await settle(200);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("32 Agents at work", () => {
  it("draws only the Agent whose row came, and no heading but its own and its computers'", async () => {
    expect(host.querySelectorAll("[data-sidebar-session]")).toHaveLength(32);
    zero();
    for (let n = 1; n <= 10; n++) await push([5], { updated_at: at(n * 1000) });
    expect(Object.fromEntries(drawn.rows)).toEqual({ s5: 10 });
    // one of the twelve projects: the computers' three headings are all that stand over it and beside it
    const projects = [...drawn.groups].filter(([key]) => !COMPUTERS.includes(key));
    expect(projects).toEqual([[expect.stringContaining("/code/notes"), 10]]);
  });

  it("draws each row once when all of them change in one frame", async () => {
    zero();
    await push(AGENTS, { updated_at: at(1_000) });
    expect(drawn.rows.size).toBe(32);
    expect([...drawn.rows.values()].every((n) => n === 1)).toBe(true);
  });

  it("still says in a folded heading what its Agents come to: one that asks, and one more", async () => {
    const notes = () => group("m3", "/code/notes");
    await act(async () => { notes().querySelector<HTMLButtonElement>("[data-group-heading]")!.click(); });
    await settle(500);
    expect(notes().dataset.groupOpen).toBe("false");
    expect(notes().querySelector("[data-group-asks]")).toBeNull();
    await push([5], { state: "needs_you", status: "blocked" });
    expect(notes().querySelector("[data-group-asks]")).not.toBeNull();
    await push([5], { state: "working", status: "working" });
    expect(notes().querySelector("[data-group-asks]")).toBeNull();
  });

  it("hands the card the same questions while others work, and new ones when they change", async () => {
    await act(async () => { Socket.last.push({ type: "interaction", event_seq: ++seq, interaction: { id: "ix1", machine_id: "m2", session_id: "s1", kind: "permission", created_at: at(0), tool_name: "Bash", tool_input: { command: "ls" } } }); });
    await settle(500);
    expect(host.querySelector("[data-asked]")!.textContent).toBe("ix1");
    zero();
    for (let n = 1; n <= 10; n++) await push([(n % 30) + 2], { updated_at: at(n * 1000) });
    expect(drawn.asks).toBe(0);
    await act(async () => { Socket.last.push({ type: "interaction_resolved", event_seq: ++seq, id: "ix1" }); });
    await settle(2_000);
    expect(host.querySelector("[data-asked]")!.textContent).toBe("");
  });

  it("updates a large open folder's amber mark and working tooltip on push without redrawing sibling folders", async () => {
    // Move 14 agents on m1 into /code/weather (14 > 12) while keeping the other projects untouched.
    const moved = Array.from({ length: 14 }, (_, idx) => {
      const id = `big${idx}`;
      return { id, row: { s: { machine_id: "m1", session_id: id, title: `Big ${idx}`, cwd: "/code/weather", repo_root: "/code/weather", agent: "claude", status: "working", state: "working", started_at: at(-7_200_000 - idx * 1000), updated_at: at(-idx * 100) }, f: { state: "working", project: "/code/weather" } } };
    });
    const weather = () => group("m1", "/code/weather");
    await act(async () => {
      const base = digests.get("m1")!;
      digests.set("m1", base + 1);
      Socket.last.push({ type: "rows", kind: "session", scope: "m1", base: `${base}`, digest: `${base + 1}`, rows: [...rowsOf("m1"), ...moved], event_seq: ++seq });
    });
    await settle(150);
    const total = weather().querySelectorAll("[data-sidebar-session]").length;
    expect(total).toBeGreaterThan(12);
    expect(weather().querySelector("[data-group-asks]")).toBeNull();
    expect(weather().querySelector<HTMLButtonElement>("[data-group-heading]")!.title).toContain(`${total} 个工作中`);

    zero();
    const asked = { ...moved[13]!, row: { ...moved[13]!.row, s: { ...moved[13]!.row.s, state: "needs_you", status: "blocked" }, f: { state: "needs_you", project: "/code/weather" } } };
    await act(async () => {
      const base = digests.get("m1")!;
      digests.set("m1", base + 1);
      Socket.last.push({ type: "rows", kind: "session", scope: "m1", base: `${base}`, digest: `${base + 1}`, rows: [asked], event_seq: ++seq });
    });
    await settle(150);
    expect(weather().querySelector("[data-group-asks]")).not.toBeNull();
    expect(weather().querySelector<HTMLButtonElement>("[data-group-heading]")!.title).toContain(`${total - 1} 个工作中`);
    expect([...drawn.rows.keys()]).toEqual(["big13"]);
    expect([...drawn.groups].filter(([key]) => !COMPUTERS.includes(key))).toEqual([[expect.stringContaining("/code/weather"), 1]]);

    // Subsequent pushes on a row in the large open folder still redraw only that row (once) and its own heading.
    zero();
    await act(async () => {
      const base = digests.get("m1")!;
      digests.set("m1", base + 1);
      Socket.last.push({ type: "rows", kind: "session", scope: "m1", base: `${base}`, digest: `${base + 1}`, rows: [{ ...asked, row: { ...asked.row, s: { ...asked.row.s, updated_at: at(5_000) } } }], event_seq: ++seq });
    });
    await settle(150);
    expect(Object.fromEntries(drawn.rows)).toEqual({ big13: 1 });
    expect([...drawn.groups].filter(([key]) => !COMPUTERS.includes(key))).toEqual([[expect.stringContaining("/code/weather"), 1]]);
  });
});
