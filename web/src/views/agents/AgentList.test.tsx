// @vitest-environment jsdom
// The sidebar's Agents: everybody by name, in groups that fold, by folder or by time; each where they were whatever they do, and nobody
// gone under the eyes.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: query.includes("reduced-motion"), media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { NO_PINS } from "../../lib/pins";
import { setAllFolded } from "../../lib/sidebar-api";
import { refresh, reset, upsertSession } from "../../lib/store";
import { set } from "../../lib/store-state";
import type { Machine, Session } from "../../lib/types";
import { AgentList } from "./AgentList";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = Date.parse("2026-12-25T12:00:00Z"), HOUR = 3600_000;
const ago = (hours: number) => new Date(NOW - hours * HOUR).toISOString();
const TREE = "/home/u/.herdr/worktrees/app/task-todo-3b6a20ef2c364344";
const agent = (id: string, over: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: id, title: `Agent ${id}`, cwd: TREE, repo_root: "/work/app", branch: "task/todo_3b6a20ef2c364344", status: "idle", state: "idle", started_at: ago(5), updated_at: ago(1), ...over });
const DEV: Machine = { id: "m1", name: "Dev box", online: true }, LAP: Machine = { id: "m2", name: "Laptop", online: true };

let host: HTMLDivElement, root: Root, open = "";
const go = vi.fn(() => (e: React.MouseEvent) => { e.preventDefault(); });
const draw = () => act(async () => { root.render(<AgentList activeKey={open} go={go} />); });
const show = async (sessions: Session[], over: object = {}) => {
  const by: Record<string, Session[]> = {};
  for (const s of sessions) (by[s.machine_id] ??= []).push(s);
  act(() => set({ loaded: true, conn: "online", machines: [DEV], sessions: by, ...over }));
  await draw();
};
/** The list as it reads: headings (## of a computer) with how many are under them, a folded one with "…", rows by name, and lines in brackets. */
const read = () => [...host.querySelectorAll<HTMLElement>("[data-sidebar-agents] :is([data-sidebar-session], button[aria-expanded]:not([data-row-menu]))")].filter((el) => !el.closest("[inert]")).map((el) => {
  const name = el.querySelector(".truncate")!.textContent!, n = el.querySelector(".tabular-nums > [aria-hidden]")?.textContent ?? el.querySelector("[aria-hidden]:not(svg):not(.status-mark)")?.textContent;
  return el.matches("a") ? name.replace("Agent ", "") : !el.matches("[data-group-heading]") ? `[${el.textContent}]` : `${el.closest("section")!.matches("[data-session-computer]") ? "##" : "#"} ${[name, n].filter(Boolean).join(" ")}${el.ariaExpanded === "true" ? "" : " …"}`;
});
const row = (id: string) => host.querySelector<HTMLAnchorElement>(`[data-sidebar-session-key$="/${id}"]`)!;
/** A fold takes its time to close, and then nothing of it is left. */
const settle = () => act(async () => { vi.advanceTimersByTime(500); });
const press = async (label: string) => { await act(async () => { [...host.querySelectorAll<HTMLButtonElement>("[data-sidebar-agents] button")].find((b) => b.querySelector(".truncate")?.textContent === label)!.click(); }); await settle(); };
/** The menu over the list, opened: its rows. */
const options = async () => {
  await act(async () => { host.querySelector<HTMLButtonElement>("[data-agents-view] [aria-haspopup=menu]")!.click(); });
  return [...document.querySelectorAll<HTMLButtonElement>("[role=menu] [role^=menuitem]")];
};
const choose = async (option: string) => { const row = (await options()).find((b) => b.textContent === option)!; await act(async () => { row.click(); }); await settle(); };
/** The page loads anew: only what this browser keeps is left, until the hub has answered. */
const start = async () => {
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  act(() => root.unmount());
  reset();
  localStorage.setItem("persona.token", "tok");
  root = createRoot(host);
  act(() => set({ loaded: false, sessions: {}, machines: [] }));
  await draw();
};
const reload = async (sessions: Session[], over: object = {}) => { await start(); await show(sessions, over); };
const push = (s: Session) => act(async () => { upsertSession(s); });
const pass = (hours: number) => act(async () => { vi.setSystemTime(Date.now() + hours * HOUR); vi.advanceTimersByTime(60_000); });

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval", "performance", "requestAnimationFrame", "cancelAnimationFrame"] });
  localStorage.clear();
  localStorage.setItem("persona.token", "tok");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  open = "";
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("who is in it, and where", () => {
  it("is everybody by name under their project, the one started last first; no id, folder or branch names anything", async () => {
    await show([agent("1", { started_at: ago(9) }), agent("2", { cwd: "/work/app/web" }), agent("n", { repo_root: undefined, cwd: "/notes/plan", started_at: ago(7) }), agent("untitled", { title: "", started_at: ago(10) })]);
    expect(read()).toEqual(["# app 3", "2", "1", "app", "# plan 1", "n"]);
    expect(host.textContent).not.toMatch(/3b6a20|worktrees|task\//);
    expect(row("1").getAttribute("href")).toBe("/s/m1/1");
    // all there is to know is in its tip
    expect(row("1").title.split("\n")).toEqual(["Agent 1", "app"]);
  });

  it("moves nobody when an Agent works, asks, ends or is opened, and has a new one first in its project", async () => {
    await show([agent("1", { started_at: ago(9) }), agent("2", { started_at: ago(8) }), agent("n", { repo_root: "/work/notes", started_at: ago(7) })]);
    const order = ["# app 2", "2", "1", "# notes 1", "n"];
    expect(read()).toEqual(order);
    for (const state of ["working", "needs_you", "unread", "idle"] as const) {
      await push(agent("1", { started_at: ago(9), state, status: state, updated_at: ago(0) }));
      expect([state, read()]).toEqual([state, order]);
    }
    open = "s:m1/1";
    await draw();
    expect(read()).toEqual(order);
    expect(row("1").getAttribute("aria-current")).toBe("page");
    await push(agent("3", { started_at: ago(0) }));
    expect(read()).toEqual(["# app 3", "3", "2", "1", "# notes 1", "n"]);
  });

  it("has a heading for each computer only where the Agents are on several, and tells two folders of one name apart", async () => {
    await show([agent("1"), agent("2", { repo_root: "/data/src/app", started_at: ago(6) })]);
    expect(read()).toEqual(["# app · src 1", "2", "# app · work 1", "1"]);
    await show([agent("1"), agent("2", { machine_id: "m2", started_at: ago(6) })], { machines: [LAP, DEV] });
    expect(read()).toEqual(["## Laptop 1", "# app 1", "2", "## Dev box 1", "# app 1", "1"]);
    expect(row("2").title.split("\n")[1]).toBe("Laptop · app");
  });

  it("has a computer that is out of reach folded, until the owner opens it", async () => {
    const rows = [agent("1"), agent("2", { machine_id: "m2" })], machines = [DEV, { ...LAP, online: false }];
    await show(rows, { machines });
    expect(read()).toEqual(["## Dev box 1", "# app 1", "1", "## Laptop …"]);
    const said = () => [...host.querySelectorAll("section[data-session-computer] > h2")].map((el) => el.textContent);
    expect(said()).toEqual([expect.stringContaining(t("sidebar.online")), expect.stringContaining(t("sidebar.offline"))]);
    await press("Laptop");
    expect(read()).toEqual(["## Dev box 1", "# app 1", "1", "## Laptop", "# app 1", "2"]);
    expect(row("2").querySelector(".sr-only")!.textContent).toBe(t("sidebar.offline"));
    await reload(rows, { machines });
    expect(read().slice(-3)).toEqual(["## Laptop", "# app 1", "2"]);
  });

  it("draws a computer as what it is and says whether it is there, or since when it is not, and a folder open only while it is", async () => {
    const machines = [{ ...DEV, os: "linux" }, { ...LAP, os: "darwin", system: { model: "Mac mini" }, online: false, last_seen: new Date(NOW - 3 * HOUR).toISOString() }];
    await show([agent("1"), agent("2", { machine_id: "m2" })], { machines });
    const heads = () => [...host.querySelectorAll<HTMLElement>("[data-group-heading]")].filter((el) => !el.closest("[inert]")).map((el) => [el.querySelector("svg")!.dataset.icon, el.querySelector("svg")!.dataset.folder, el.querySelector<HTMLElement>("[data-reach]")?.dataset.reach, el.querySelector("[data-gone]")?.firstChild?.textContent].filter(Boolean).join(" "));
    expect(heads()).toEqual(["server here", "folder open", `macMini away ${t("sidebar.offline")} · ${t("lib-format.hours", { h: 3 })}`]);
    await press("app");
    expect(heads()[1]).toBe("folder shut");
    // while the hub is away nobody knows
    act(() => set({ conn: "connecting" }));
    expect(heads().map((said) => said.split(" ")[0])).toEqual(["server", "folder", "macMini"]);
    expect(host.querySelector("[data-reach], [data-gone]")).toBeNull();
  });

  it("moves nothing when a computer is out of reach for a moment, as with each release and each new version of its node", async () => {
    const rows = [agent("1"), agent("2", { machine_id: "m2" })];
    await show(rows, { machines: [DEV, LAP] });
    const list = read();
    const last_seen = new Date(NOW).toISOString();
    for (const online of [false, true]) {
      await act(async () => { set({ machines: [{ ...DEV, online, last_seen }, LAP] }); });
      await settle();
      expect(read()).toEqual(list);
    }
    // a release loads the page anew before the computers are back
    await reload(rows, { machines: [{ ...DEV, online: false, last_seen }, { ...LAP, online: false, last_seen }] });
    expect(read()).toEqual(list);
    // one that was gone on the page before too starts folded, and opens once it is there
    await reload(rows, { machines: [DEV, { ...LAP, online: false }] });
    expect(read()).toEqual([...list.slice(0, 3), "## Laptop …"]);
    await act(async () => { set({ machines: [DEV, LAP] }); });
    expect(read()).toEqual(list);
  });

  it("has a supervisor only while it asks the owner something", async () => {
    await show([agent("1"), agent("lead", { todo_role: "leader", started_at: ago(4) })]);
    expect(read()).toEqual(["# app 1", "1"]);
    await push(agent("lead", { todo_role: "leader", state: "needs_you", status: "needs_you", started_at: ago(4) }));
    expect(read()).toEqual(["# app 2", "lead", "1"]);
    await choose("按时间");
    expect(read()).toEqual(["# 进行中 1", "lead", "# 今天 1", "1"]);
  });
});

it("lifts pins out of their folders in pin order and returns an unpinned Agent to its folder", async () => {
  const rows = [
    agent("desk"),
    agent("laptop", { machine_id: "m2", repo_root: "/work/notes", started_at: ago(5) }),
    agent("later-folder", { machine_id: "m2", repo_root: "/work/notes", started_at: ago(7) }),
    agent("earlier-folder", { machine_id: "m2" }),
  ];
  await show(rows, { machines: [DEV, LAP], pins: { spaces: [], sessions: ["m2/later-folder", "m1/desk"] } });
  expect(read()).toEqual(["later-folder", "desk", "## Laptop 2", "# app 1", "earlier-folder", "# notes 1", "laptop"]);
  expect(row("later-folder").closest("section")).toBeNull();

  await act(async () => set({ pins: { spaces: [], sessions: ["m2/later-folder"] } }));
  const order = ["later-folder", "## Dev box 1", "# app 1", "desk", "## Laptop 2", "# app 1", "earlier-folder", "# notes 1", "laptop"];
  expect(read()).toEqual(order);
  expect(host.querySelectorAll('[data-sidebar-session-key="m2/later-folder"]')).toHaveLength(1);
  row("later-folder").focus();
  await act(async () => set({ pins: { spaces: [], sessions: [] } }));
  expect(read()).toEqual(["## Dev box 1", "# app 1", "desk", "## Laptop 3", "# app 1", "earlier-folder", "# notes 2", "laptop", "later-folder"]);
  expect(row("later-folder").closest("section")?.ariaLabel).toBe("notes");
});

const pinFromKeyboard = async (id: string) => {
  await act(async () => {
    row(id).focus();
    row(id).dispatchEvent(new KeyboardEvent("keydown", { key: "F10", shiftKey: true, bubbles: true }));
    await vi.dynamicImportSettled();
  });
  const menu = document.querySelector<HTMLElement>("[role=menu]")!;
  await act(async () => { menu.dispatchEvent(new KeyboardEvent("keydown", { key: "p", bubbles: true })); });
};

it.each([false, true])("keeps keyboard focus after a pin and unpin with an active session: %s", async (active) => {
  if (active) open = "s:m2/moved";
  await show([agent("desk"), agent("moved", { machine_id: "m2", repo_root: "/work/notes" }),
    agent("stay", { machine_id: "m2", repo_root: "/work/notes" })], { machines: [DEV, LAP], pins: NO_PINS });

  await pinFromKeyboard("moved");
  expect(document.activeElement).toBe(row("moved"));
  expect(read()[0]).toBe("moved");
  const notes = host.querySelector<HTMLButtonElement>('section[aria-label="notes"] [data-group-heading]')!;
  await act(async () => notes.click());
  await pinFromKeyboard("moved");
  expect(read().find((line) => line.startsWith("# notes"))).toBe("# notes 2 …");
  if (active) {
    expect(document.activeElement?.getAttribute("data-sidebar-session-key")).toBe("m2/moved");
    expect(document.activeElement?.getAttribute("aria-current")).toBe("page");
    expect(document.activeElement?.closest("[inert]")).toBeNull();
  } else {
    expect(document.activeElement).toBe(notes);
    expect(notes.ariaExpanded).toBe("false");
  }
});

it.each([
  { pinned: false, folded: false, earlier: false },
  { pinned: true, folded: false, earlier: false },
  { pinned: true, folded: true, earlier: false },
  { pinned: false, folded: false, earlier: true },
])("returns focus to the original row on pin rollback (pinned: $pinned, folded: $folded, Earlier expanded: $earlier)", async ({ pinned, folded, earlier }) => {
  let finish!: (response: Response) => void;
  const saving = new Promise<Response>((resolve) => { finish = resolve; });
  vi.stubGlobal("fetch", vi.fn((url: string, request?: RequestInit) =>
    url.endsWith("/pins") && request?.method === "PUT" ? saving : Promise.resolve(Response.json({}))));
  const rows = [agent("stay"), agent("moved")];
  if (earlier) rows.push(agent("old", { updated_at: ago(50) }));
  await show(rows, { pins: pinned ? { spaces: [], sessions: ["m1/moved"] } : NO_PINS });
  const location = () => row("moved")?.closest("section")?.ariaLabel ?? null;
  expect(location()).toBe(pinned ? null : "app");
  const heading = host.querySelector('[data-group-heading]');
  if (folded) await press("app");
  if (earlier) await press(t("sidebar.earlier"));
  await pinFromKeyboard("moved");
  expect(location()).toBe(pinned && !folded ? "app" : null);
  expect(document.activeElement).toBe(folded ? heading : row("moved"));

  const groups = host.querySelector("[data-sidebar-agent-groups]")!;
  const hover = vi.spyOn(groups, "matches").mockImplementation((selector) => selector === ":hover");
  await act(async () => finish(Response.json({ error: "busy" }, { status: 503 })));
  hover.mockRestore();
  expect(location()).toBe(pinned ? null : "app");
  expect(document.activeElement).toBe(row("moved"));
  if (earlier) expect(read()).toEqual(["# app 2", "moved", "stay", "[更早1]", "old"]);
});

it("keeps a watched folder steady when a pin changes on another computer", async () => {
  await show([agent("aging", { updated_at: ago(23) }), agent("stay"), agent("remote", { machine_id: "m2" })],
    { machines: [DEV, LAP], pins: NO_PINS });
  row("aging").focus();
  await pass(2);
  expect(read()).toContain("aging");
  await act(async () => set({ pins: { spaces: [], sessions: ["m2/remote"] } }));
  expect(read()).toEqual(["remote", "## Dev box 2", "# app 2", "aging", "stay"]);
  expect(document.activeElement).toBe(row("aging"));
});

it("replaces a cached last pin when a cold refresh receives an empty pin list", async () => {
  const rows = [agent("desk"), agent("cached", { machine_id: "m2" })];
  const machines = [DEV, LAP];
  await show(rows, { machines, pins: { spaces: [], sessions: ["m2/cached"] } });
  await start();
  expect(read()[0]).toBe("cached");
  await pinFromKeyboard("cached");
  const menuItems = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
  expect(menuItems.find((item) => item.textContent?.startsWith(t("agentmenus.pin")))?.disabled).toBe(true);

  const fetch = vi.fn(async (url: string) => {
    if (url.endsWith("/pins")) return Response.json({ spaces: [], sessions: [] });
    if (url.endsWith("/sessions")) return Response.json({ sessions: rows });
    if (url.endsWith("/machines")) return Response.json({ machines });
    return Response.json({});
  });
  vi.stubGlobal("fetch", fetch);
  await act(async () => { await refresh(); });
  expect(fetch.mock.calls.some(([url]) => url.endsWith("/pins"))).toBe(true);
  expect(read()).toEqual(["## Dev box 1", "# app 1", "desk", "## Laptop 1", "# app 1", "cached"]);
});

describe("a group", () => {
  const two = [agent("1"), agent("2", { started_at: ago(6) }), agent("n", { repo_root: "/work/notes" })];

  it("folds with one press on its heading, and stays folded while new Agents come and after a reload", async () => {
    await show(two);
    await press("app");
    expect(read()).toEqual(["# app 2 …", "# notes 1", "n"]);
    // nothing of it is there any more, so it costs nothing either
    expect(row("1")).toBeNull();
    await push(agent("3", { state: "working", status: "working" }));
    expect(read()).toEqual(["# app 3 …", "# notes 1", "n"]);
    await reload([...two, agent("4")]);
    expect(read()).toEqual(["# app 3 …", "# notes 1", "n"]);
    await press("app");
    expect(read()).toEqual(["# app 3", "1", "4", "2", "# notes 1", "n"]);
  });

  it("stands as the owner left it before the column was names alone", async () => {
    localStorage.setItem('fold:sessions-by:runtime:group:directory:["m1","/work/app"]', "1");
    localStorage.setItem("fold:sessions-by:runtime:group:computer:m2", "1");
    await show([...two, agent("l", { machine_id: "m2" })], { machines: [DEV, LAP] });
    expect(read()).toEqual(["## Dev box 3", "# app 2 …", "# notes 1", "n", "## Laptop 1 …"]);
  });

  it("keeps the row of the open conversation in sight when it is folded, and does not open for it", async () => {
    await show(two);
    await press("app");
    open = "s:m1/2";
    await draw();
    // at once and at its full height, so that it can be scrolled to
    expect(read()).toEqual(["# app 2 …", "2", "# notes 1", "n"]);
    expect([row("2").getAttribute("aria-current"), row("2").closest<HTMLElement>(".grid")!.style.gridTemplateRows]).toEqual(["page", "1fr"]);
    open = "s:m1/1";
    await draw();
    expect(read()).toEqual(["# app 2 …", "1", "# notes 1", "n"]);
    open = "persona";
    await draw();
    await settle();
    expect(read()).toEqual(["# app 2 …", "# notes 1", "n"]);
    // and one that nobody had in sight comes with its folder
    await push(agent("old", { started_at: ago(90), updated_at: ago(50) }));
    open = "s:m1/old";
    await draw();
    await settle();
    expect(read()).toEqual(["# app 3 …", "old", "# notes 1", "n"]);
  });

  it("says on its heading that somebody in it asks the owner, only while their own mark is not in sight", async () => {
    await show([agent("1", { state: "needs_you", status: "needs_you" }), agent("l", { machine_id: "m2" })], { machines: [DEV, LAP] });
    const said = () => [...host.querySelectorAll("[data-group-asks]")].filter((el) => !el.closest("[inert]")).map((el) => `${el.closest("section")!.ariaLabel}: ${el.textContent}`);
    expect(said()).toEqual([]);
    await press("app");
    expect(said()).toEqual(["app: 1 个 Agent 在等你"]);
    await press("Dev box");
    expect(said()).toEqual(["Dev box: 1 个 Agent 在等你"]);
  });

  it("keeps the quiet amber mark on a large open folder (n > 12) and reports working counts in its heading tooltip without moving rows", async () => {
    const asks = new Set([4, 31]), works = new Set([0, 3, 6, 8, 10, 13, 16, 18, 20, 23, 26, 29, 32, 35, 38]);
    const forty = Array.from({ length: 40 }, (_, i) => agent(String(i).padStart(2, "0"), {
      started_at: ago(1 + i / 100),
      ...(asks.has(i) ? { state: "needs_you" as const, status: "needs_you" as const }
        : works.has(i) ? { state: "working" as const, status: "working" as const }
        : { updated_at: ago(2 + i / 100) }),
    }));
    const small = Array.from({ length: 12 }, (_, i) => agent(`s${i}`, {
      repo_root: "/work/notes",
      started_at: ago(1 + i / 100),
      ...(i === 0 ? { state: "needs_you" as const, status: "needs_you" as const }
        : i <= 3 ? { state: "working" as const, status: "working" as const }
        : i === 4 ? { state: "working" as const, status: "working" as const, background_waiting: true }
        : i === 5 ? { background_working: true }
        : {}),
    }));
    await show([...forty, ...small, agent("m", { machine_id: "m2" })], { machines: [DEV, LAP] });
    const said = () => [...host.querySelectorAll("[data-group-asks]")].filter((el) => !el.closest("[inert]")).map((el) => `${el.closest("section")!.ariaLabel}: ${el.textContent}`);
    // Only the large open folder (23 visible rows > 12) carries the open amber mark; neither the small open folder (12) nor the open computer duplicates it.
    expect(said()).toEqual(["app: 2 个 Agent 在等你"]);
    const headingOf = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("[data-group-heading]")].find((b) => b.closest("section")!.ariaLabel === label)!;
    expect(headingOf("app").title.split("\n")).toEqual(["app", "23 个 Agent · 15 个工作中 · 更早 17", "2 个 Agent 在等你"]);
    expect(headingOf("app").querySelector(".tabular-nums .sr-only")!.textContent).toBe("23 个 Agent · 15 个工作中 · 更早 17");
    // notes: 3 working + 1 background_working (moves) = 4 working; background_waiting (clock) and needs_you are excluded.
    expect(headingOf("notes").title.split("\n")).toEqual(["notes", "12 个 Agent · 4 个工作中", "1 个 Agent 在等你"]);
    expect(headingOf("Dev box").title.split("\n")).toEqual(["Dev box", "35 个 Agent · 19 个工作中", "3 个 Agent 在等你"]);
    // Row order stays stable when a waiting agent resolves back to working.
    const beforeOrder = read();
    await push(agent("31", { started_at: ago(1 + 31 / 100), state: "working", status: "working" }));
    expect(read()).toEqual(beforeOrder);
    expect(said()).toEqual(["app: 1 个 Agent 在等你"]);
    expect(headingOf("app").title.split("\n")).toEqual(["app", "23 个 Agent · 16 个工作中 · 更早 17", "1 个 Agent 在等你"]);
    // Disconnected hub stops claiming active work.
    act(() => set({ conn: "connecting" }));
    expect(headingOf("app").title.split("\n")).toEqual(["app", "23 个 Agent · 更早 17"]);
    expect(said()).toEqual([]);
  });

  it("is folded and opened with all the others by one button and by the keys, those too that stand in a folded one", async () => {
    await show([...two, agent("l", { machine_id: "m2" })], { machines: [DEV, LAP] });
    const all = () => host.querySelector<HTMLButtonElement>("[data-fold-all] button")!, whole = ["## Dev box 3", "# app 2", "1", "2", "# notes 1", "n", "## Laptop 1", "# app 1", "l"];
    expect(all().ariaLabel).toBe("全部折叠");
    await act(async () => { all().click(); });
    await settle();
    expect(read()).toEqual(["## Dev box 3 …", "## Laptop 1 …"]);
    await press("Dev box");
    expect(read()).toEqual(["## Dev box 3", "# app 2 …", "# notes 1 …", "## Laptop 1 …"]);
    // the keys that fold every group of the sidebar and open it (lib/use-shortcuts.ts)
    await act(async () => { setAllFolded(true); });
    await settle();
    expect(all().ariaLabel).toBe("全部展开");
    await act(async () => { all().click(); });
    expect(read()).toEqual(whole);
    await act(async () => { setAllFolded(true); });
    await act(async () => { setAllFolded(false); });
    expect(read()).toEqual(whole);
    // folded by hand one after the other: what is open inside them is not in sight, and the button still changes what is
    await press("Dev box");
    expect(all().ariaLabel).toBe("全部折叠");
    await press("Laptop");
    expect(all().ariaLabel).toBe("全部展开");
    await act(async () => { all().click(); });
    expect(read()).toEqual(whole);
    // the focus does not go away with the row it was on
    row("n").focus();
    await act(async () => { setAllFolded(true); });
    await settle();
    expect(document.activeElement!.querySelector(".truncate")!.textContent).toBe("Dev box");
  });

  it("draws a hundred of its Agents, more when asked, and always the one that is open", async () => {
    // all at work: a crowded folder keeps only the last few of those that only did something within the day
    await show(Array.from({ length: 250 }, (_, i) => agent(String(i).padStart(3, "0"), { started_at: ago(5 + i / 100), state: "working", status: "working" })));
    const drawn = () => host.querySelectorAll("[data-sidebar-session]").length, more = () => [...host.querySelectorAll<HTMLButtonElement>("[data-sidebar-agents] button:not([aria-expanded])")];
    expect([drawn(), more()[0]!.textContent]).toEqual([100, "加载更多150"]);
    await act(async () => { more()[0]!.click(); });
    expect(drawn()).toBe(200);
    open = "s:m1/230";
    await draw();
    expect([drawn(), more()[0]!.textContent]).toEqual([231, "加载更多19"]);
  });
});

describe("by time", () => {
  const day = [agent("w", { state: "working", status: "working", started_at: ago(9) }), agent("1", { updated_at: ago(2) }), agent("2", { machine_id: "m2", updated_at: ago(1) }), agent("y", { updated_at: ago(26) }), agent("d", { updated_at: ago(80) }), agent("old", { updated_at: ago(900) })];

  it("is one press away and one press back, and is what this browser shows from then on", async () => {
    await show(day, { machines: [DEV, LAP] });
    // a menu, always in sight, and no switch in the column (the owner, 2026-12-25)
    const more = host.querySelector<HTMLButtonElement>("[data-agents-view] [aria-haspopup=menu]")!;
    expect([more.ariaLabel, host.querySelector("[role=radio]")]).toEqual(["Agent 列表选项", null]);
    expect((await options()).map((b) => [b.textContent, b.getAttribute("role"), b.getAttribute("aria-checked")])).toEqual([["按目录", "menuitemradio", "true"], ["按时间", "menuitemradio", "false"]]);
    await act(async () => { more.click(); });
    await settle();
    await choose("按时间");
    const list = ["# 进行中 1", "w", "# 今天 2", "2", "1", "# 昨天 1", "y", "# 近 7 天 1 …", "# 更早 1 …"];
    expect(read()).toEqual(list);
    expect(localStorage.getItem("persona.agentsByTime")).toBe("1");
    await reload(day, { machines: [DEV, LAP] });
    expect(read()).toEqual(list);
    const scroller = host.querySelector("[data-row-scroller]")!;
    scroller.scrollTop = 300;
    await choose("按目录");
    expect([read()[0], scroller.scrollTop]).toEqual(["## Dev box 2", 0]);
    expect(localStorage.getItem("persona.agentsByTime")).toBe("0");
  });

  it("holds the words only a screen reader hears, which otherwise reach below the window and let the whole page scroll", async () => {
    await show(day, { machines: [DEV, LAP] });
    expect(host.querySelector(".sr-only")!.closest("[data-row-scroller]")!.classList).toContain("relative");
  });

  it("has the way to the archived Agents in the menu too, where the hub keeps some", async () => {
    await show([agent("1")], { features: ["agent_session_archives"] });
    await choose("已归档的 Agent");
    expect(location.pathname).toContain("archive");
    expect(document.querySelector("[role=menu]")).toBeNull();
    act(() => { history.replaceState(null, "", "/"); });
  });

  it("has the pinned ones where they belong from the first frame on, before the hub has named them", async () => {
    const active = agent("other", { machine_id: "m2", state: "working", status: "working" });
    const rows = [...day, active];
    await show(rows, { machines: [DEV, LAP], pins: { spaces: [], sessions: ["m1/old", "m1/w"] } });
    await choose("按时间");
    const list = ["old", "w", "# 进行中 1", "other", "# 今天 2", "2", "1", "# 昨天 1", "y", "# 近 7 天 1 …"];
    expect(read()).toEqual(list);
    await reload(rows);
    expect(read()).toEqual(list);
    act(() => set({ pins: { spaces: [], sessions: [] } }));
    expect(read()).toEqual(["# 进行中 2", "other", "w", ...list.slice(4), "# 更早 1 …"]);
  });

  it("folds each time by itself, apart from the folders, and keeps that too", async () => {
    localStorage.setItem("persona.agentsByTime", "1");
    await show(day);
    await press("今天");
    await press("更早");
    const list = ["# 进行中 1", "w", "# 今天 2 …", "# 昨天 1", "y", "# 近 7 天 1 …", "# 更早 1", "old"];
    expect(read()).toEqual(list);
    await reload(day);
    expect(read()).toEqual(list);
    await choose("按目录");
    expect(read().filter((line) => line.startsWith("#")).some((line) => line.endsWith("…"))).toBe(false);
  });

  it("moves an Agent when it starts or comes to rest, but nobody while somebody is at the list", async () => {
    localStorage.setItem("persona.agentsByTime", "1");
    await show(day.slice(0, 2));
    row("1").focus();
    await push(agent("1", { state: "working", status: "working", updated_at: ago(0) }));
    await push(agent("w", { started_at: ago(9), updated_at: ago(0) }));
    expect(read()).toEqual(["# 进行中 1", "w", "# 今天 1", "1"]);
    row("1").blur();
    await pass(0);
    expect(read()).toEqual(["# 进行中 1", "1", "# 今天 1", "w"]);
  });
});

describe("who is out of sight", () => {
  const old = (id: string, over: Partial<Session> = {}) => agent(id, { started_at: ago(90), updated_at: ago(50), ...over });

  it("is one line at the end of a project, and one for the projects nobody was in today", async () => {
    await show([agent("1"), old("2"), old("3", { started_at: ago(80) }), old("n", { repo_root: "/work/notes" }), old("s", { repo_root: "/work/site", started_at: ago(70) })]);
    expect(read()).toEqual(["# app 1", "1", "[更早2]", "[更早的项目2]"]);
    // hundreds of them may be out of sight: they are not there before their line is opened
    expect(host.querySelectorAll("[data-sidebar-session]")).toHaveLength(1);
    await press("更早");
    await press("更早的项目");
    expect(read()).toEqual(["# app 1", "1", "[更早2]", "3", "2", "[更早的项目2]", "[notes1]", "[site1]"]);
    await press("notes");
    expect(read().slice(-3)).toEqual(["[notes1]", "n", "[site1]"]);
    // to open the groups again opens none of these: a folder may have a thousand
    await act(async () => { setAllFolded(true); });
    await act(async () => { setAllFolded(false); });
    await settle();
    expect(read()).toEqual(["# app 1", "1", "[更早2]", "[更早的项目2]"]);
  });

  it("stands where it was pressed under an opened line, and among the others once that line is closed", async () => {
    await show([agent("1"), old("2"), old("n", { repo_root: "/work/notes" })]);
    await press("更早");
    open = "s:m1/2";
    await draw();
    expect(read()).toEqual(["# app 1", "1", "[更早1]", "2", "[更早的项目1]"]);
    await press("更早");
    expect(read()).toEqual(["# app 2", "1", "2", "[更早的项目1]"]);
    // one opened from elsewhere is there at once, with its project
    open = "s:m1/n";
    await draw();
    expect(read()).toEqual(["# app 1", "1", "[更早1]", "# notes 1", "n"]);
  });

  it("goes when its day is over, but not while somebody is at the list", async () => {
    await show([agent("1", { state: "working", status: "working" }), agent("2", { updated_at: ago(23) })]);
    row("1").focus();
    await pass(2);
    expect(read()).toEqual(["# app 2", "1", "2"]);
    row("1").blur();
    await pass(0);
    expect(read()).toEqual(["# app 1", "1", "[更早1]"]);
  });
});

describe("a row", () => {
  it("is whose it is, a mark and a name, and for how long it rests; nothing beside one that works or asks", async () => {
    await show([agent("1", { updated_at: ago(0.75) }), agent("2", { state: "working", status: "working" }), agent("3", { state: "needs_you", status: "needs_you", last_text: "要不要推到 beta？" })]);
    expect(["1", "2", "3"].map((id) => row(id).textContent)).toEqual(["Agent 145 分钟", "Agent 2", "Agent 3"]);
    expect(["1", "2", "3"].map((id) => row(id).querySelectorAll("[data-state]").length)).toEqual([1, 1, 1]);
    expect(["1", "2", "3"].map((id) => row(id).querySelectorAll('[data-agent-mark="claude"]').length)).toEqual([1, 1, 1]);
    // every Agent here runs in a command line: that says nothing
    expect(host.querySelector("[data-agent-badge]")).toBeNull();
    expect(host.textContent).not.toContain("beta");
    expect(row("3").title).not.toContain("beta");
    await pass(1);
    expect(row("1").textContent).toBe("Agent 11 小时");
  });

  it("has its menu on a right click and under a finger, and is lit while it is open", async () => {
    await show([agent("1"), agent("2", { started_at: ago(6) })]);
    act(() => { row("1").dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 50, clientY: 60 })); });
    await act(async () => { await vi.dynamicImportSettled(); });
    const item = (label: string) => [...document.querySelectorAll<HTMLElement>('[role^="menuitem"]')].find((el) => el.textContent!.startsWith(label))!;
    expect(item(t("agentmenus.pin"))).toBeDefined();
    expect([row("1"), row("2")].map((el) => el.className.split(" ").includes("bg-side-hover"))).toEqual([true, false]);
    // no row has a button of its own
    expect(host.querySelectorAll("[data-sidebar-session] button, [data-sidebar-session] + button")).toHaveLength(0);
    // what there is to know and to copy of it is a window of its own
    act(() => item(t("chat-title.details")).click());
    for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); });
    expect(document.querySelector("[role=dialog]")!.textContent).toContain(t("chat-sessioninfo.copy_session_id"));
  });

  it("has its menu behind a … too, at the end of the row the pointer or the keyboard is at, in the place of the time", async () => {
    await show([agent("1"), agent("2", { started_at: ago(6) })]);
    const more = () => [...host.querySelectorAll<HTMLButtonElement>("[data-row-menu]")], at = row("1").parentElement!, age = () => row("1").querySelector("[data-row-age]")!;
    const point = (type: string, pointerType = "mouse") => act(async () => { at.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerType })); });
    expect([more().length, age().className.includes("invisible")]).toEqual([0, false]);
    await point("pointerover");
    // the time keeps its room, so that nothing in the row moves
    expect([more().map((b) => b.ariaLabel), age().className.includes("invisible")]).toEqual([[t("sidebar.row_menu", { title: "Agent 1" })], true]);
    await act(async () => { more()[0]!.click(); });
    await settle();
    expect([more()[0]!.getAttribute("aria-expanded"), document.querySelectorAll("[role=menu]").length]).toEqual(["true", 1]);
    expect(document.querySelector("[role=menu]")!.textContent).toContain("在主对话引用");
    // it stays while its menu is open, and a second press shuts that
    await point("pointerout");
    expect(more()).toHaveLength(1);
    await act(async () => { more()[0]!.click(); });
    await settle();
    expect([more().length, document.querySelector("[role=menu]")]).toEqual([0, null]);
    // a finger brings none, and the row that is open always has it
    await point("pointerover", "touch");
    expect(more()).toHaveLength(0);
    open = "s:m1/2";
    await draw();
    expect(more().map((b) => b.ariaLabel)).toEqual([t("sidebar.row_menu", { title: "Agent 2" })]);
  });

  it("is hollow while the hub is gone: nothing pretends to go on, and nobody moves", async () => {
    await show([agent("1", { state: "working", status: "working" }), agent("2", { started_at: ago(6) })]);
    const mark = () => row("1").querySelector(".sr-only")?.textContent ?? row("1").querySelector('[role="img"][data-state]')!.getAttribute("aria-label");
    expect(mark()).toBe("工作中");
    act(() => set({ conn: "connecting" }));
    expect(mark()).toBe(t("sidebar.offline"));
    expect(read()).toEqual(["# app 2", "1", "2"]);
    // nor does a computer: nobody knows whether it can be reached
    act(() => set({ conn: "online" }));
    await show([agent("1"), agent("2", { machine_id: "m2" })], { machines: [DEV, { ...LAP, online: false }] });
    const said = () => [...host.querySelectorAll("section[data-session-computer] > h2")].map((el) => el.textContent).filter((text) => text!.includes(t("sidebar.online")) || text!.includes(t("sidebar.offline"))).length;
    expect(said()).toBe(2);
    act(() => set({ conn: "connecting" }));
    expect(said()).toBe(0);
  });
});

describe("before the hub has answered", () => {
  it("is the list as it last stood here, at once and whole, its folds and its computers too, and then as it stands now", async () => {
    const machines = [LAP, DEV, { id: "m3", name: "Mini", online: false }], rows = (one: Partial<Session>) => [agent("1", one), agent("2", { started_at: ago(50), updated_at: ago(50) }), agent("n", { repo_root: "/work/notes", agent: "codex" }), agent("l", { machine_id: "m2" }), agent("far", { machine_id: "m3" })];
    await show(rows({ last_text: "secret words" }), { machines });
    await press("notes");
    const list = read();
    expect(list).toEqual(["## Laptop 1", "# app 1", "l", "## Dev box 2", "# app 1", "1", "[更早1]", "# notes 1 …", "## Mini …"]);
    await start();
    expect(JSON.stringify({ ...localStorage })).not.toContain("secret");
    expect(read()).toEqual(list);
    expect(row("1").querySelector("[data-agent-mark]")!.getAttribute("data-agent-mark")).toBe("claude");
    await show(rows({ state: "working", status: "working" }), { machines });
    expect(read()).toEqual(list);
  });

  it("says that it loads, and why it cannot be read, with a way to try again", async () => {
    act(() => set({ loaded: false, sessions: {} }));
    await draw();
    expect(host.querySelector('[role="status"]')!.textContent).toBe(t("sidebar.loading"));
    await show([]);
    expect([host.textContent, host.querySelector("[data-agents-view]")]).toEqual([t("sidebar.no_agents"), null]);
  });

  it("keeps the line over the list and its way to the archived Agents when the last one is gone, and says that nobody is here", async () => {
    await show([agent("1")], { features: ["agent_session_archives"] });
    expect(host.textContent).not.toContain(t("sidebar.no_agents"));
    act(() => set({ sessions: {} }));
    await settle();
    expect(read()).toEqual([]);
    expect([host.querySelector("[data-agents-view]")!.textContent, host.querySelector("[data-fold-all]"), host.querySelector("[data-sidebar-agents]")!.textContent]).toEqual([t("sidebar.agents"), null, t("sidebar.no_agents")]);
    expect((await options()).map((b) => b.textContent)).toContain("已归档的 Agent");
    await act(async () => { host.querySelector<HTMLButtonElement>("[data-agents-view] [aria-haspopup=menu]")!.click(); });
    await settle();
    await choose("已归档的 Agent");
    expect(location.pathname).toContain("archive");
    act(() => { history.replaceState(null, "", "/"); });
  });
});

it("brings the open row into sight when it is opened elsewhere, and leaves a list alone that somebody is at", async () => {
  const many = Array.from({ length: 40 }, (_, i) => agent(String(i), { started_at: ago(5 + i / 100), state: "working", status: "working" }));
  const scroller = () => host.querySelector<HTMLElement>("[data-row-scroller]")!;
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    const at = [...host.querySelectorAll("[data-sidebar-session]")].indexOf(this), top = at < 0 ? 0 : at * 30 - scroller().scrollTop;
    return { top, bottom: top + (at < 0 ? 300 : 30), height: at < 0 ? 300 : 30, left: 0, right: 200, width: 200, x: 0, y: top, toJSON() {} } as DOMRect;
  });
  await show(many);
  open = "s:m1/30";
  await draw();
  expect(scroller().scrollTop).toBe(30 * 30 + 15 - 150);
  row("29").focus();
  open = "s:m1/2";
  await draw();
  expect(scroller().scrollTop).toBe(30 * 30 + 15 - 150);
  vi.restoreAllMocks();
});
