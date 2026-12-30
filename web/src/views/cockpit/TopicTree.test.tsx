// @vitest-environment jsdom
// A goal with topics, subtasks with subtasks of their own, on the goal's page: each topic one node that opens its parts
// where it stands, which ones open by themselves as the tree grows, and the way down to a part and back. The store is real,
// the hub faked, the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { column, useColumn } from "../../lib/entry";
import { getState, putTodo, reset } from "../../lib/store";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { ColumnPage } from "./RailHost";
import { TaskPage } from "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = new Date().toISOString(), ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const link = (id: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "mac", session_id: id, linked_at: at, ...patch }) as TodoAgent;
const session = (id: string, state: string): Session => ({ machine_id: "mac", session_id: id, title: `Title of ${id}`, cwd: "/w/app", status: state, state, updated_at: at }) as Session;
let made = 0;
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: `Task ${id}`, origin: "main", created_at: ago(600 - made++), updated_at: at, view: todoView("agent_running"), ...patch }) as Todo;
const question = (id: string, sid: string) => ({ id, kind: "question", machine_id: "mac", session_id: sid, created_at: at, questions: [{ question: `Question ${id}?` }] }) as Interaction;

const completed = { done_at: at, view: todoView("completed") };
const waits = { view: todoView("parked", { next_actor: "external", gate: { label: "CI" } }) };
/** `n` slices of topic `parent`, each with an Agent of its own, and the sessions those are at work in. */
const slices = (parent: string, n: number) => Array.from({ length: n }, (_, i) => task(`${parent}-${i}`, { part_of: parent, agents: [link(`${parent}-${i}`)] }));
const working = (todos: Todo[]) => todos.flatMap((todo) => todo.agents ?? []).map((a) => session(a.session_id, "working"));

// a goal of one topic and one subtask of its own: the topic has two at work, one that waits and one that is over
const goal = task("swarm", { title: "Release" });
const topic = task("polish", { title: "Visual polish", part_of: "swarm" });
const layout = task("layout", { part_of: "polish", agents: [link("layout")] });
const type = task("type", { part_of: "polish", agents: [link("type")] });
const contrast = task("contrast", { part_of: "polish", agents: [link("contrast")], ...waits });
const icons = task("icons", { part_of: "polish", ...completed });
const solo = task("solo", { part_of: "swarm", agents: [link("solo")] });
const small = [goal, topic, layout, type, contrast, icons, solo];
// a large one, past two topics: two at work, and one that waits beside a subtask of the goal's that waits too
const large = () => {
  const topics = [task("a", { part_of: "swarm" }), task("b", { part_of: "swarm" }), task("c", { part_of: "swarm", ...waits })];
  const running = [...slices("a", 2), ...slices("b", 2)];
  const waiting = [task("c-0", { part_of: "c", agents: [link("c-0")], ...waits }), task("parked", { part_of: "swarm", agents: [link("parked")], ...waits })];
  return { todos: [goal, ...topics, ...running, ...waiting], sessions: [...working(running), session("c-0", "idle"), session("parked", "idle")] };
};
const smallSessions = [session("layout", "working"), session("type", "working"), session("contrast", "idle"), session("solo", "working")];

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const load = (todos: Todo[], sessions: Session[], interactions: Interaction[] = []) => Object.assign(getState(), { assistant: { machine_id: "mac", main: "main", conversations: [] }, todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
  machines: [{ id: "mac", name: "MacBook", online: true }], sessions: { mac: sessions }, interactions });
const open = async (todos: Todo[], sessions: Session[], interactions: Interaction[] = [], agent?: string) => {
  load(todos, sessions, interactions);
  await act(async () => root.render(<MissionProvider><TaskPage id={todos[0].id} title="" agent={agent ? { mid: "mac", sid: agent } : undefined} /></MissionProvider>));
  await settle();
};
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const click = async (el: Element | null | undefined) => { await act(async () => (el as HTMLElement).click()); await settle(); };
/** An item of the root's menu. */
const choose = async (label: string) => {
  await click(q(".ut-more-btn"));
  await click([...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((item) => item.textContent === label));
};
/** The goal root's dots, behind which its waiting and finished subtasks and topics stand. */
const rootDots = () => q<HTMLButtonElement>('[data-fold-dots="x:root:swarm"]')!;
const node = (id: string) => q(`[data-flip="grp:${id}"] [data-group-node]`)!;
const toggle = (id: string) => q<HTMLButtonElement>(`[data-branch-head="grp:${id}"]`)!;
const opened = (id: string) => toggle(id).getAttribute("aria-expanded") === "true";
const row = (id: string) => q<HTMLButtonElement>(`[data-rail-task="${id}"]`);
const spinners = () => [...host.querySelectorAll("[data-spinner]")].map((el) => {
  const row = el.closest<HTMLElement>("[data-task-heading], [data-worker-agent], [data-agent-row]");
  return row?.dataset.workerAgent ?? row?.dataset.agentRow ?? (row ? "heading" : "");
});

beforeEach(() => {
  made = 0;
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
});

describe("a topic in a goal", () => {
  it("is one node with a still mark and its progress, its parts in place; shut, a line of dots and who is at them", async () => {
    await open(small, smallSessions);
    expect([node("polish").querySelector(".ck-title")!.textContent, node("polish").querySelector(".ck-end")!.textContent]).toEqual(["Visual polish", "1/4"]);
    // open while the tree is small: its parts stand under it, so no second count of them beside it
    expect([opened("polish"), node("polish").querySelector("[data-group-parts]")]).toEqual([true, null]);
    expect(node("polish").querySelector("[data-spinner]")).toBeNull();
    expect(node("polish").querySelector("[data-mark]")!.getAttribute("data-mark")).toBe("live");
    // a part at work turns once, under the topic
    expect([row("layout")!.closest(".ut-u")!.getAttribute("data-up"), row("layout")!.closest(".ut-u")!.getAttribute("data-d")]).toEqual(["grp:polish", "2"]);
    expect(spinners().sort()).toEqual(["heading", "mac/layout", "mac/solo", "mac/type"]);
    // open, it lists all of them where they hang, at work, then waiting, then over: the topic is the fold, so no row
    // stands there only to be pressed, and its line has no dots of its own
    expect([...host.querySelectorAll<HTMLElement>('[data-up="grp:polish"] [data-rail-task]')].map((el) => el.dataset.railTask)).toEqual(["layout", "type", "contrast", "icons"]);
    expect([q('[data-branch-head^="gwait:"], [data-branch-head^="gdone:"]'), node("polish").closest(".ut-u")!.querySelector("[data-fold-dots]")]).toEqual([null, null]);
    // sheets never nest: the topic's parts lie on one
    expect(host.querySelectorAll("[data-sheet] [data-sheet]")).toHaveLength(0);
    expect(row("layout")!.closest("[data-sheet]")!.getAttribute("data-sheet")).toBe("grp:polish");

    await click(toggle("polish"));
    expect([opened("polish"), row("layout"), row("icons")]).toEqual([false, null, null]);
    const parts = node("polish").querySelector<HTMLElement>("[data-group-parts]")!;
    expect([...parts.querySelectorAll("[data-part]")].map((dot) => dot.getAttribute("data-part"))).toEqual(["done", "live", "live", "rest"]);
    expect(parts.querySelector(".ck-words")!.textContent).toBe(t("cockpit.parts_live", { count: 2 }));
    expect(node("polish").querySelector("[data-spinner]")).toBeNull();
    // its page is a button of its own, always there
    const page = node("polish").querySelector<HTMLButtonElement>(".ut-node-action")!;
    expect(page.getAttribute("aria-label")).toBe(t("cockpit.open_group"));
    await click(page);
    expect(column().task).toEqual({ id: "polish", title: "Visual polish" });
  });

  it("shows a topic whose parts all wait without a second word for it, and one that is over shut among the finished", async () => {
    // as the manager files a topic whose parts all wait
    const later = task("later", { part_of: "swarm", title: "Later", ...waits });
    const done = task("shipped", { part_of: "swarm", title: "Shipped", ...completed });
    await open([goal, later, task("w1", { part_of: "later", ...waits }), task("w2", { part_of: "later", ...waits }), done, task("s1", { part_of: "shipped", ...completed })], []);
    // nothing at work under the root, so what it holds stands open
    expect([rootDots().getAttribute("aria-expanded"), toggle("later").closest("[data-sheet]")!.getAttribute("data-sheet")]).toEqual(["true", "x:root:swarm"]);
    // shut, its second line says what it waits for, as the manager says it of the topic
    expect([opened("later"), node("later").querySelector("[data-group-parts] .ck-words")!.textContent]).toEqual([false, expect.stringContaining("CI")]);
    await click(toggle("later"));
    expect([row("w1") !== null, row("w2") !== null, q('[data-branch-head="gwait:later"]')]).toEqual([true, true, null]);
    expect(row("w1")!.closest(".ut-u")!.getAttribute("data-d")).toBe("2");
    // nothing left open: the finished ones stand open, and the topic among them is shut
    await act(async () => { putTodo({ ...later, updated_at: new Date(Date.now() + 1).toISOString(), ...completed }); });
    await settle();
    expect([opened("shipped"), node("shipped").querySelector("[data-group-parts]"), row("s1")]).toEqual([false, null, null]);
    await click(toggle("shipped"));
    expect(row("s1")!.closest(".ut-u")!.getAttribute("data-up")).toBe("grp:shipped");
    expect(host.querySelectorAll("[data-sheet] [data-sheet]")).toHaveLength(0);
  });

  it("hangs what a part brought in under it, in a topic behind the root's dots as anywhere", async () => {
    const later = task("later", { part_of: "swarm", title: "Later", ...waits });
    const helped = task("w1", { part_of: "later", ...waits, agents: [link("w1"), link("helper", { source: "spawned", via: "mac/w1", title: "probe" })] });
    await open([goal, later, helped, solo], [session("w1", "idle"), session("helper", "working"), session("solo", "working")]);
    expect([rootDots().getAttribute("aria-expanded"), q('[data-branch-head="grp:later"]')]).toEqual(["false", null]);
    await click(rootDots());
    await click(toggle("later"));
    const helper = q('[data-agent-row="mac/helper"]')!;
    expect([helper.closest(".ut-u")!.getAttribute("data-up"), helper.closest(".ut-u")!.getAttribute("data-d"), helper.textContent!.includes("↳")]).toEqual(["w1", "3", false]);
    expect(row("w1")!.closest(".ut-u")!.querySelector(".ut-child-stem")).not.toBeNull();
  });

  it("opens by itself only what asks, has failed or holds the Agent in the middle once the tree is large, and keeps what was pressed", async () => {
    const topics = ["a", "b", "c", "d"].map((id) => task(id, { part_of: "swarm" }));
    const under = ["a", "b", "c", "d"].flatMap((id) => slices(id, 3));
    // one asks, one broke off, one has the Agent that has the middle
    under[0] = { ...under[0], view: todoView("agent_asks") };
    under[3] = { ...under[3], start_error: "No such folder", view: todoView("failed_start") };
    await open([goal, ...topics, ...under], working(under), [question("one", "a-0")], "c-1");
    expect(["a", "b", "c", "d"].map(opened)).toEqual([true, true, true, false]);
    // the ones that ask or failed stand on top
    expect([...host.querySelectorAll<HTMLElement>('[data-task-parts] > .ut-u[data-up="root"]')].map((el) => el.dataset.flip).slice(0, 2).sort()).toEqual(["grp:a", "grp:b"]);
    await click(toggle("a"));
    await click(toggle("d"));
    await act(async () => { putTodo({ ...under[5], title: "Renamed", updated_at: new Date(Date.now() + 1).toISOString() }); });
    await settle();
    expect(["a", "b", "c", "d"].map(opened)).toEqual([false, true, true, true]);
    // shut, a topic's question is still a press away
    expect(node("a").querySelector("[data-ask]")).not.toBeNull();
  });

  it("opens and shuts every topic and fold with the root's menu", async () => {
    await open(small, smallSessions);
    await choose(t("cockpit.tree_collapse_all"));
    expect([opened("polish"), row("layout")]).toEqual([false, null]);
    await choose(t("cockpit.tree_expand_all"));
    expect([opened("polish"), ...["layout", "contrast", "icons"].map((id) => row(id) !== null)]).toEqual([true, true, true, true]);
  });

  it.each<[string, string | undefined, boolean]>([
    ["nothing in the middle", undefined, false],
    ["a part at work in the middle", "a-0", false],
    ["a waiting subtask in the middle", "parked", true],
    ["a part of a waiting topic in the middle", "c-0", true],
  ])("starts the goal root's fold shut while work is under way, unless it holds the Agent in the middle: %s", async (_, agent, opens) => {
    const { todos, sessions } = large();
    await open(todos, sessions, [], agent);
    expect([rootDots().getAttribute("aria-expanded"), row("parked") !== null]).toEqual([String(opens), opens]);
    // the Agent's topic in it stands open as well
    expect(q('[data-branch-head="grp:c"]')?.getAttribute("aria-expanded")).toBe(opens ? String(agent === "c-0") : undefined);
  });

  it("keeps the root's fold as it was pressed, whatever is in the middle, and the root's menu moves it", async () => {
    const { todos, sessions } = large();
    await open(todos, sessions, [], "parked");
    await click(rootDots());
    await act(async () => { putTodo({ ...todos[1], title: "Renamed", updated_at: new Date(Date.now() + 1).toISOString() }); });
    await settle();
    expect([rootDots().getAttribute("aria-expanded"), row("parked")]).toEqual(["false", null]);
    await choose(t("cockpit.tree_expand_all"));
    expect([rootDots().getAttribute("aria-expanded"), row("parked") !== null]).toEqual(["true", true]);
    await choose(t("cockpit.tree_collapse_all"));
    expect(rootDots().getAttribute("aria-expanded")).toBe("false");
  });

  // a large tree, three topics at work; under "c" a part with an Agent on it, one it let go of and a helper that is through,
  // a part that is over, and one more at work
  const left = { released_at: at };
  const crowd = () => {
    const topics = ["a", "b", "c"].map((id) => task(id, { part_of: "swarm" }));
    const on = task("c-on", { part_of: "c", agents: [link("c-on"), link("c-left", left), link("c-probe", { source: "spawned", via: "mac/c-on", ...left })] });
    const over = task("c-over", { part_of: "c", agents: [link("c-over", left)], ...completed });
    const busy = [...slices("a", 2), ...slices("b", 2), ...slices("c", 1)];
    return { todos: [goal, ...topics, ...busy, on, over], sessions: [...working(busy), session("c-on", "idle"), session("c-left", "idle"), session("c-over", "idle"), session("c-probe", "idle")] };
  };

  it.each<[string, string, boolean]>([
    ["on a part of it", "c-on", true],
    ["let go of by a part of it", "c-left", false],
    ["of a part that is over", "c-over", false],
    ["a finished helper in a fold nobody opened", "c-probe", false],
  ])("opens a topic of a large tree for the Agent in the middle only while the topic has it: %s", async (_, agent, opens) => {
    const { todos, sessions } = crowd();
    await open(todos, sessions, [], agent);
    expect(opened("c")).toBe(opens);
  });

  it("keeps a topic open for the finished helper pressed in a fold the owner opened there", async () => {
    const { todos, sessions } = crowd();
    await open(todos, sessions, [], "c-on");
    await click(q('[data-fold-dots="x:c-on"]'));
    await open(todos, sessions, [], "c-probe");
    expect([opened("c"), q('[data-agent-row="mac/c-probe"]') !== null]).toEqual([true, true]);
  });

  it("keeps a topic open through the completion of its Agent's part, and shuts it once that is seen", async () => {
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, 0, 320, 20));
    const { todos, sessions } = crowd();
    await open(todos, sessions, [], "c-on");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const part = todos.find((todo) => todo.id === "c-on")!;
    await act(async () => { putTodo({ ...part, updated_at: new Date(Date.now() + 1).toISOString(), ...completed, agents: [link("c-on", left)] }); });
    expect([opened("c"), row("c-on")?.closest(".ut-u")?.querySelector("[data-fresh-done]") != null]).toEqual([true, true]);
    await act(async () => { vi.advanceTimersByTime(800); });
    expect(opened("c")).toBe(false);
  });

  describe("shut", () => {
    let trunks: Map<string, Keyframe[]>;
    beforeEach(() => {
      trunks = new Map();
      Element.prototype.animate = function (this: HTMLElement, frames) {
        if (this.dataset.line) trunks.set(this.dataset.line, frames as Keyframe[]);
        return { finished: new Promise(() => {}), cancel() {} } as unknown as Animation;
      };
      // jsdom lays nothing out: the tree's units stacked as they stand, a topic higher once it is shut, and its mark in it
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
        const units = [...host.querySelectorAll<HTMLElement>("[data-flip]")].filter((el) => !el.closest("[data-plates]"));
        const shut = (unit: Element) => unit.querySelector(":scope > [data-group-node][data-two-line]") !== null;
        const height = (unit: Element) => shut(unit) ? 56 : 44;
        const top = (el: Element) => units.filter((u) => !u.contains(el) && el.compareDocumentPosition(u) & Node.DOCUMENT_POSITION_PRECEDING).reduce((sum, u) => sum + height(u), 0);
        if (this.matches("[data-flip]")) return new DOMRect(0, top(this), 360, height(this));
        if (this.matches("[data-sheet]")) return new DOMRect(0, top(this), 360, units.filter((u) => this.contains(u)).reduce((sum, u) => sum + height(u), 0));
        const unit = this.closest("[data-flip]");
        if (unit && this.matches(".ut-node-mark")) return new DOMRect(36, top(unit) + (shut(unit) ? 8 : 12), 16, 22);
        return new DOMRect(0, 0, 360, 4000);
      });
    });
    afterEach(() => { delete (Element.prototype as Partial<Element>).animate; });

    const markFoot = (id: string) => node(id).querySelector(".ut-node-mark")!.getBoundingClientRect().bottom;
    /** Where the moving trunk under topic `id` is drawn from and to, on the first frame or the last. */
    const trunk = (id: string, frame: 0 | -1) => {
      const [, y, scale] = /translateY\((-?[\d.]+)px\) scaleY\(([\d.]+)\)/.exec(String(trunks.get(`grp:${id}`)!.at(frame)!.transform))!;
      return [Number(y), Number(y) + 100 * Number(scale)];
    };

    it("leaves none of its trunk beside its second line when its sheet has rolled up", async () => {
      await open(small, smallSessions);
      const foot = markFoot("polish");
      await click(toggle("polish"));
      expect(trunk("polish", 0)[0]).toBeCloseTo(foot, 1);
      const [from, to] = trunk("polish", -1);
      expect(to - from).toBe(0);
    });

    it("draws the trunk of a topic behind the root's dots back to the foot of its mark", async () => {
      const { todos, sessions } = large();
      await open(todos, sessions);
      await click(rootDots());
      await click(toggle("c"));
      await click(toggle("c"));
      expect(trunk("c", -1)).toEqual([markFoot("c"), markFoot("c")]);
    });
  });

  it("holds a part that finishes in place with its unread dot before it goes to the finished ones", async () => {
    // on screen, as far as the hold can tell
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, 0, 320, 20));
    await open(small, smallSessions);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    await act(async () => { putTodo({ ...layout, updated_at: new Date(Date.now() + 1).toISOString(), ...completed }); });
    const held = () => row("layout")?.closest<HTMLElement>(".ut-u");
    expect([held()?.getAttribute("data-up"), held()?.querySelector("[data-fresh-done]") !== null]).toEqual(["grp:polish", true]);
    expect(held()?.querySelector('span[data-state="unread"][data-shape="dot"]')).toBeTruthy();
    expect(node("polish").querySelector(".ck-end")!.textContent).toBe("2/4");
    await act(async () => { vi.advanceTimersByTime(800); });
    // then it goes among the finished ones, at the bottom of the topic, newest first
    expect([...host.querySelectorAll<HTMLElement>('[data-up="grp:polish"] [data-rail-task]')].map((el) => el.dataset.railTask)).toEqual(["type", "contrast", "layout", "icons"]);
    expect(row("layout")!.closest(".ut-u")!.querySelector("[data-fresh-done]")).toBeNull();
  });

  // the manager files the topic by its parts, which all wait; the Agent of a finished one goes on all the same
  it.each([["a wait of its own", waits], ["nothing to say", { view: todoView("rest") }]])("shut, says it is at work under its working mark while only that Agent is: filed with %s", async (_, filed) => {
    const later = task("polish", { title: "Visual polish", part_of: "swarm", ...filed });
    await open([goal, later, { ...icons, agents: [link("icons")] }, contrast, solo], [session("icons", "working"), session("solo", "working")]);
    await click(toggle("polish"));
    expect([node("polish").querySelector("[data-mark]")!.getAttribute("data-mark"), node("polish").querySelector("[data-group-parts] .ck-words")!.textContent])
      .toEqual(["live", t("cockpit.zone_active")]);
  });

  it("draws an Agent that goes on after its part closed once, under the topic it was in", async () => {
    const closed = { ...icons, agents: [link("icons")] };
    await open([goal, topic, layout, closed, solo], [session("layout", "working"), session("icons", "working"), session("solo", "working")]);
    const rows = [...host.querySelectorAll<HTMLElement>('[data-agent-row="mac/icons"]')];
    expect([rows.length, rows[0]?.closest(".ut-u")?.getAttribute("data-up")]).toEqual([1, "grp:polish"]);
    await click(toggle("polish"));
    expect(q('[data-agent-row="mac/icons"]')).toBeNull();
  });
});

describe("down a goal and back", () => {
  it("steps from a part to its topic, to the goal, to the list of all", async () => {
    load(small, smallSessions);
    const Column = () => <ColumnPage column={useColumn()} />;
    history.replaceState(null, "", "/");
    await act(async () => root.render(<MissionProvider><Column /></MissionProvider>));
    await settle();
    await click(row("swarm"));
    await click(node("polish").querySelector(".ut-node-action"));
    await click(row("layout"));
    const back = () => q<HTMLButtonElement>("[data-page-back]");
    const step = async () => {
      await act(async () => { back()!.click(); await new Promise((r) => window.addEventListener("popstate", r, { once: true })); });
      await settle();
    };
    expect([column().task?.id, back()!.textContent]).toEqual(["layout", "Visual polish"]);
    await step();
    expect([column().task?.id, back()!.textContent]).toEqual(["polish", "Release"]);
    await step();
    expect([column().task?.id, back()!.textContent]).toEqual(["swarm", t("cockpit.palette_tasks")]);
    await step();
    expect([column().task ?? null, back()]).toEqual([null, null]);
  });
});
