// @vitest-environment jsdom
// The dots behind which the task tree folds what waits and what is over: one a row at the end of its owner's line, and no
// row of the tree there only to be pressed. The store is real, the hub faked, the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { stateName } from "../../lib/state-labels";
import { getState, putTodo, reset, upsertSession } from "../../lib/store";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { TaskPage } from "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const agent = (id: string, patch: Partial<TodoAgent> = {}) => ({ machine_id: "box", session_id: id, linked_at: at(100), title: "", ...patch }) as TodoAgent;
const helper = (id: string, patch: Partial<TodoAgent> = {}) => agent(id, { source: "spawned", via: "box/work", linked_at: at(50), ...patch });
const session = (id: string, patch: Partial<Session> = {}) => ({ machine_id: "box", session_id: id, title: `Helper ${id}`, cwd: "/w", state: "working", status: "working", updated_at: at(1), ...patch }) as Session;
/** One whose turn is over and that goes on by itself: drawn as waiting. */
const waiting = (id: string) => session(id, { state: "idle", status: "idle", wait: { kind: "timer", until: at(-30) } as Session["wait"] });
const done = (id: string) => helper(id, { released_at: at(10) });
/** The hub's view of a to-do Main supervises, which is what puts Main at the root of its tree. */
const supervised = (reason: Parameters<typeof todoView>[0]) => todoView(reason, { supervising_conversation: { conversation_id: "main", is_main: true } });
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: `Task ${id}`, origin: "main", created_at: at(200), updated_at: at(1), view: supervised("agent_running"), ...patch }) as Todo;
const finished = { done_at: at(1), view: supervised("completed") };

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
async function open(todos: Todo[], sessions: Session[], agentInMiddle?: string) {
  Object.assign(getState(), { assistant: { machine_id: "box", main: "main", conversations: [] }, todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "box", name: "Build box", online: true }], sessions: { box: sessions }, interactions: [] });
  await act(async () => root.render(<MissionProvider><TaskPage key={todos[0].id} id={todos[0].id} title="" agent={agentInMiddle ? { mid: "box", sid: agentInMiddle } : undefined} /></MissionProvider>));
  await settle();
}
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const dots = (key: string) => q<HTMLButtonElement>(`[data-fold-dots="${key}"]`)!;
const drawn = (el: HTMLElement) => [...el.querySelectorAll<HTMLElement>("[data-state]")].map((dot) => dot.dataset.state);
/** Every stop of the tree in order, by what it is: the root, an Agent's row, a subtask's, or a fold's dots. */
const stops = () => [...host.querySelectorAll<HTMLElement>("[data-task-team] [data-rail-stop]")].map((el) =>
  el.dataset.supervisor ?? el.dataset.foldDots ?? el.dataset.agentRow?.split("/")[1] ?? el.dataset.railTask ?? el.textContent);
const click = async (el: Element) => { await act(async () => (el as HTMLElement).click()); await settle(); };

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: url.split("/").at(-2), revision: 1, repositories: [] } : {})));
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  vi.useRealTimers();
  await act(async () => root.unmount());
  host.remove();
  for (const name of getCockpit().whole) setWhole(name, false);
  reset();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  delete (Element.prototype as Partial<Element>).animate;
});

/** A stand-in for the browser's animations: each stays under way until `land` ends them all. */
function motion() {
  const running: { el: Element; options: KeyframeAnimationOptions; end: () => void }[] = [];
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, 0, 320, 20));
  Element.prototype.animate = function (this: Element, _frames, options) {
    let end!: () => void;
    const finishedRun = new Promise<void>((resolve) => { end = resolve; });
    running.push({ el: this, options: options as KeyframeAnimationOptions, end });
    return { finished: finishedRun, cancel() {}, startTime: null } as unknown as Animation;
  };
  return { running, land: async () => { await act(async () => { for (const run of running.splice(0)) run.end(); await Promise.resolve(); }); await settle(); } };
}

describe("an owner's fold", () => {
  const helpers = (waits: number, over: number) => [
    ...Array.from({ length: waits }, (_, i) => helper(`w${i}`)),
    ...Array.from({ length: over }, (_, i) => done(`d${i}`)),
  ];
  const under = (waits: number) => Array.from({ length: waits }, (_, i) => waiting(`w${i}`));

  it("keeps a finished turn distinct from a released worker, an empty session and an offline helper across the fold", async () => {
    const idle = { state: "idle", status: "idle" } as const;
    await open([task("t", { agents: [agent("work"), helper("ready"), helper("reaped"), helper("new"), helper("off"), done("past")] })], [
      session("work"), session("ready", { ...idle, agent: "agy", completed_at: at(2) }),
      session("reaped", { agent: "codex", state: "idle", status: "offline", capabilities: { stop_cause: "idle" }, completed_at: at(2) }),
      session("new", { ...idle, awaiting_first_message: true }), session("off", { ...idle, status: "offline" }),
    ]);
    const fold = dots("x:worker:box/work");
    expect(drawn(fold)).toEqual(["away", "done", "agent", "agent", "not_started"]);
    expect(fold.title).toContain(t("cockpit.turn_finished"));
    expect(fold.title).toContain(stateName("not_started"));
    await click(fold);
    const mark = (id: string) => q(`[data-agent-row="box/${id}"] [data-mark]`)!;
    expect(mark("work").querySelector("[data-spinner].busy-motion")).not.toBeNull();
    for (const id of ["ready", "reaped"]) {
      expect(mark(id).querySelector('.ck-dot[data-s="agent"]')).not.toBeNull();
      expect(mark(id).parentElement!.getAttribute("aria-label")).toBe(t("cockpit.turn_finished"));
      expect(mark(id).closest("button")!.textContent).not.toContain(stateName("offline"));
    }
    expect(mark("off").closest("button")!.textContent).toContain(stateName("offline"));
    expect(mark("past").querySelector('[data-icon="check"]')).not.toBeNull();
    expect([mark("new").dataset.mark, mark("off").dataset.mark]).toEqual(["not_started", "away"]);
  });

  it("draws one dot for each of 5 helpers that wait or are through, and opens them where they hang, with no row for a fold", async () => {
    await open([task("t", { agents: [agent("work"), ...helpers(2, 3)] })], [session("work"), ...under(2)]);
    const fold = () => dots("x:worker:box/work");
    expect([stops(), drawn(fold()), fold().getAttribute("aria-expanded")]).toEqual([["main", "work", "x:worker:box/work"], ["waits", "waits", "done", "done", "done"], "false"]);
    const words = `${t("cockpit.fold_more", { count: 5 })} · ${stateName("waiting")} 2 · ${t("cockpit.finished")} 3`;
    expect([fold().getAttribute("aria-label"), fold().title]).toEqual([words, words]);
    await click(fold());
    expect([fold().getAttribute("aria-expanded"), stops().slice(0, 3), stops().slice(3).sort()]).toEqual(["true", ["main", "work", "x:worker:box/work"], ["d0", "d1", "d2", "w0", "w1"]]);
    expect(stops().slice(3, 5).sort()).toEqual(["w0", "w1"]);
    await click(fold());
    expect(stops()).toEqual(["main", "work", "x:worker:box/work"]);
  });

  it("past five draws four, the waiting and the finished both among them, and how many more", async () => {
    await open([task("t", { agents: [agent("work"), ...helpers(2, 18)] })], [session("work"), ...under(2)]);
    const fold = () => dots("x:worker:box/work");
    expect([stops(), drawn(fold()), fold().querySelector("[data-more]")!.textContent]).toEqual([["main", "work", "x:worker:box/work"], ["waits", "waits", "done", "done"], "+16"]);
    expect(fold().getAttribute("aria-label")).toBe(`${t("cockpit.fold_more", { count: 20 })} · ${stateName("waiting")} 2 · ${t("cockpit.finished")} 18`);
    await click(fold());
    expect(stops()).toHaveLength(23);
  });

  it("opens by itself where it holds the Agent in the middle, and stays shut once pressed shut", async () => {
    const todo = task("t", { agents: [agent("work"), ...helpers(2, 3)] }), sessions = [session("work"), ...under(2)];
    await open([todo], sessions, "d1");
    const fold = () => dots("x:worker:box/work");
    expect([fold().getAttribute("aria-expanded"), q('[data-agent-row="box/d1"]')?.getAttribute("aria-current")]).toEqual(["true", "true"]);
    await click(fold());
    await act(async () => { putTodo({ ...todo, title: "Renamed", updated_at: new Date(Date.now() + 1).toISOString() }); });
    await settle();
    expect([fold().getAttribute("aria-expanded"), q('[data-agent-row="box/d1"]')]).toEqual(["false", null]);
  });

  it("takes Tab from its row to its dots, and keeps the keyboard there through the move", async () => {
    const { land } = motion();
    await open([task("t", { agents: [agent("work"), ...helpers(1, 1)] })], [session("work"), ...under(1)]);
    const fold = dots("x:worker:box/work");
    // a real button after its row, which Enter presses as a click does
    expect([...fold.closest(".ut-u")!.querySelectorAll("button")].map((el) => (el as HTMLElement).dataset.agentRow ?? (el as HTMLElement).dataset.foldDots)).toEqual(["box/work", "x:worker:box/work"]);
    expect([fold.type, fold.tabIndex]).toEqual(["button", 0]);
    fold.focus();
    await click(fold);
    await land();
    expect([document.activeElement === fold, fold.getAttribute("aria-expanded"), stops().length]).toEqual([true, "true", 5]);
  });

  it("brings in a dot that joins later after the row has slipped under, those there from the start standing still", async () => {
    const { running, land } = motion();
    const todo = task("t", { agents: [agent("work"), helper("busy"), done("old")] });
    await open([todo], [session("work"), session("busy")]);
    const arrivals = () => running.filter((run) => run.el.matches("[data-fold-dots] i"));
    expect([drawn(dots("x:worker:box/work")), arrivals()]).toEqual([["done"], []]);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    await act(async () => {
      upsertSession(session("busy", { state: "idle", status: "idle", updated_at: new Date(Date.now() + 1).toISOString() }));
      putTodo({ ...todo, agents: [agent("work"), helper("busy", { released_at: new Date().toISOString() }), done("old")], updated_at: new Date(Date.now() + 1).toISOString() });
    });
    // the tick first: it holds its place for 700 ms, then slips under its owner
    expect([drawn(dots("x:worker:box/work")), q('[data-agent-row="box/busy"] [data-drawn]') !== null]).toEqual([["done"], true]);
    await act(async () => { vi.advanceTimersByTime(800); });
    const [arrival] = arrivals();
    expect([arrivals().length, arrival?.options.delay]).toEqual([1, 220]);
    await land();
    expect([drawn(dots("x:worker:box/work")), q('[data-agent-row="box/busy"]')]).toEqual([["done", "done"], null]);
  });
});

describe("a goal's root fold", () => {
  const part = (id: string, patch: Partial<Todo> = {}) => task(id, { part_of: "g", agents: [agent(id)], ...patch });
  const goal = task("g");

  it("lists the first 16 of 20 finished subtasks with the press, and the rest once the move has settled", async () => {
    const { land } = motion();
    const over = Array.from({ length: 20 }, (_, i) => part(`p${i}`, finished));
    await open([goal, part("on"), ...over], [session("on")]);
    const listed = () => host.querySelectorAll("[data-task-over] [data-rail-task]").length;
    expect([listed(), drawn(dots("x:root:g")), dots("x:root:g").querySelector("[data-more]")!.textContent]).toEqual([0, ["done", "done", "done", "done"], "+16"]);
    await click(dots("x:root:g"));
    expect(listed()).toBe(16);
    await land();
    expect(listed()).toBe(20);
  });

  it("stands open where nothing under it is at work, so that no goal is a bare line", async () => {
    await open([goal, part("parked", { view: supervised("rest") }), part("past", finished)], [session("parked", { state: "idle", status: "idle" })]);
    expect([dots("x:root:g").getAttribute("aria-expanded"), stops()]).toEqual(["true", ["main", "x:root:g", "parked", "past"]]);
  });
});
