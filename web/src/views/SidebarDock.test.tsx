// @vitest-environment jsdom
// The dock, the sidebar folded to 56 px: the Agents that ask or are at work on it, the ring that turns only when one of them
// has done something, the one tip that slides, and the fold itself, which leaves nothing behind (sidebar-fold.ts).
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../i18n";
import { resetCachedDecisions } from "../lib/decisions";
import { getLayout, toggleSidebarColumn, useLayout } from "../lib/layout";
import type { Route } from "../lib/router";
import { getState, reset, upsertSession } from "../lib/store";
import { cockpitFixture, type CockpitFixture } from "../test-support/cockpit-fixture";
import { MissionProvider } from "./cockpit/mission-context";
import { useSidebarFold } from "./sidebar-fold";
import { SidebarRail } from "./SidebarRail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  localStorage.clear();
  if (getLayout().sidebarCollapsed) toggleSidebarColumn();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  resetCachedDecisions();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the Agents on the dock", () => {
  let data: CockpitFixture;
  const newAgent = vi.fn();
  const items = () => [...host.querySelectorAll<HTMLElement>(".dock-list > a:has(.beat)")];
  const beats = () => items().map((item) => `${item.querySelector("b")!.textContent} ${item.querySelector<HTMLElement>(".beat")!.dataset.s}`);
  const turnsOf = (letter: string) => items().find((item) => item.querySelector("b")!.textContent === letter)!.querySelector<HTMLElement>(".beat")!.style.getPropertyValue("--turns");
  const show = async (route: Route = { name: "persona" }) => {
    await act(async () => root.render(<MissionProvider><SidebarRail route={route} onSearch={() => {}} onNewAgent={newAgent} /></MissionProvider>));
    for (let i = 0; i < 5; i++) await act(async () => { await vi.dynamicImportSettled(); });
  };
  const session = (id: string) => data.sessions.find((s) => s.session_id === id)!;

  beforeEach(async () => {
    data = cockpitFixture();
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const path = new URL(url, "http://x").pathname;
      return Response.json(path.endsWith("/decisions") ? { decisions: data.decisions } : path.endsWith("/interactive-terminals") ? { terminals: data.terminals } : {});
    }));
    Object.assign(getState(), { assistant: { machine_id: data.main.machine_id, main: data.main.session_id, conversations: [data.main] }, todos: data.todos, todosLoaded: true, todosError: null, conn: "online", loaded: true,
      machines: data.machines, interactions: data.interactions, sessions: Object.fromEntries(data.machines.map(({ id }) => [id, [data.main, ...data.sessions].filter((s) => s.machine_id === id)])) });
    await show();
  });

  it("lists who asks first and then who is at work, each of them, and a new one last", () => {
    // one of them goes on after its subtask was accepted
    expect(beats()).toEqual(["镜 needs", "对 needs", "导 live", "页 live", "搜 live", "出 live", "巡 quiet", "督 quiet", "接 quiet"]);
    expect(items()[1].getAttribute("aria-label")).toBe(`对账报表 Agent · ${t("lib-state-labels.needs_you")}`);
    const last = host.querySelector<HTMLButtonElement>(".dock-list > :last-child")!;
    expect(last.getAttribute("aria-label")).toBe(t("sidebar.new_agent"));
    act(() => last.click());
    expect(newAgent).toHaveBeenCalledOnce();
  });

  it("has the ones no task has too: they are nowhere else than in this column", async () => {
    await act(async () => upsertSession({ ...session(data.agents.one_task.split("/")[1]), session_id: "from-a-chat", title: "群聊里的一句话", todo: undefined, completed_todo: undefined }));
    expect(items().map((item) => item.getAttribute("href"))).toContain("/s/machine-1/from-a-chat");
  });

  it("says how much waits in Main while Main is not on the screen; there its own tray has it", async () => {
    expect(host.querySelector("[data-main-needs]")).toBeNull();
    await show({ name: "inbox" });
    expect(host.querySelector("[data-main-needs]")!.textContent).toBe("7");
  });

  it("turns a ring a quarter for each thing its Agent does, and for nothing else; the place and the letter stay", () => {
    expect(turnsOf("搜")).toBe("0");
    const move = (id: string, over: object) => act(() => upsertSession({ ...session(id), ...over }));
    move("agent-deploy", { updated_at: new Date().toISOString() });
    expect(turnsOf("搜")).toBe("1");
    move("agent-deploy", { updated_at: new Date(Date.now() + 1000).toISOString(), activity: "正在看指标" });
    expect(turnsOf("搜")).toBe("2");
    // the page draws again: nobody has done anything
    act(() => { getState().todos = [...getState().todos]; });
    expect([turnsOf("搜"), turnsOf("导"), turnsOf("页")]).toEqual(["2", "0", "0"]);
    expect(beats().slice(0, 5)).toEqual(["镜 needs", "对 needs", "导 live", "页 live", "搜 live"]);
  });

  it("is hollow and still without the hub: nothing pretends to go on", async () => {
    act(() => { Object.assign(getState(), { conn: "connecting" }); });
    await show();
    act(() => upsertSession({ ...session("agent-export"), updated_at: new Date().toISOString() }));
    const states = beats().map((beat) => beat.split(" ")[1]);
    expect(states).not.toContain("live");
    expect(states.filter((state) => state === "away").length).toBeGreaterThan(0);
    expect(items().filter((item) => item.querySelector('[data-s="away"]')).every((item) => !item.querySelector(".beat-arc"))).toBe(true);
  });

  it("has one tip: it waits before it comes, slides from icon to icon, and what it says goes on with the Agent", () => {
    vi.useFakeTimers();
    const tips = () => [...document.querySelectorAll<HTMLElement>("[data-dock-tip]")];
    const enter = (el: Element) => act(() => { el.dispatchEvent(new MouseEvent("pointerover", { bubbles: true })); });
    const leave = (el: Element) => act(() => { el.dispatchEvent(new MouseEvent("pointerout", { bubbles: true })); });
    const wait = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
    enter(items()[2]);
    wait(100);
    expect(tips()).toHaveLength(0);
    wait(20);
    expect(tips()).toHaveLength(1);
    const tip = tips()[0];
    expect(tip.textContent).toBe("导出修复 Agent正在跑导出测试");
    expect(tip.classList.contains("dock-tip-slides")).toBe(false);
    act(() => upsertSession({ ...session("agent-export"), activity: "正在写说明" }));
    expect(tip.textContent).toBe("导出修复 Agent正在写说明");
    // over the gap to the next icon it stays, and slides there at once
    leave(items()[2]);
    wait(40);
    enter(items()[3]);
    expect(tips()).toEqual([tip]);
    expect(tip.dataset.on).toBe("true");
    expect(tip.classList.contains("dock-tip-slides")).toBe(true);
    expect(tip.textContent).toContain("账单页面 Agent");
    leave(items()[3]);
    wait(80);
    expect(tip.dataset.on).toBeUndefined();
    // no icon has the browser's own tip beside it
    expect(host.querySelectorAll("[title]")).toHaveLength(0);
  });
});

describe("the fold", () => {
  interface Run { target: Element; frames: Keyframe[]; end: () => void; cancelled: boolean }
  let runs: Run[];
  let reduced = false;
  function Column() {
    const column = useRef<HTMLDivElement>(null), folded = useLayout().sidebarCollapsed;
    useSidebarFold(column, folded);
    return <div data-app-shell>
      <div ref={column} data-sidebar-column>{folded
        ? <aside className="dock"><a className="dock-item" href="/">main</a><nav className="dock-list"><a href="/a">agent</a></nav><button data-fold-sidebar>open</button></aside>
        : <aside data-sidebar-rows><div data-sidebar-head><a className="sidebar-row" href="/"><svg /><span>main</span></a></div><div data-row-scroller><a className="sidebar-row" href="/a"><svg /><span>agent</span></a></div><div data-usage-bars /></aside>}</div>
      <main><div data-chat-title-row /></main>
    </div>;
  }
  const copies = () => host.querySelectorAll(".fold-canvas, .fold-ghost");
  const folding = () => host.querySelector("[data-folding]");
  const settle = async () => { for (const run of runs) run.end(); await act(async () => { await Promise.resolve(); await Promise.resolve(); }); };

  beforeEach(() => {
    runs = [];
    reduced = false;
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduced-motion") && reduced, addEventListener() {}, removeEventListener() {} }));
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(() => getLayout().sidebarCollapsed ? 56 : 284);
    Element.prototype.animate = function (this: Element, frames) {
      let end!: () => void;
      const finished = new Promise<Animation>((resolve) => { end = () => resolve({} as Animation); });
      const run: Run = { target: this, frames: frames as Keyframe[], end, cancelled: false };
      runs.push(run);
      return { finished, cancel: () => { run.cancelled = true; end(); } } as unknown as Animation;
    };
    act(() => root.render(<Column />));
  });
  afterEach(() => {
    vi.restoreAllMocks();
    delete (Element.prototype as Partial<Element>).animate;
  });

  it("moves by transform and opacity alone, both ways, with a likeness no one can reach, and leaves nothing behind", async () => {
    for (const ghosts of [2, 1]) {
      act(() => toggleSidebarColumn());
      expect(folding()).not.toBeNull();
      expect(copies()).toHaveLength(ghosts);
      expect([...copies()].every((copy) => (copy as HTMLElement).inert && copy.getAttribute("aria-hidden") === "true")).toBe(true);
      const moved = new Set(runs.flatMap((run) => run.frames.flatMap((frame) => Object.keys(frame))));
      expect([...moved].filter((key) => !["transform", "opacity", "offset"].includes(key))).toEqual([]);
      // the edge goes one way and what is on it the other, by as much: it stands still
      const shifts = runs.map((run) => run.frames.map((frame) => frame.transform)).flat().filter((x) => String(x).includes("228px"));
      expect(new Set(shifts)).toEqual(new Set(["translateX(-228px)", "translateX(228px)"]));
      await settle();
      expect(copies()).toHaveLength(0);
      expect(folding()).toBeNull();
      runs = [];
    }
  });

  it("fades the words and the list, never an icon that stays where it is", () => {
    const faded = () => runs.filter(({ frames }) => frames.some(({ opacity }) => opacity === 0)).map(({ target }) => target);
    act(() => toggleSidebarColumn());
    act(() => toggleSidebarColumn());
    runs = [];
    act(() => toggleSidebarColumn());
    expect(faded().some((el) => el.matches("[data-row-scroller]"))).toBe(true);
    // the usage row goes with them: the dock draws its own icon at that place
    expect(faded().some((el) => el.matches("[data-usage-bars]"))).toBe(true);
    expect(faded().some((el) => el.matches(".sidebar-row > svg, .dock > .dock-item"))).toBe(false);
  });

  it("pressed again and again on its way, it ends the one before it each time", async () => {
    for (let i = 0; i < 5; i++) act(() => toggleSidebarColumn());
    expect(host.querySelectorAll(".fold-canvas")).toHaveLength(1);
    const last = runs.findIndex((run) => !run.cancelled);
    expect(runs.slice(last).every((run) => !run.cancelled)).toBe(true);
    await settle();
    expect(copies()).toHaveLength(0);
    expect(folding()).toBeNull();
    expect(host.querySelectorAll("[data-sidebar-column] > aside")).toHaveLength(1);
  });

  it("is at once where motion is reduced", () => {
    reduced = true;
    act(() => toggleSidebarColumn());
    expect(host.querySelector(".dock")).not.toBeNull();
    expect(runs).toEqual([]);
    expect(copies()).toHaveLength(0);
  });
});
