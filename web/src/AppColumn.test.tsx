// @vitest-environment jsdom
// Three columns and nothing over them, on the real shell: a task turns the right column, an Agent and every page take the middle, and
// neither moves the other. Each step is an entry of the history: Back, Forward, "‹" and a reload anywhere in between show what it
// says, and nothing comes back by itself. The chats are stand-ins with the header's own ends; the hub is faked.
import { act, useEffect } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const media = vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  Element.prototype.scrollIntoView ??= () => {};
  const state = { width: 1440 }, side = (query: string) => /\((min|max)-width: *([\d.]+)px\)/.exec(query);
  window.matchMedia = ((query: string) => ({ get matches() { const at = side(query); return at ? at[1] === "min" ? state.width >= +at[2] : state.width <= +at[2] : query.includes("reduced-motion"); }, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  return state;
});
const chat = vi.hoisted(() => ({ mounts: 0 }));
const Ends = () => <header><SidebarButton /><RailToggle /></header>;
vi.mock("./views/PersonaAssistant", () => ({ PersonaAssistant: function Main() {
  useEffect(() => void chat.mounts++, []);
  return <div data-main-chat><Ends /><RailFold /><button data-named onClick={() => openTask("t2", "Write the notes")}>Write the notes</button><textarea data-composer-input /></div>;
} }));
vi.mock("./views/chat/ChatView", async (load) => ({ ...(await load<typeof import("./views/chat/ChatView")>()), ChatView: ({ sid }: { sid: string }) => <div data-transcript={sid}><Ends /><RailFold /></div> }));
vi.mock("./views/Settings", () => ({ Settings: () => <PageHead>Settings</PageHead> }));
vi.mock("./views/session/FileViewer", () => ({ FileViewerPanel: ({ path }: { path: string }) => <PanelHeader title={path} /> }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { App } from "./App";
import { t } from "./i18n";
import { setToken } from "./lib/api";
import { afterBack, onOverlayEntry } from "./lib/back-close";
import { setRail } from "./lib/cockpit";
import { column } from "./lib/entry";
import { openTask } from "./lib/handoff";
import { openPanel } from "./lib/panel";
import { navigate } from "./lib/router";
import { getState, refresh, reset } from "./lib/store";
import type { Todo } from "./lib/todos";
import { todoView } from "./test-support/todo-view";
import { PageHead } from "./ui/PageHead";
import { PanelHeader } from "./ui/PanelHeader";
import { RailFold, RailToggle } from "./views/cockpit/RailStrip";
import { SidebarButton } from "./views/ShellSwitch";
import "./views/cockpit/TaskBrief";
import "./views/ShortcutHelp";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const agent = (id: string, title: string) => ({ machine_id: "mac", session_id: id, title, cwd: "/code", status: "working", state: "working", updated_at: at });
const task = (id: string, title: string, sid: string, more: Partial<Todo> = {}): Todo => ({ id, title, created_at: at, updated_at: at, origin: "main", agents: sid ? [{ machine_id: "mac", session_id: sid, linked_at: at }] : [], view: todoView("agent_running"), ...more });
const answers: Record<string, unknown> = {
  "/api/v1/sessions": { sessions: [agent("s1", "Release worker"), agent("s2", "Notes worker"), agent("s3", "Rollout worker")] }, "/api/v1/machines": { machines: [{ id: "mac", name: "MacBook", online: true }] },
  "/api/v1/todos": { todos: [task("goal", "Collector", ""), task("t1", "Ship the release", "s1", { part_of: "goal" }), task("t2", "Write the notes", "s2", { part_of: "goal" }), task("solo", "Roll it out", "s3")] },
  "/api/v1/assistant": { machine_id: "mac", main: "main", conversations: [] },
};
const MAIN = t("sidebar.main_chat"), TASKS = t("cockpit.palette_tasks");
let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 5; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); }); };
const draw = async () => { act(() => root.render(<App />)); await settle(); };
const open = async (path = "/") => { history.pushState(null, "", path); await act(() => refresh()); await draw(); };
const reload = async () => { await act(async () => root.unmount()); root = createRoot(host); await draw(); };
const rail = () => document.querySelector<HTMLElement>("[data-rail], [data-stage] > aside");
const row = (id: string) => rail()!.querySelector<HTMLElement>(`[data-rail-task="${id}"]`)!;
const person = () => rail()!.querySelector<HTMLElement>("[data-task-people] [data-agent-row]")!;
const link = (href: string) => document.querySelector<HTMLElement>(`[data-sidebar-column] a[href$="${href}"]`)!;
const click = async (el: Element | null | undefined, init: MouseEventInit = { detail: 1 }) => {
  act(() => { (el as HTMLElement).focus(); for (const type of ["pointerdown", "mousedown", "mouseup", "click"]) el!.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, ...init })); });
  await settle();
};
const step = async (by: number) => { await act(async () => { const gone = new Promise((r) => addEventListener("popstate", r, { once: true })); history.go(by); await gone; }); await settle(); };
const key = async (name: string, init: KeyboardEventInit = {}) => { act(() => void (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true, ...init }))); await settle(); };
const wayBack = () => rail()!.querySelector("[data-page-back]");
/** The address, how the column is there, what it shows and where its "‹" leads. No dialog is ever open, and the column always stands on
 *  the ground of the sides. */
const seen = () => {
  expect(document.querySelector("[role=dialog]:not([data-rail], [data-sidebar-column])")).toBeNull();
  const el = rail();
  if (el) expect([...el.classList].filter((name) => name.startsWith("bg-"))).toEqual(["bg-canvas"]);
  return el ? [location.pathname, el.dataset.rail ?? "panel", column().panel?.kind ?? (el.querySelector("[data-agent-inspector]") ? "inspector" : el.dataset.task ?? "list"), wayBack()?.textContent ?? ""] : [location.pathname];
};
const focused = () => { const el = document.activeElement as HTMLElement | null; return el?.dataset.railTask ? `row ${el.dataset.railTask}` : el?.tagName === "H2" ? el.textContent : el?.tagName; };

beforeEach(() => {
  localStorage.clear();
  media.width = 1440;
  chat.mounts = 0;
  setRail("open");
  setToken("tok");
  Object.assign(getState(), { conn: "online" }); // the socket is not opened here: what is read is from a hub in reach
  vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(Response.json(answers[new URL(url, "http://x").pathname] ?? {}))));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  const off = onOverlayEntry() && new Promise<void>((done) => afterBack(() => done()));
  await act(async () => root.unmount());
  await off;
  host.remove();
  history.pushState(null, "", "/");
  reset();
  vi.unstubAllGlobals();
});

describe("beside the page", () => {
  const DOWN: [string, () => Element | null | undefined, string[]][] = [
    ["the goal", () => row("goal"), ["/", "standing", "goal", TASKS]],
    ["a part of it", () => row("t1"), ["/", "standing", "t1", "Collector"]],
    ["its Agent", person, ["/s/mac/s1", "standing", "t1", "Collector"]],
  ];

  it("list, goal, part, Agent, and Back three times: the column stays while the middle changes, and Main while the column does", async () => {
    await open();
    expect(seen()).toEqual(["/", "standing", "list", ""]);
    const main = document.querySelector("[data-main-chat]")!;
    main.scrollTop = 129;
    for (const [, press, want] of DOWN) {
      expect(document.querySelector("[data-main-chat]")).toBe(main);
      await click(press());
      expect(seen()).toEqual(want);
    }
    expect(person().getAttribute("aria-current")).toBe("true");
    await step(-1);
    expect([seen(), chat.mounts]).toEqual([DOWN[1][2], 2]);
    await step(-1);
    expect([seen(), focused()]).toEqual([DOWN[0][2], "row t1"]);
    await step(-1);
    expect([seen(), focused(), chat.mounts]).toEqual([["/", "standing", "list", ""], "row goal", 2]);
    // and Forward goes the same way down
    for (const [, , want] of DOWN) { await step(1); expect(seen()).toEqual(want); }
  });

  it.each([1, 2, 3])("a reload after %i of those steps keeps the page, the column and every way back", async (steps) => {
    await open();
    const stood = [seen()];
    for (const [, press] of DOWN.slice(0, steps)) { await click(press()); stood.push(seen()); }
    await reload();
    expect(seen()).toEqual(stood.at(-1));
    for (const want of stood.slice(0, -1).reverse()) { await step(-1); expect(seen()).toEqual(want); }
  });

  it("the keyboard goes to the name of what was opened, and stays where words are half written", async () => {
    await open();
    await click(row("goal"));
    expect(focused()).toBe("Collector");
    const box = document.querySelector<HTMLTextAreaElement>("[data-composer-input]")!;
    box.value = "Half a";
    box.focus();
    await step(-1);
    expect(document.activeElement).toBe(box);
    box.value = "";
    await click(document.querySelector("[data-named]"));
    expect(focused()).toBe("Write the notes");
  });

  it("a task named in a reply turns the column to it, and ‹ leads up though nobody came that way", async () => {
    await open();
    await click(document.querySelector("[data-named]"));
    expect(seen()).toEqual(["/", "standing", "t2", "Collector"]);
    const entries = history.length;
    await click(wayBack());
    expect(seen()).toEqual(["/", "standing", "goal", TASKS]);
    await click(wayBack());
    expect([seen(), history.length]).toEqual([["/", "standing", "list", ""], entries]);
    // asked for again while it stands there, it is only pointed out
    await click(row("solo"));
    const once = history.length;
    await act(async () => openTask("solo"));
    expect([seen(), history.length]).toEqual([["/", "standing", "solo", TASKS], once]);
  });

  it.each([["/todos?id=t1", "t1", "Collector"], ["/todos", "list", ""]])("a load at %s is Main with that beside it", async (address, shows, leads) => {
    await open(address);
    expect(seen()).toEqual(["/", "standing", shows, leads]);
    await reload();
    expect(seen()).toEqual(["/", "standing", shows, leads]);
  });

  it("an Agent picked in the sidebar lands on Option A inspector with Back to its task; from there to the list and to another task, all beside it", async () => {
    await open();
    await click(link("/s/mac/s1"));
    expect(seen()).toEqual(["/s/mac/s1", "standing", "inspector", "Ship the release"]);
    expect([...rail()!.querySelectorAll("[data-session-location] dd")].map((row) => row.textContent)).toEqual(["MacBook", "/code"]);
    await click(wayBack());
    expect(seen()).toEqual(["/s/mac/s1", "standing", "t1", "Collector"]);
    await click(wayBack());
    await click(wayBack());
    expect(seen()).toEqual(["/s/mac/s1", "standing", "list", ""]);
    expect(row("goal").getAttribute("aria-current")).toBeNull();
    await click(row("solo"));
    expect(seen()).toEqual(["/s/mac/s1", "standing", "solo", TASKS]);
    await reload();
    expect(seen()).toEqual(["/s/mac/s1", "standing", "solo", TASKS]);
    // its row in the sidebar brings its page as it came (undoing steps taken over it), and the next Agent starts on its own inspector
    await click(link("/s/mac/s1"));
    expect(seen()).toEqual(["/s/mac/s1", "standing", "list", ""]);
    await click(link("/s/mac/s3"));
    expect(seen()).toEqual(["/s/mac/s3", "standing", "inspector", "Roll it out"]);
    await click(link("/"));
    expect(seen()).toEqual(["/", "standing", "list", ""]);
  });

  it("Settings take the middle with the column as it stood, and Back leaves them", async () => {
    await open();
    await click(row("solo"));
    await act(async () => navigate({ name: "settings" }));
    await settle();
    expect([seen(), document.querySelector("main")!.textContent]).toEqual([["/settings", "standing", "solo", TASKS], expect.stringMatching(/Settings$/)]);
    await reload();
    expect(seen()).toEqual(["/settings", "standing", "solo", TASKS]);
    // no way back in that bar: Main is the first row of the sidebar
    expect(document.querySelector("main [data-page-back]")).toBeNull();
    await step(-1);
    expect(seen()).toEqual(["/", "standing", "solo", TASKS]);
  });

  it("a file has the column until ‹ or Back, over the task that stood there", async () => {
    await open();
    await click(row("solo"));
    for (const leave of [() => click(wayBack()), () => step(-1), () => key("Escape")]) {
      await act(async () => openPanel({ kind: "file", mid: "mac", path: "/code/plan.md" }));
      await settle();
      expect([seen(), document.querySelector("[data-strip]")]).toEqual([["/", "panel", "file", "Roll it out"], null]);
      await leave();
      expect(seen()).toEqual(["/", "standing", "solo", TASKS]);
    }
    await act(async () => openPanel({ kind: "file", mid: "mac", path: "/code/plan.md" }));
    await reload();
    expect(seen()).toEqual(["/", "panel", "file", "Roll it out"]);
  });

  it("the press that turned it ends with it: the rest of a double click, or of a held Enter, opens nothing", async () => {
    await open();
    await click(row("goal"));
    await click(row("t1"), { detail: 2 });
    expect(seen()).toEqual(["/", "standing", "goal", TASKS]);
    const enter = (init: KeyboardEventInit) => { const e = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true, ...init }); row("t1").dispatchEvent(e); return !e.defaultPrevented; };
    expect([enter({ repeat: true }), enter({}), enter({ repeat: true })]).toEqual([false, true, true]);
    await click(row("t1"));
    expect(seen()).toEqual(["/", "standing", "t1", "Collector"]);
  });
});

describe("what was left stays left", () => {
  /** A task, its Agent, and Main again from the sidebar: that task is behind the owner, not under them. */
  const beenAway = async () => {
    await open();
    await click(row("solo"));
    await click(person());
    expect(seen()).toEqual(["/s/mac/s3", "standing", "solo", TASKS]);
    await click(link("/"));
    expect(seen()).toEqual(["/", "standing", "list", ""]);
  };

  it("whatever is opened and closed on that page: a dialog, a file, another task", async () => {
    await beenAway();
    await key("/", { ctrlKey: true, code: "Slash" });
    expect(document.querySelector("[role=dialog][aria-modal=true]")).not.toBeNull();
    await key("Escape");
    await act(() => new Promise((r) => setTimeout(r, 40)));
    expect(seen()).toEqual(["/", "standing", "list", ""]);
    await act(async () => openPanel({ kind: "file", mid: "mac", path: "/code/plan.md" }));
    await settle();
    await click(wayBack());
    expect(seen()).toEqual(["/", "standing", "list", ""]);
    await click(row("goal"));
    await click(wayBack());
    expect(seen()).toEqual(["/", "standing", "list", ""]);
  });

  it("and Back brings each on its own page, once", async () => {
    await beenAway();
    const want = [["/s/mac/s3", "standing", "solo", TASKS], ["/", "standing", "solo", TASKS], ["/", "standing", "list", ""]];
    for (const at of want) { await step(-1); expect(seen()).toEqual(at); }
  });

  it("a jump of two entries takes along what stood between", async () => {
    await open("/s/mac/s2");
    await click(link("/"));
    await click(row("solo"));
    await step(-2);
    expect(seen()).toEqual(["/s/mac/s2", "standing", "inspector", "Write the notes"]);
    await click(link("/"));
    expect(seen()).toEqual(["/", "standing", "list", ""]);
  });
});

describe("folded, or without room, it floats", () => {
  const strip = () => document.querySelector<HTMLElement>("[data-rail-strip]"), toggle = () => document.querySelector("[data-rail-toggle]");
  it.each([["folded by the owner", 1440], ["on a window with no room for it", 1100]])("%s: every step lies over the page, and Back, Esc and a press beside it take it away", async (_, width) => {
    media.width = width;
    if (width === 1440) setRail("strip");
    await open();
    expect(seen()).toEqual(["/"]);
    await click(strip());
    expect([seen(), focused()]).toEqual([["/", "floating", "list", ""], "row goal"]);
    await click(row("goal"));
    await click(row("t1"));
    expect(seen()).toEqual(["/", "floating", "t1", "Collector"]);
    // The Agent opens without a strip. Back still returns to the task over Main after a reload.
    await click(person());
    expect([seen(), strip()]).toEqual([["/s/mac/s1"], null]);
    await reload();
    expect(seen()).toEqual(["/s/mac/s1"]);
    await step(-1);
    expect(seen()).toEqual(["/", "floating", "t1", "Collector"]);
    await key("Escape");
    expect(seen()).toEqual(["/", "floating", "goal", TASKS]);
    await click(document.querySelector("[data-composer-input]"));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(seen()).toEqual(["/"]);
  });

  it("the button puts it away with every step taken in it, and stands it up again as its page has it", async () => {
    await open();
    await click(row("goal"));
    await click(row("t1"));
    await click(toggle());
    expect(seen()).toEqual(["/"]);
    await click(toggle());
    expect(seen()).toEqual(["/", "standing", "list", ""]);
  });

  it("a file stands beside the page from 1024 px up and floats below, where the bar leads to Main", async () => {
    for (const [width, how] of [[1100, "panel"], [800, "floating"]] as const) {
      media.width = width;
      await open("/s/mac/s3");
      expect(document.querySelector("main [data-page-back]")?.textContent).toBe(width < 1024 ? MAIN : undefined);
      await act(async () => openPanel({ kind: "file", mid: "mac", path: "/code/plan.md" }));
      await settle();
      expect(seen()).toEqual(["/s/mac/s3", how, "file", t("cockpit.inspector_title")]);
      await step(-1);
      expect(seen()).toEqual(["/s/mac/s3"]);
      await act(async () => root.unmount());
      root = createRoot(host);
    }
    await open("/s/mac/s3");
    await click(document.querySelector("main [data-page-back]"));
    expect(seen()).toEqual(["/"]);
  });
});
