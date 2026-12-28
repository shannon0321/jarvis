// @vitest-environment jsdom
// What a dispatch draws in the conversation (#3700, #5096: cindy's hand-off card): a card for each Agent it handed work
// to, which opens that Agent's own page, never a side panel and never the whole In progress tray.
import { ProjectedFeed } from "./projected-feed.test.support";
import { loadPages } from "../../lib/lazy-page";
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { currentLanguage, initI18n, t } from "../../i18n";
import { getFeedState, type FeedItem, type TaskPlan } from "../../lib/feed";
import { column } from "../../lib/entry";
import { applyCompleteSessions, refreshTodos, reset } from "../../lib/store";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { handoffAgents, lastActive, shortSessionId } from "./Handoff";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const at = "2026-11-10T08:00:00Z";
const conversation = "dispatch-demo";
const agent: Session = { machine_id: "example-computer", session_id: "0f3c2a91-5d7e-4b8a-9c11-2e4f6a8b7ed0", title: "Example Agent", cwd: "/example", state: "working", status: "working", updated_at: at } as Session;
const linked = (id: string, title: string, sessions: Session[], extra: Partial<Todo> = {}): Todo => ({
  id, title, origin: conversation, created_at: at, updated_at: at,
  agents: sessions.map((s) => ({ machine_id: s.machine_id, session_id: s.session_id, title: s.title, linked_at: at })), ...extra,
});
let served: Todo[];
let host: HTMLDivElement;
let root: Root;
const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const cards = () => [...host.querySelectorAll<HTMLElement>("[data-handoff-card]")];

beforeAll(() => loadPages(), 60_000);

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => new Response(JSON.stringify(String(url).includes("/todos") ? { todos: served } : String(url).includes("/items") ? { items: [], to_seq: 0 } : {}), { headers: { "Content-Type": "application/json" } })));
  history.replaceState(null, "", "/persona");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  history.replaceState(null, "", "/");
  for (const id of Object.keys(getFeedState().plans)) delete getFeedState().plans[id];
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function show(item: FeedItem, todos: Todo[], sessions: Session[]) {
  served = todos;
  await act(async () => {
    applyCompleteSessions(sessions);
    await refreshTodos();
  });
  act(() => root.render(<StrictMode><div data-chat-scroll><ProjectedFeed item={item} /></div></StrictMode>));
  await settle();
}

describe("hand-off cards", () => {
  it("one dispatched task: its Agent’s work card opens the exact target", async () => {
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task" }, [linked("example-task", "Example task", [agent])], [agent]);
    const [card] = cards();
    expect(cards()).toHaveLength(1);
    expect(card!.tagName).toBe("BUTTON");
    expect(card!.textContent).toContain("Example Agent");
    expect(card!.querySelector('[data-handoff-wake="created"]')?.textContent).toBe(t("assistant-tasks.work_dispatch"));
    expect(card!.querySelector('[data-handoff-state="working"]')?.textContent).toContain(t("lib-state-labels.working"));
    // the id is only in the tooltip, cindy's short form
    expect(card!.textContent).not.toContain("0f3c2a91");
    expect(card!.getAttribute("title")).toBe("Example Agent · 0f3c2a91…7ed0");
    await act(async () => card!.click());
    await settle();
    expect(location.pathname).toBe(`/s/example-computer/${agent.session_id}`);
  });

  it("a task made of an Agent that was running already says Already active", async () => {
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task", body: { wake: "active" } }, [linked("example-task", "Example task", [agent])], [agent]);
    expect(cards()[0]!.querySelector('[data-handoff-wake="active"]')?.textContent).toBe(t("assistant-tasks.handoff_wake_active"));
  });

  it("a closed Agent the hand-off resumed says Resumed", async () => {
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task", body: { wake: "resumed" } }, [linked("example-task", "Example task", [agent])], [agent]);
    expect(cards()[0]!.querySelector('[data-handoff-wake="resumed"]')?.textContent).toBe(t("assistant-tasks.handoff_wake_resumed"));
  });

  it("a planned task says how the Agent it names came to it, and why a new one was wanted", async () => {
    const [running, resumed, fresh, other] = ["running", "resumed", "fresh", "other"].map((id): Session => ({ ...agent, session_id: id, title: id }));
    const task = (title: string, s: Session, extra: Partial<TaskPlan["tasks"][number]>): TaskPlan["tasks"][number] =>
      ({ title, prompt: "p", cwd: "/example", machine: "example-computer", todo_id: `todo-${s.session_id}`, started_agents: [{ machine_id: s.machine_id, session_id: s.session_id }], ...extra });
    const plan: TaskPlan = { id: "plan-named", conversation, state: "started", created_at: at, tasks: [
      task("Go on", running!, { wake: "active" }), task("Go on later", resumed!, { wake: "resumed" }),
      task("Second opinion", fresh!, { new_agent: "final review" }), task("Something else", other!, {}),
    ] };
    getFeedState().plans[plan.id] = plan;
    const sessions = [running!, resumed!, fresh!, other!];
    await show({ id: "plan-event", conversation, at, kind: "plan", ref: plan.id }, plan.tasks.map((x, i) => linked(x.todo_id!, x.title, [sessions[i]!])), sessions);
    expect(cards().map((c) => c.querySelector("[data-handoff-wake]")?.getAttribute("data-handoff-wake"))).toEqual(["active", "resumed", "created", "created"]);
    expect(cards().map((c) => c.querySelector("[data-handoff-why]")?.textContent)).toEqual([undefined, undefined, t("assistant-tasks.new_agent_why", { why: "final review" }), undefined]);
  });

  // Anchored at its line's time (#11854): the first Agents linked from then on. Before #11854 this held because the
  // card kept the to-do's earliest Agents whatever line it was under; now it holds because the line is the earlier one.
  it("draws the Agents the hand-off went to, not one a later message started (that one has its own card)", async () => {
    const next: Session = { ...agent, session_id: "next-agent", title: "Next Agent" };
    const todo = linked("example-task", "Example task", [agent, next]);
    todo.agents![1]!.linked_at = "2026-11-10T09:00:00Z";
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task", body: { wake: "active", started_agents: [agent] } }, [todo], [agent, next]);
    expect(cards().map((c) => c.getAttribute("data-handoff-card"))).toEqual([`example-computer/${agent.session_id}`]);
  });

  it("before its Agent is up the card is the task's: starting, and it opens the to-do", async () => {
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task" }, [linked("example-task", "Example task", [], { launch_state: "starting" })], []);
    const [card] = cards();
    expect(card!.textContent).toContain("Example task");
    expect(card!.textContent).toContain(t("assistant-tasks.starting_agent"));
    act(() => card!.click());
    expect(column().task).toMatchObject({ id: "example-task" });
  });

  it.each([
    { lang: "zh-Hans", waiting: "等待前置", one: "等前置：Build API", many: "等前置：Build API 等 2 项", starting: "正在启动 Agent", working: "工作中" },
    { lang: "en", waiting: "Waiting on dependencies", one: "Waiting for “Build API” to finish", many: "Waiting for “Build API” and other prerequisites (2 total)", starting: "Starting the agent", working: "Working" },
  ] as const)("draws prerequisite waits and a live launch in $lang", async ({ lang, waiting, one, many, starting, working }) => {
    const previous = currentLanguage();
    await initI18n(lang);
    try {
      const item: FeedItem = { id: "task-event", conversation, at, kind: "task", ref: "verify" };
      const api = linked("api", "Build API", []);
      const ui = linked("ui", "Build UI", []);
      const draft = linked("verify", "Run acceptance checks", [], { after: [api.id, ui.id], plan_id: "verify-plan" });
      for (const [ids, detail] of [[[api.id], one], [[api.id, ui.id], many]] as const) {
        await show(item, [{ ...draft, prerequisite_blockers: [...ids], launch_state: "waiting_prerequisites" }, api, ui], []);
        const card = cards()[0]!;
        expect(card.textContent).toContain(waiting);
        expect(card.querySelector("[data-handoff-prerequisite]")?.textContent).toBe(detail);
        expect(card.querySelector(".busy-motion")).toBeNull();
      }
      await show(item, [{ ...draft, prerequisite_blockers: [], launch_state: "starting" }, api, ui], []);
      expect(cards()[0]!.textContent).toContain(starting);
      expect(cards()[0]!.querySelector(".busy-motion")).not.toBeNull();
      expect(cards()[0]!.querySelector("[data-handoff-prerequisite]")).toBeNull();
      await show(item, [linked("verify", "Run acceptance checks", [agent]), api, ui], [agent]);
      expect(cards()[0]!.querySelector('[data-handoff-state="working"]')?.textContent).toBe(working);
      await show(item, [{ ...draft, prerequisite_blockers: [], done_at: at, start_error: "launcher missing" }, api, ui], []);
      expect(cards()[0]!.querySelector("[data-handoff-failure]")).not.toBeNull();
      expect(cards()[0]!.querySelector(".busy-motion")).toBeNull();
    } finally {
      await initI18n(previous);
    }
  });

  it("a task that did not start says why; one removed since says so and opens nothing", async () => {
    const plan: TaskPlan = { id: "plan-two", conversation, state: "started", created_at: at, tasks: [
      { title: "Broken task", prompt: "a", cwd: "/example", machine: "example-computer", todo_id: "broken-task" },
      { title: "Removed task", prompt: "b", cwd: "/example", machine: "example-computer", todo_id: "removed-task" },
    ] };
    getFeedState().plans[plan.id] = plan;
    await show({ id: "plan-event", conversation, at, kind: "plan", ref: plan.id }, [linked("broken-task", "Broken task", [], { start_error: "launcher missing", done_at: at })], []);
    const [broken, removed] = cards();
    act(() => broken!.click());
    expect(column().task).toMatchObject({ id: "broken-task" });
    // a raw error that names no known cause says to open the task, where it is (#8237)
    expect(broken!.textContent).toContain(t("assistant-tasks.start_failed_details"));
    expect(broken!.textContent).not.toContain("launcher missing");
    expect(removed!.tagName).toBe("DIV");
    expect(removed!.textContent).toContain("Removed task");
    expect(removed!.textContent).toContain(t("assistant-tasks.handoff_gone"));
  });

  it("shows a failed task on an earlier to-do without making its previous to-do the destination", async () => {
    const plan: TaskPlan = { id: "plan-failed", conversation, state: "started", created_at: at, tasks: [
      { title: "Carry on the task", prompt: "a", cwd: "/example", machine: "example-computer", reuse_todo: "previous-task", error: "cannot stop agent example-computer/session on to-do previous-task: exit status 1" },
    ] };
    getFeedState().plans[plan.id] = plan;
    await show({ id: "plan-event", conversation, at, kind: "plan", ref: plan.id }, [linked("previous-task", "Previous task", [agent])], [agent]);
    const [card] = cards();
    expect(card!.tagName).toBe("DIV");
    expect(card!.querySelector("[data-handoff-failure]")?.textContent).toBe(t("assistant-tasks.start_failed_short"));
    act(() => card!.click());
    expect(column()).toEqual({});
  });

  it("wraps the recovery instructions and filenames on an interactive failed launch", async () => {
    const failure = 'The previous workspace has uncommitted changes. Commit or stash them, then retry from the task card. Changed files include "timeout.ts".';
    await show({ id: "task-event", conversation, at, kind: "task", ref: "example-task" }, [linked("example-task", "Example task", [], { start_error: failure, done_at: at })], []);
    const [card] = cards();
    const reason = card!.querySelector("[data-handoff-failure]");
    expect(card!.tagName).toBe("BUTTON");
    expect(reason?.textContent).toContain(failure);
    expect(reason?.classList.contains("break-words")).toBe(true);
    expect(reason?.classList.contains("truncate")).toBe(false);
  });

  describe("a to-do continued by later plans (#11854)", () => {
    // three plans on one to-do: the first made it, the next two continued it; each continuation released the Agent
    // before and cleared the older plan's todo_id, as the hub does (tasks_start.go)
    const hour = (h: number, m = 0) => `2026-11-10T${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:00Z`;
    const session = (id: string, title: string, state: "working" | "idle"): Session => ({ ...agent, session_id: id, title, state, status: state } as Session);
    const first = session("first-agent", "First Agent", "idle");
    const second = session("second-agent", "Second Agent", "idle");
    const third = session("third-agent", "Third Agent", "working");
    const row = (s: Session, linkedAt: string, releasedAt?: string): TodoAgent => ({ machine_id: s.machine_id, session_id: s.session_id, title: s.title, linked_at: linkedAt, released_at: releasedAt });
    const todoWith = (agents: TodoAgent[]): Todo => ({ id: "continued-task", title: "Continued task", origin: conversation, plan_id: "plan-a", created_at: hour(8), updated_at: hour(12), agents });
    const plan = (id: string, at: string, task: Partial<TaskPlan["tasks"][number]>): FeedItem => {
      getFeedState().plans[id] = { id, conversation, state: "started", created_at: at, tasks: [{ title: "Continued task", prompt: "p", cwd: "/example", machine: "example-computer", ...task }] };
      return { id: `${id}-event`, conversation, at, kind: "plan", ref: id };
    };
    const plans = (targets: Session[] = [third]) => ({
      a: plan("plan-a", hour(8), { started_agents: [first] }),
      b: plan("plan-b", hour(9), { reuse_todo: "continued-task", started_agents: [second] }),
      c: plan("plan-c", hour(12), { reuse_todo: "continued-task", todo_id: "continued-task", started_agents: targets }),
    });
    const ids = () => cards().map((c) => c.getAttribute("data-handoff-card"));

    it("the newest plan's card is the running Agent it started, and opens it, not the first stopped one", async () => {
      const { c } = plans();
      const todo = todoWith([row(third, hour(12, 1)), row(second, hour(9, 1), hour(12)), row(first, hour(8, 1), hour(9))]);
      await show(c, [todo], [first, second, third]);
      expect(ids()).toEqual([`example-computer/third-agent`]);
      const [card] = cards();
      expect(card!.textContent).toContain("Third Agent");
        expect(card!.querySelector('[data-handoff-state="working"]')).not.toBeNull();
      await act(async () => card!.click());
      await settle();
      expect(location.pathname).toBe("/s/example-computer/third-agent");
    });

    it("cards under the earlier plans keep the Agents those plans started, the first one included (its todo_id was cleared)", async () => {
      const { a, b } = plans();
      const todo = todoWith([row(third, hour(12, 1)), row(second, hour(9, 1), hour(12)), row(first, hour(8, 1), hour(9))]);
      await show(b, [todo], [first, second, third]);
      expect(ids()).toEqual([`example-computer/second-agent`]);
      act(() => root.render(<StrictMode><div data-chat-scroll><ProjectedFeed item={a} /></div></StrictMode>));
      await settle();
      expect(ids()).toEqual([`example-computer/first-agent`]);
      expect(cards()[0]!.querySelector('[data-handoff-wake="created"]')).not.toBeNull();
    });

    it("before the newest plan's Agent is linked its card says starting, never an older Agent", async () => {
      const { c } = plans([]);
      await show(c, [todoWith([row(second, hour(9, 1), hour(12)), row(first, hour(8, 1), hour(9))])], [first, second]);
      expect(ids()).toEqual(["todo:continued-task"]);
      expect(cards()[0]!.textContent).toContain(t("assistant-tasks.starting_agent"));
      expect(cards()[0]!.textContent).not.toContain("Second Agent");
    });

    it("with every Agent stopped, the newest plan's card is the Agent it started, the latest", async () => {
      const { c } = plans();
      const todo = todoWith([row(third, hour(12, 1), hour(13)), row(second, hour(9, 1), hour(12)), row(first, hour(8, 1), hour(9))]);
      await show(c, [todo], [first, second, { ...third, state: "idle", status: "idle" } as Session]);
      expect(ids()).toEqual([`example-computer/third-agent`]);
    });

    it("several Agents the newest plan started together each get a card; the released older ones none", async () => {
      const fourth = session("fourth-agent", "Fourth Agent", "working");
      const { c } = plans([fourth, third]);
      const todo = todoWith([row(fourth, hour(12, 2)), row(third, hour(12, 1)), row(second, hour(9, 1), hour(12)), row(first, hour(8, 1), hour(9))]);
      await show(c, [todo], [first, second, third, fourth]);
      // in the hub's order (formatTodo: the newest linked first)
      expect(ids()).toEqual([`example-computer/fourth-agent`, `example-computer/third-agent`]);
    });

    // A previous assignment remains independent even when the plans are close together.
    describe("when the previous Agent was linked just before the newest plan's line", () => {
      const justBefore = (releasedAt?: string) => row(second, "2026-11-10T11:59:50Z", releasedAt);

      it("its card says starting until the plan's Agent is linked, not the previous one", async () => {
        const { c } = plans([]);
        await show(c, [todoWith([justBefore("2026-11-10T12:00:20Z"), row(first, hour(8, 1), hour(9))])], [first, second]);
        expect(ids()).toEqual(["todo:continued-task"]);
        expect(cards()[0]!.textContent).toContain(t("assistant-tasks.starting_agent"));
      });

      it("then it is only the plan's Agent, linked soon after", async () => {
        const { c } = plans();
        await show(c, [todoWith([row(third, hour(12, 1)), justBefore("2026-11-10T12:00:20Z"), row(first, hour(8, 1), hour(9))])], [first, second, third]);
        expect(ids()).toEqual([`example-computer/third-agent`]);
      });

      it("or linked more than two minutes later", async () => {
        const { c } = plans();
        await show(c, [todoWith([row(third, hour(12, 5)), justBefore("2026-11-10T12:00:20Z"), row(first, hour(8, 1), hour(9))])], [first, second, third]);
        expect(ids()).toEqual([`example-computer/third-agent`]);
      });
    });
  });

  it("keeps a direct Owner message as prose and reserves handoffs for the work group", async () => {
    await show({ id: "routed-event", conversation, at, kind: "routed", ref: "example-task",
      body: { text: "Go on", new_agent: "next-agent", new_agent_machine: "example-computer" } },
      [linked("example-task", "Example task", [agent])], [agent]);
    expect(host.textContent).toContain("Go on");
    expect(cards()).toHaveLength(0);
  });
});

it("a plan of before, started, open or dismissed, says what it handed out and asks for nothing", () => {
  for (const state of ["started", "open", "dismissed"] as const) {
    const html = renderToStaticMarkup(<ProjectedFeed item={{ id: `f-${state}`, conversation, at, kind: "plan", ref: "p1", body: { plan: { id: "p1", conversation, state, tasks: [{ title: "Add the tests", prompt: "Add them", machine: "box", cwd: "/w" }] } } }} />);
    expect(html).toContain("Add the tests");
    expect(html).not.toContain("data-plan-actions");
  }
});

describe("the card's words", () => {
  it("shortens an id as cindy does", () => {
    expect(shortSessionId("0f3c2a91-5d7e-4b8a-9c11-2e4f6a8b7ed0")).toBe("0f3c2a91…7ed0");
    expect(shortSessionId("short-id")).toBe("short-id");
    expect(shortSessionId("codex-5825a4f2-5d7e-4b8a-9c11-2e4f6a8b7ed0")).toBe("codex-5825a4f2…7ed0");
    expect(shortSessionId("agy-6183a4f2-5d7e-4b8a-9c11-2e4f6a8b7ed0")).toBe("agy-6183a4f2…7ed0");
  });

  it("says when the Agent was last active", () => {
    const now = Date.parse(at);
    expect(lastActive({ activity_at: new Date(now - 10_000).toISOString() }, now)).toBe(t("assistant-tasks.handoff_active_now"));
    expect(lastActive({ updated_at: new Date(now - 5 * 60_000).toISOString() }, now)).toMatch(/5/);
    expect(lastActive({}, now)).toBeUndefined();
  });
});

describe("which Agents a card stands for (#11854)", () => {
  const row = (id: string, linkedAt: string, extra: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "example-computer", session_id: id, linked_at: linkedAt, ...extra });
  const names = (agents: TodoAgent[]) => agents.map((a) => a.session_id);

  it("without an anchor: the newest batch still linked, not the first", () => {
    const agents = [row("old", "2026-11-10T08:00:00Z", { released_at: "2026-11-10T09:00:00Z" }), row("new", "2026-11-10T12:00:00Z"), row("new-too", "2026-11-10T12:01:00Z")];
    expect(names(handoffAgents(agents))).toEqual(["new", "new-too"]);
  });

  it("keeps the released assignment readable after all its workers leave", () => {
    const agents = [row("first", "2026-11-10T08:00:00Z", { released_at: "2026-11-10T09:00:00Z" }), row("last", "2026-11-10T09:00:00Z", { released_at: "2026-11-10T12:00:00Z" })];
    expect(names(handoffAgents(agents))).toEqual(["first", "last"]);
  });

  it("keeps workers who belong to the assignment regardless of when they were linked", () => {
    const agents = [row("first", "2026-11-10T08:00:00Z"), row("failed", "2026-11-10T09:00:30Z", { start_error: "x" }), row("next", "2026-11-11T09:05:00Z")];
    expect(names(handoffAgents(agents))).toEqual(["first", "next"]);
  });
});
