// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Todo, TodoAgent, TodoDecision } from "../lib/todos";
import type { Machine, Session } from "../lib/types";
import { t } from "../i18n";
import { ApiError } from "../lib/api";
import { clock } from "../lib/format";
import type { TodoSummary } from "../lib/todo-view-wire";
import { isolateBlock, patched } from "../test-support/shared-suite";
import { todoView } from "../test-support/todo-view";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
const agentDrilldownStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  agentDrilldownStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const { getState } = await import("../lib/store");
const { column } = await import("../lib/entry");
const { TaskDetails, foldDetails, unfoldDetails } = await import("../test-support/task-details");
afterEach(() => { history.pushState(null, "", "/"); foldDetails(); });
const countsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  countsStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const decisionsFoldStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  decisionsFoldStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const { t: tDecisionsFold } = await import("../i18n");
const detailColumnStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const media = vi.hoisted(() => {
  const state = { narrow: false };
  detailColumnStubs.matchMedia = ((query: string) => ({
    matches: query === "(max-width: 767px)" && state.narrow, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  }));
  return state;
});
const { t: tDetailColumn } = await import("../i18n");
const failedStartStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  failedStartStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const loadStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  loadStubs.matchMedia = ((media: string) => ({
    matches: false, media, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  }));
});
const membersStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  membersStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const narrowKeyboardStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  narrowKeyboardStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
// the window's width, as the media queries read it (a phone's unless a case sets it)
const narrowListStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const screen = vi.hoisted(() => ({ width: 390 }));
vi.hoisted(() => {
  const px = (q: string, k: string) => Number(new RegExp(`\\(${k}-width:\\s*(\\d+)px\\)`).exec(q)?.[1] ?? NaN);
  narrowListStubs.matchMedia = ((query: string) => ({
    get matches() {
      const max = px(query, "max"), min = px(query, "min");
      return Number.isFinite(max) ? screen.width <= max : Number.isFinite(min) ? screen.width >= min : false;
    },
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const offlineStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  offlineStubs.matchMedia = ((media: string) => ({
    matches: false, media, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  }));
});
const ownerMarkStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  ownerMarkStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  ownerMarkStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const parkedStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  parkedStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const readOnlyStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  readOnlyStubs.matchMedia = ((query: string) => ({
    matches: false, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  }));
});
const { getState: getStateReadOnly, putTodo: putTodoReadOnly } = await import("../lib/store");
const refreshStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  refreshStubs.matchMedia = (media: string) => ({
    matches: false, media, onchange: null, addListener() {}, removeListener() {},
    addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
  });
  refreshStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
});
const { getState: getStateRefresh, putTodo: putTodoRefresh } = await import("../lib/store");
const { setToken, getToken } = await import("../lib/api");
const { t: tRefresh } = await import("../i18n");
const requestStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  requestStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  requestStubs.matchMedia = ((media: string) => ({
    matches: false, media, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  }));
});

const responsibleStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  responsibleStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const stepsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  stepsStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  stepsStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const { initI18n: initI18nSteps } = await import("../i18n");
const supervisorStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  supervisorStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
const threadStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  threadStubs.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
});
vi.mock("../lib/api", async (importOriginal) => swapped.mock("../lib/api", await importOriginal<object>(), ["api"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// An Agent opened from a to-do's page is a drill-down (#12055, the rule of #9971): its Agent rows open the Agent's page
// on top of the to-do's, and the new entry names the to-do's address, so the page offers "Came from … · click to
// return" and the sidebar keeps To-dos lit (lib/handoff.ts openFromPage). The hub is faked; the data made up.
describe("agent drilldown", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = agentDrilldownStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const click = async (el: Element | undefined | null) => {
    expect(el, "element").toBeTruthy();
    await act(async () => (el as HTMLElement).click());
    await flush();
  };

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const todo: Todo = { id: "t1", title: "Tidy the release checklist", created_at: iso(7_200_000), updated_at: iso(3_600_000) };

  const session = (sid: string, title: string) => ({ machine_id: "m1", session_id: sid, title, status: "idle", state: "idle" }) as Session;

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  beforeEach(() => {
    api.mockReset();
    api.mockImplementation(async (path: string) => (path === "/todos" ? { todos: getState().todos } : {}));
    seed({
      todos: [todo],
      todosLoaded: true,
      machines: [{ id: "m1", name: "Example computer", online: true }],
      sessions: { m1: [session("s1", "First Agent"), session("s2", "Second Agent")] },
    });
    history.replaceState(null, "", "/todos?id=t1");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    history.replaceState(null, "", "/");
    vi.restoreAllMocks();
  });

  describe("an Agent opened from a to-do's page (#12055)", () => {
    it("takes the middle of the page from the row it has there, and the column stays as it was", async () => {
      seed({ todos: [{ ...todo, agents: [{ machine_id: "m1", session_id: "s1", linked_at: iso(1000) }] }] });
      await act(async () => root.render(<TaskDetails selectedId="t1" />));
      await flush();
      const row = document.querySelector("[data-task-people] [data-agent-row]");
      const depth = history.length;
      await click(row);
      expect(location.pathname).toBe("/s/m1/s1");
      expect(history.length).toBe(depth + 1);
      expect(column().task).toBeNull();
    });
  });
});

// A to-do's Decisions fold (#6447): the first five at first with Show all under
// them, the header's fold-all button (the Agents title row's icon) folding the list away and opening it whole, the count
// unchanged, nothing asked of the hub, and each to-do opening at the first five again. The hub is faked; the data made up.
describe("decisions fold", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = decisionsFoldStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const click = async (el: Element | undefined | null) => {
    expect(el, "element").toBeTruthy();
    await act(async () => (el as HTMLElement).click());
    await flush();
  };

  const section = () => document.querySelector<HTMLElement>("[data-testid=todo-decisions]")!;

  const rows = () => section().querySelectorAll("ol > li").length;

  const fold = () => section().querySelector<HTMLButtonElement>("[data-testid=todo-decisions-fold]");

  /** Which way the arrows of the fold-all button point: together (Collapse all) or apart (Expand all). */
  const pointsApart = (b: Element | null | undefined) => b!.querySelector('[data-turn="fold-unfold"]')!.hasAttribute("data-on");

  const more = () => section().querySelector<HTMLButtonElement>("[data-testid=todo-decisions-more]");

  const count = () => section().querySelector("[data-testid=todo-decisions-count]")?.textContent;

  const tip = () => section().querySelector("[data-testid=todo-decisions-fold-tip]")?.textContent;

  const decisionReads = () => api.mock.calls.filter(([path]) => path.includes("/decisions")).length;

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const todo = (id: string, title: string): Todo => ({ id, title, created_at: iso(7_200_000), updated_at: iso(3_600_000) });

  const decision = (todoId: string, n: number, patch: Partial<TodoDecision> = {}): TodoDecision => ({
    id: `${todoId}-d${n}`, todo_id: todoId, question: `Question ${n}?`, choice: `Choice ${n}`, reason: "", source: "manual",
    source_machine: "", source_session: "", source_message: "", supersedes_id: "", superseded_by: "",
    created_at: iso(3_600_000 - n * 1000), ...patch,
  });

  // t1: twelve decisions, the first revised by the last, so eleven are in effect; t2: three
  const lists: Record<string, TodoDecision[]> = {};

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  const open = async (id: string) => {
    await act(async () => root.render(<TaskDetails selectedId={id} />));
    await flush();
  };

  beforeEach(() => {
    api.mockReset();
    lists.t1 = Array.from({ length: 12 }, (_, i) => decision("t1", i + 1));
    lists.t1[0] = { ...lists.t1[0], superseded_by: "t1-d12" };
    lists.t1[11] = { ...lists.t1[11], supersedes_id: "t1-d1" };
    lists.t2 = Array.from({ length: 3 }, (_, i) => decision("t2", i + 1));
    lists.t3 = [];
    api.mockImplementation(async (path: string) => {
      const m = /^\/todos\/([^/]+)\/decisions/.exec(path);
      return m ? { decisions: lists[m[1]] ?? [] } : {};
    });
    seed({ todos: [todo("t1", "Weather app release"), todo("t2", "Blog move"), todo("t3", "Backups")], todosLoaded: true, machines: [], sessions: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    vi.restoreAllMocks();
  });

  describe("a to-do's decisions", () => {
    it("show the first five, with Show all under them, and count every one in effect", async () => {
      await open("t1");
      expect(count()).toBe("11");
      expect(rows()).toBe(5);
      expect(section().textContent).toContain("Question 2?");
      expect(section().textContent).not.toContain("Question 7?");
      expect(more()?.textContent).toBe(tDecisionsFold("todos.decisions_show_all", { count: 11 }));
      expect(more()?.getAttribute("aria-expanded")).toBe("false");
    });

    it("open whole with Show all, and go back to the first five", async () => {
      await open("t1");
      await click(more());
      expect(rows()).toBe(11);
      expect(more()?.textContent).toBe(tDecisionsFold("todos.decisions_show_first", { count: 5 }));
      await click(more());
      expect(rows()).toBe(5);
    });

    it("fold away with the fold-all button and open whole again, the count and the hub untouched", async () => {
      await open("t1");
      const reads = decisionReads();
      expect(fold()?.getAttribute("aria-label")).toBe(tDecisionsFold("todos.decisions_fold"));
      expect(tip()).toBe(tDecisionsFold("todos.decisions_fold"));
      expect(pointsApart(fold())).toBe(false);

      await click(fold());
      expect(rows()).toBe(0);
      expect(more()).toBeNull();
      expect(count()).toBe("11");
      expect(fold()?.getAttribute("aria-label")).toBe(tDecisionsFold("todos.decisions_expand"));
      expect(tip()).toBe(tDecisionsFold("todos.decisions_expand"));
      expect(pointsApart(fold())).toBe(true);

      await click(fold());
      expect(rows()).toBe(11);
      expect(fold()?.getAttribute("aria-label")).toBe(tDecisionsFold("todos.decisions_fold"));
      expect(pointsApart(fold())).toBe(false);
      expect(decisionReads()).toBe(reads);
    });

    it("fold from the first five straight away", async () => {
      await open("t1");
      await click(fold());
      expect(rows()).toBe(0);
    });

    it("show a short list whole, with no Show all, and still fold it", async () => {
      await open("t2");
      expect(rows()).toBe(3);
      expect(more()).toBeNull();
      await click(fold());
      expect(rows()).toBe(0);
    });

    it("labels owner and supervisor calls, keeping worker implementation notes out of the two groups", async () => {
      lists.t2 = [
        decision("t2", 1, { source: "manual" }),
        decision("t2", 2, { source: "agent", actor: "supervisor", reason: "Follow the existing policy" }),
        decision("t2", 3, { source: "agent", actor: "worker" }),
      ];
      await open("t2");
      const owner = section().querySelector('[data-decision-actor="owner"]');
      expect(owner?.textContent).toContain("你拍板");
      const supervisor = section().querySelector('[data-decision-actor="supervisor"]');
      expect(supervisor?.textContent).toContain("督办 Agent 代决");
      expect(supervisor?.textContent).toContain("Follow the existing policy");
      expect(section().textContent).not.toContain("Question 3?");
      expect(count()).toBe("2");
      // one under the other, each the whole width: the column is narrow in the widest window
      expect(owner!.parentElement!.className).not.toContain("grid-cols");
    });

    it("keeps the less frequent actor visible inside the five-row preview", async () => {
      lists.t1[9] = { ...lists.t1[9], source: "supervisor" };
      await open("t1");
      expect(rows()).toBe(5);
      expect(section().querySelector('[data-decision-actor="supervisor"]')?.textContent).toContain("Question 10?");
      await click(more());
      expect(rows()).toBe(11);
    });

    it("leave the section off while none is recorded", async () => {
      await open("t3");
      expect(section()).toBeNull();
    });

    it("start at the first five on another to-do, whatever the last one showed", async () => {
      await open("t1");
      await click(fold());
      await open("t2");
      await open("t1");
      expect(rows()).toBe(5);
    });

    it("are read only: nothing records, revises or links a decision", async () => {
      await open("t1");
      const labels = [...section().querySelectorAll("button")].map((b) => b.textContent?.trim());
      // the old page's Record one and Revise, and the replaced ones' history stays a view
      for (const gone of ["记一条", "改判"]) expect(labels).not.toContain(gone);
      expect(section().querySelector("[aria-label='更多']")).toBeNull();
      expect(api.mock.calls.filter(([, init]) => (init as { method?: string } | undefined)?.method)).toEqual([]);
    });
  });
});

// The To-dos page's right column is always drawn, in one order: the status header, the notes whole, the acceptance
// checklist with each criterion's state and evidence, the recorded decisions, the sub-tasks and Agents as live cards,
// and a personal to-do's quick actions. While a light row's detail loads, or after its read failed, the column says so
// with the task's title; it never falls back to the empty picker. The hub is faked; the data made up.
describe("detail column", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: Call) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = detailColumnStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = { method?: string; json?: Record<string, unknown> } | undefined;

  const api = vi.fn(async (_path: string, _init?: Call): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const NOW = new Date(2026, 10, 28, 12);

  const iso = (agoMs: number) => new Date(NOW.getTime() - agoMs).toISOString();

  const HOUR = 3_600_000;

  const agent = (sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "m1", session_id: sid, linked_at: iso(5 * HOUR), ...patch });

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: iso(10 * HOUR), updated_at: iso(HOUR), ...patch });

  const session = (sid: string, title: string, state: Session["state"]) => ({ machine_id: "m1", session_id: sid, title, status: state, state, updated_at: iso(HOUR) }) as Session;

  const decision = (todoId: string, n: number): TodoDecision => ({
    id: `${todoId}-d${n}`, todo_id: todoId, question: `Which day, ${n}?`, choice: `Saturday ${n}`, reason: "", source: "manual",
    source_machine: "", source_session: "", source_message: "", supersedes_id: "", superseded_by: "", created_at: iso(2 * HOUR - n),
  });

  const notes = "Buy **fresh basil** at the market.\n\n" + "Keep the receipt for the shared budget. ".repeat(8) + "The last line stays.";

  // The owner's own reminder, as the manager projects one: nobody handed it over, so it has no brief (projection/view.go).
  const errand = todo("errand", "Plan the dinner", { notes, remind_at: iso(-24 * HOUR), view: todoView("rest", { next_actor: "owner" }) });

  // The same to-do handed over with what it has to meet.
  const briefed = todo("briefed", "Plan the dinner", {
    notes, brief: { id: "b1", created_at: iso(10 * HOUR), started_by: "owner", done_when: ["Table booked", "Guests told"] },
  });

  const supervised = todo("checked", "Fix the login redirect", {
    origin: "main", agents: [agent("s-fix", { title: "Redirect fix" })],
    supervision: { supervisor: "main", done_when: ["The redirect keeps the path", "A test covers it"], criteria: [
      { criterion: "The redirect keeps the path", state: "met", evidence: "Manual check on /settings", at: iso(HOUR), by: "supervisor:main" },
      { criterion: "A test covers it", state: "not_met", evidence: "No test touches the redirect", at: iso(HOUR), by: "supervisor:main" },
    ] },
  });

  // A parent whose work runs on its steps: the manager rolls a working step up, so it is in progress while a step asks.
  const trip = todo("trip", "Plan the trip", { origin: "main", view: { phase: "working", section: "working", reason: "agent_running", rank: 0,
    next_actor: "system", line: { key: "working", args: { step: "Find a dinner place" } }, steps: { done: 1, total: 3 } } });

  const train = todo("train", "Book the train", { origin: "main", part_of: "trip", created_at: iso(9 * HOUR), done_at: iso(2 * HOUR),
    agents: [agent("s-train", { title: "Train booking", released_at: iso(2 * HOUR) })] });

  const dinner = todo("dinner", "Find a dinner place", { origin: "main", part_of: "trip", created_at: iso(8 * HOUR), view: todoView("agent_running"), agents: [agent("s-dinner", { title: "Dinner search" })] });

  const hotel = todo("hotel", "Pick the hotel", { origin: "main", part_of: "trip", created_at: iso(7 * HOUR), view: todoView("agent_asks"), agents: [agent("s-hotel", { title: "Hotel pick" })] });

  const lists: Record<string, TodoDecision[]> = {};

  let detailRead: { resolve: (value: unknown) => void; reject: (error: unknown) => void } | undefined;

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.querySelector<T>(sel);

  const section = (testId: string) => q(`[data-testid=todo-detail] [data-testid=${testId}]`);

  const writes = () => api.mock.calls.filter(([, init]) => init?.method && init.method !== "GET");

  const open = async (id: string) => {
    history.replaceState(null, "", `/todos?id=${id}`);
    await act(async () => root.render(<TaskDetails selectedId={id} />));
    await flush();
  };

  const click = async (el: HTMLElement | null) => {
    expect(el, "element").toBeTruthy();
    await act(async () => el!.click());
    await flush();
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"], now: NOW });
    media.narrow = false;
    api.mockReset();
    lists.errand = [decision("errand", 1), decision("errand", 2)];
    lists.briefed = [decision("briefed", 1), decision("briefed", 2)];
    api.mockImplementation(async (path: string, init?: Call) => {
      const decisions = /^\/todos\/([^/]+)\/decisions/.exec(path);
      if (decisions) return { decisions: lists[decisions[1]] ?? [] };
      const repositories = /^\/todos\/([^/]+)\/repositories$/.exec(path);
      if (repositories) return { schema_version: 1, manager: "assistant", todo_id: repositories[1], revision: 0, repositories: [] };
      if (path === "/todos" || path.startsWith("/todos?")) return { todos: getState().todos };
      const item = /^\/todos\/([^/?]+)$/.exec(path);
      if (item && init?.method === "PATCH") {
        const current = getState().todos.find((row) => row.id === item[1])!;
        const json = init.json ?? {};
        return { todo: { ...current, ...json, done_at: json.done === true ? iso(0) : json.done === false ? null : current.done_at, updated_at: iso(0) } };
      }
      if (item) return new Promise((resolve, reject) => { detailRead = { resolve, reject }; });
      return {};
    });
    seed({
      todos: [errand, briefed, supervised, trip, train, dinner, hotel], todosLoaded: true, conn: "online", machines: [{ id: "m1", name: "Desk computer", online: true }],
      sessions: { m1: [session("s-fix", "Redirect fix", "idle"), session("s-train", "Train booking", "idle"), session("s-dinner", "Dinner search", "working"), session("s-hotel", "Hotel pick", "needs_you")] },
      interactions: [],
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    history.replaceState(null, "", "/");
    detailRead = undefined;
    vi.useRealTimers();
  });

  describe("a personal to-do's column", () => {
    it("draws what it must meet, what was written down behind one line, and nothing for what it has none of", async () => {
      const order = () => [...q("[data-testid=todo-detail]")!.querySelectorAll<HTMLElement>("section[data-todo-section]")].map((s) => s.dataset.testid);
      await open("briefed");
      expect(order()).toEqual(["todo-section-criteria", "todo-record"]);
      await unfoldDetails();
      expect(order()).toEqual(["todo-section-criteria", "todo-record", "todo-decisions", "todo-order"]);
      expect([...section("todo-section-criteria")!.querySelectorAll("li")].map((li) => li.textContent)).toEqual(["Table booked", "Guests told"]);
      expect(section("todo-section-criteria")!.querySelectorAll("[role=img]")).toHaveLength(2);
      await open("errand");
      expect(order()).toEqual(["todo-section-actions", "todo-section-notes", "todo-decisions"]);
      const written = section("todo-notes")!;
      expect(written.querySelector("strong")?.textContent).toBe("fresh basil");
      expect(written.textContent).toContain("The last line stays.");
      expect(section("todo-decisions")!.querySelectorAll("ol > li")).toHaveLength(2);
      expect(section("todo-decisions")!.textContent).toContain("Saturday 2");
      expect(q("[data-task-evidence]")!.textContent).toContain(tDetailColumn("assistant-tasks.personal_complete"));
      expect(writes()).toEqual([]);
    });

    it("completes and reopens it through its own PATCH", async () => {
      await open("errand");
      const complete = () => [...document.querySelectorAll<HTMLButtonElement>("[data-task-evidence] button")].find((b) => b.textContent === tDetailColumn("assistant-tasks.personal_complete")) ?? null;
      await click(complete());
      expect(writes().map(([path, init]) => [path, init?.json])).toEqual([["/todos/errand", { done: true }]]);
      expect(getState().todos.find((row) => row.id === "errand")?.done_at).toBeTruthy();
      expect(complete()).toBeNull();
      await click(q("[data-testid=todo-action-reopen]"));
      expect(writes().at(-1)?.[1]?.json).toEqual({ done: false });
      expect(getState().todos.find((row) => row.id === "errand")?.done_at).toBeNull();
      expect(complete()).not.toBeNull();
    });

    it("edits its title and notes in place", async () => {
      await open("errand");
      await click(q("[data-testid=todo-action-edit]"));
      const form = q<HTMLFormElement>("[data-testid=todo-edit]")!;
      const [title, text] = [form.querySelector("input")!, form.querySelector("textarea")!];
      expect(title.value).toBe("Plan the dinner");
      expect(text.value).toBe(notes);
      const type = (el: HTMLInputElement | HTMLTextAreaElement, value: string) => {
        const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!;
        setter.call(el, value);
        el.dispatchEvent(new Event("input", { bubbles: true }));
      };
      await act(async () => { type(title, "Plan the Friday dinner"); type(text, "Basil and lemons"); });
      await act(async () => form.requestSubmit());
      await flush();
      expect(writes().map(([path, init]) => [path, init?.json])).toEqual([["/todos/errand", { title: "Plan the Friday dinner", notes: "Basil and lemons" }]]);
      expect(q("[data-task-heading] h2")?.textContent).toBe("Plan the Friday dinner");
      expect(section("todo-notes")?.textContent).toContain("Basil and lemons");
      expect(q("[data-testid=todo-edit]")).toBeNull();
    });
  });

  describe("a supervised task's column", () => {
    it("lists each criterion with its state, what is missing said at once and what was found behind the row, and offers no personal actions", async () => {
      await open("checked");
      await unfoldDetails();
      expect(section("todo-section-criteria")!.textContent).not.toContain("Manual check on /settings");
      await click(section("todo-section-criteria")!.querySelector<HTMLButtonElement>("[data-mark=met] [data-criterion-toggle]"));
      const rows = [...section("todo-section-criteria")!.querySelectorAll<HTMLElement>("li[data-mark]")];
      expect(rows.map((li) => li.dataset.mark)).toEqual(["met", "missing"]);
      expect(rows[0].textContent).toContain("Manual check on /settings");
      expect(rows[1].textContent).toContain("No test touches the redirect");
      expect(section("todo-decisions")).toBeNull();
      expect(section("todo-section-actions")).toBeNull();
    });
  });

  describe("a dispatched task's notes", () => {
    it("are the order it was given, why it was given first, folded at the end of the page", async () => {
      seed({ todos: [{ ...supervised, notes: "Edit /srv/app/redirect.ts and run the suite.",
        brief: { id: "b2", created_at: iso(10 * HOUR), started_by: "owner", reason: "Signed-in users lose their page after login." } }] });
      await open("checked");
      await unfoldDetails();
      expect([section("todo-section-notes"), section("todo-notes")]).toEqual([null, null]);
      await click(section("todo-order")!.querySelector<HTMLButtonElement>("[data-detail-fold]"));
      expect(section("todo-notes")!.textContent).toMatch(/^\s*Signed-in users lose their page after login\.\s*Edit \/srv\/app\/redirect\.ts and run the suite\.\s*$/);
      expect(section("todo-order")!.compareDocumentPosition(q("[data-testid=todo-record] p")!) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
    });
  });

  describe("a parent task's column", () => {
    it("lists its sub-tasks once, as rows that open them, each with who is on it", async () => {
      await open("trip");
      const row = (id: string) => q(`[data-task-parts] [data-rail-task=${id}], [data-task-over] [data-rail-task=${id}]`);
      // what waits (the hotel) and what is over (the train) stand behind the root's dots
      expect([row("dinner"), row("hotel"), row("train")].map(Boolean)).toEqual([true, false, false]);
      await click(q('[data-fold-dots^="x:root:"]'));
      expect([row("dinner"), row("hotel"), row("train")].map(Boolean)).toEqual([true, true, true]);
      expect(row("train")!.querySelector("[data-mark]")!.getAttribute("data-mark")).toBe("done");
      expect(row("dinner")!.parentElement!.querySelector<HTMLElement>("[data-agent-row]")!.title).toMatch(/^Dinner search/);
      await unfoldDetails();
      for (const twice of ["todo-subtasks", "todo-agent-roster", "todo-section-actions"]) expect(section(twice)).toBeNull();
      await click(row("hotel"));
      expect(q("[data-task-heading] h2")?.textContent).toBe("Pick the hotel");
    });
  });

  describe("the column is never blank", () => {
    const light = { ...errand, notes: undefined, brief: undefined, light: true };

    it("says it loads a light row's detail, says why the read failed with Retry, and draws the detail once it lands", async () => {
      seed({ todos: [light] });
      await open("errand");
      const pending = q("[data-testid=todo-detail-pending]")!;
      expect(pending.querySelector("[role=status]")).not.toBeNull();

      await act(async () => detailRead!.reject(new Error("The assistant did not answer")));
      await flush();
      const failed = q("[data-testid=todo-detail-pending] [role=alert]")!;
      expect(failed.textContent).toContain(tDetailColumn("todos.detail_load_failed"));
      expect(failed.textContent).toContain("The assistant did not answer");

      await click([...failed.querySelectorAll("button")].find((b) => b.textContent === tDetailColumn("todos.retry"))!);
      expect(q("[data-testid=todo-detail-pending] [role=alert]")).toBeNull();
      await act(async () => detailRead!.resolve({ todo: errand }));
      await flush();
      expect(q("[data-testid=todo-detail-pending]")).toBeNull();
      expect(section("todo-notes")?.textContent).toContain("The last line stays.");
    });
  });
});

// #3713: a to-do whose agent never started (the hub closes it, with its start error) waits on the owner in Needs you. Its
// row reads open, not done, and says why in red. One whose work finished in the same brief lineage is history:
// Done, nothing asked. Its page agrees with its row (audit item 13): why it did not start, and nothing that changes it:
// the main conversation retries it or closes it. The hub is faked; the data made up.
describe("failed start", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = failedStartStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  // The unrelated association section has a valid empty store, so its error Retry cannot shadow the task's Retry.
  const defaultReply = (path: string) => {
    const repositoryRead = path.match(/^\/todos\/([^/]+)\/repositories(?:\?|$)/);
    return repositoryRead
      ? { schema_version: 1, manager: "assistant", todo_id: repositoryRead[1], revision: 0, repositories: [] }
      : {};
  };

  let host: HTMLDivElement;

  let root: Root;

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const failed = (id: string, title: string, plan?: string, closedAgo = 3_600_000, view = todoView("failed_start")): Todo =>
    ({ id, title, view, plan_id: plan, brief: plan ? { id: plan, created_at: iso(7_200_000), started_by: "owner" } : undefined, origin: "conv", created_at: iso(closedAgo + 3_600_000), updated_at: iso(closedAgo), done_at: iso(closedAgo), start_error: "machine offline", agents: [] }) as Todo;

  const finished: Todo = { id: "done", title: "Verify the panel", plan_id: "p", brief: { id: "p", created_at: iso(7_200_000), started_by: "owner" }, origin: "conv", created_at: iso(7_200_000), updated_at: iso(1_800_000), done_at: iso(1_800_000), done_by: "review", agents: [], view: todoView("closed_unseen") } as Todo;

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  beforeEach(async () => {
    api.mockReset();
    api.mockImplementation(async (path) => defaultReply(path));
    seed({
      todos: [failed("waits", "Rotate the keys"), failed("gone", "Deploy the panel", "p", undefined, todoView("closed_unseen")), finished, failed("again", "Renew the certificate", "p2"), failed("old", "Clean the build cache", undefined, 3 * 86_400_000, todoView("rest", { inactive: iso(3 * 86_400_000) }))],
      todosLoaded: true, sessions: {}, interactions: [], answered: {}, machines: [{ id: "m1", name: "Example box", online: true }],
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root.render(<TaskDetails />));
    await act(async () => vi.dynamicImportSettled());
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
  });

  /** Every request that would change something on the hub. */
  const writes = () => api.mock.calls.filter(([, init]) => (init as { method?: string } | undefined)?.method && (init as { method?: string }).method !== "GET");

  const show = async (id: string) => {
    await act(async () => root.render(<TaskDetails selectedId={id} />));
  };

  describe("a to-do whose agent never started", () => {
    it("shows the failure on its page without offering a write (audit item 13)", async () => {
      await show("waits");
      const detail = host.querySelector("[data-testid=task-details]")!;
      expect(detail.querySelector("[data-testid=todo-detail-start-failed]")?.textContent).toContain("machine offline");
      expect(detail.querySelector("[data-task-team]")).toBeNull();
      const labels = [...detail.querySelectorAll("button")].map((b) => b.textContent?.trim());
      // the old page's Retry, Hand to agent, Complete and Reopen
      for (const gone of ["重试", "交给 Agent", "完成", "重新打开"]) expect(labels).not.toContain(gone);
      expect(writes()).toEqual([]);
    });
  });
});

// A to-do with a supervisor Agent and several working Agents: the supervisor apart and never counted, each member with
// its part, each criterion with who recorded it and its typed check, and who accepted. The hub is faked; the data made up.
describe("members", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = membersStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  // the clock is held at noon, so "today" is never cut by midnight
  const NOW = new Date(2026, 10, 28, 12);

  const iso = (agoMs: number) => new Date(NOW.getTime() - agoMs).toISOString();

  const DAY = 86_400_000;

  const agent = (mid: string, sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: mid, session_id: sid, linked_at: iso(DAY * 3), ...patch });

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: iso(DAY * 3), updated_at: iso(60_000), ...patch });

  const session = (mid: string, sid: string, title: string, state: Session["state"]) => ({ machine_id: mid, session_id: sid, title, status: state, state }) as Session;

  const sup = agent("m1", "s-lead", { source: "leader", title: "Supervise the release" });

  const server = agent("m1", "s-server", { title: "Server work", cwd: "/code/server", assignment: { title: "Server side", criteria: ["PR merged", "Docs updated"], expect_minutes: 40 } });

  const web = agent("m2", "s-web", { title: "Web work", cwd: "/code/web", assignment: { title: "Web side", criteria: ["Docs updated"], state: "done" } });

  const criteria = [
    { criterion: "PR merged", state: "met" as const, evidence: "PR #4 merged", at: iso(60_000), by: "hub" },
    { criterion: "Docs updated", state: "met" as const, evidence: "README changed", at: iso(50_000), by: "agent:m2/s-web" },
    { criterion: "Looks right", state: "pending" as const },
  ];

  const many = todo("many", "Ship the release", {
    view: todoView("agent_running"),
    agents: [sup, server, web],
    supervision: {
      supervisor: "m1/s-lead", supervisor_source: "auto", done_when: ["PR merged", "Docs updated", "Looks right"], criteria,
      checks: [{ criterion: "PR merged", kind: "pr_merged" }],
    },
  });

  const single = todo("single", "Fix the typo", {
    agents: [agent("m1", "s-solo", { title: "Solo agent" })],
    supervision: { supervisor: "main", done_when: ["Typo gone"], criteria: [{ criterion: "Typo gone", state: "met", evidence: "diff read", at: iso(1000), by: "supervisor:main" }] },
  });

  const accepted = (by: string | undefined, supervisor: string) =>
    todo("acc", "Closed one", {
      agents: [{ ...sup, released_at: iso(1000) }], done_at: iso(1000),
      supervision: { supervisor, state: "accepted", done_when: ["A"], reviews: [{ at: iso(2000), verdict: "accepted", by }] },
    });

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  const open = async (id: string) => {
    history.replaceState(null, "", `/todos?id=${id}`);
    await act(async () => root.render(<TaskDetails selectedId={id} />));
    await flush();
  };

  const q = (sel: string) => document.querySelector<HTMLElement>(sel);

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"], now: NOW });
    api.mockReset();
    api.mockImplementation(async (path: string) => {
      if (path.endsWith("/decisions?all=1")) return { decisions: [] };
      const repositories = /^\/todos\/([^/]+)\/repositories$/.exec(path);
      if (repositories) return { schema_version: 1, manager: "assistant", todo_id: repositories[1], revision: 0, repositories: [] };
      return {};
    });
    seed({
      todos: [many, single],
      todosLoaded: true, conn: "online",
      machines: [{ id: "m1", name: "Desk computer", online: true }, { id: "m2", name: "Build box", online: true }],
      sessions: {
        m1: [session("m1", "s-lead", "Supervise the release", "working"), session("m1", "s-server", "Server work", "working"), session("m1", "s-solo", "Solo agent", "working")],
        m2: [session("m2", "s-web", "Web work", "idle")],
      },
      interactions: [],
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    history.replaceState(null, "", "/");
    vi.useRealTimers();
  });

  describe("a to-do with a supervisor Agent and several working Agents", () => {
    const people = () => [...document.querySelectorAll<HTMLElement>("[data-task-people] [data-agent-row]")];
    it("shows the supervisor once, over the Agents that do the work", async () => {
      await open("many");
      expect([...document.querySelectorAll<HTMLElement>("[data-supervisor]")].map((el) => el.dataset.supervisor)).toEqual(["m1/s-lead"]);
      expect(people().map((el) => el.dataset.agentRow)).toEqual(["m1/s-server", "m2/s-web"]);
      await act(async () => q("[data-supervisor]")!.click());
      expect(location.pathname).toBe("/s/m1/s-lead");
    });

    it("says each one's part as the criteria name it, how that stands and its computer, and nothing its Agents were told of it", async () => {
      await open("many");
      expect(people().map((el) => ["name", "step"].map((part) => el.querySelector(`[data-agent-${part}]`)?.textContent))).toEqual([
        ["Server work", "Server side · Desk computer · server"], ["Web work", "Web side · Build box · web · 已交付"]]);
      await unfoldDetails();
      const page = document.querySelector("[data-task-scroll]")!.textContent;
      expect(page).not.toContain("预计 40 分钟");
      expect(page).not.toContain("验收标准 1和2");
      await act(async () => people()[1].click());
      expect(location.pathname).toBe("/s/m2/s-web");
    });

    it("numbers the criteria and says who recorded each and which carry a typed check", async () => {
      await open("many");
      await unfoldDetails();
      const items = [...document.querySelectorAll("[data-testid=review-checklist] li")];
      expect(items.map((i) => i.querySelector("[data-testid=review-criterion-number]")?.textContent)).toEqual(["1.", "2.", "3."]);
      expect(items[0]!.querySelector("[data-testid=review-recorder]")?.textContent).toBe("Persona 核实");
      expect(items[0]!.querySelector("[data-testid=review-check-kind]")?.getAttribute("data-check")).toBe("pr_merged");
      expect(items[0]!.querySelector("[data-testid=review-check-kind]")?.textContent).toBe("PR 已合并");
      expect(items[1]!.querySelector("[data-testid=review-recorder]")?.textContent).toBe("Web side 自报");
      expect(items[1]!.querySelector("[data-testid=review-check-kind]")).toBeNull();
      expect(items[2]!.querySelector("[data-testid=review-recorder]")).toBeNull();
      await act(async () => items[0]!.querySelector<HTMLButtonElement>("[data-criterion-toggle]")!.click());
      expect(items[0]!.textContent).toContain("PR #4 merged");
    });
  });

  describe("a task several Agents share", () => {
    it("says who answers for each criterion beside who recorded it", async () => {
      await open("many");
      await unfoldDetails();
      const items = [...document.querySelectorAll("[data-testid=review-checklist] li")];
      expect(items.map((i) => i.querySelector("[data-testid=review-criterion-owners]")?.textContent ?? null))
        .toEqual(["负责：Server side", "负责：Server side和Web side", null]);
    });
  });

  describe("an old-style to-do with one Agent and no part", () => {
    it("is one line for Main and one for its Agent: no part, no numbers, no check mark", async () => {
      await open("single");
      await unfoldDetails();
      expect(q("[data-testid=review-criterion-owners]")).toBeNull();
      expect([...document.querySelectorAll<HTMLElement>("[data-supervisor]")].map((el) => el.dataset.supervisor)).toEqual(["main"]);
      expect(q("[data-testid=review-criterion-number]")).toBeNull();
      expect(q("[data-testid=review-check-kind]")).toBeNull();
      expect([...document.querySelectorAll<HTMLElement>("[data-agent-row]")].map((el) => [el.textContent, el.title])).toEqual([["Desk computer", "Solo agent"]]);
      expect(q("[data-testid=review-recorder]")?.textContent).toBe("主对话核实");
      expect(q("[data-testid=review-accepted-by]")).toBeNull();
    });
  });

  describe("who accepted a closed to-do", () => {
    it.each([
      ["hub", "m1/s-lead", "hub", "由 Persona 自己的检查验收"],
      [undefined, "m1/s-lead", "supervisor_agent", "由督办 Agent 验收"],
      [undefined, "main", "conversation", "在一个对话中验收"],
    ])("says so for %s / %s", async (by, supervisor, who, words) => {
      seed({ todos: [accepted(by, supervisor)] });
      await open("acc");
      await unfoldDetails();
      const line = q("[data-testid=review-accepted-by]");
      expect(line?.getAttribute("data-acceptor")).toBe(who);
      expect(line?.textContent).toBe(words);
    });
  });
});

// To-do progress and action controls, with a synthetic Manager response for each role.
describe("read only", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = readOnlyStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: iso(7_200_000), updated_at: iso(600_000), ...patch });

  const planned = todo("todo_od_planned", "Renew the certificate", {
    notes: "Checked the **staging** host first. [Result](https://example.com/report)",
    ask: { outcome: "decide", verdict: "Choose a rollout", asked_at: iso(600_000), recommend: "Use staging" },
    view: { section: "needs_you", phase: "needs_you", reason: "owner_decides", rank: 0,
      attention: { reason: "needs_decision", state: "unavailable", revision: iso(600_000), reason_code: "read_only" } },
    pr_url: "https://github.com/example/project/pull/42",
    due_at: iso(86_400_000),
    priority: "high",
    remind_at: iso(-3_600_000),
  });

  const briefed = todo("briefed", "Fix the login redirect", {
    brief: { id: "b1", created_at: iso(7_200_000), started_by: "owner", done_when: ["The redirect keeps the path", "A test covers it"] },
  });

  const plain = todo("plain", "Water the plants");

  const seed = (patch: Record<string, unknown>) => Object.assign(getStateReadOnly() as unknown as Record<string, unknown>, patch);

  const before = { ...getStateReadOnly() };

  const detail = () => host.querySelector<HTMLElement>("[data-testid=todo-detail]")!;

  const section = (name: string) => [...detail().querySelectorAll<HTMLElement>("section[aria-labelledby]")].find((region) =>
    document.getElementById(region.getAttribute("aria-labelledby")!)?.textContent === t(name)
  );

  const writes = () => api.mock.calls.filter(([, init]) => {
    const method = (init as { method?: string } | undefined)?.method;
    return method && method !== "GET";
  });

  const open = async (id: string) => {
    await act(async () => root.render(<TaskDetails selectedId={id} />));
    await act(async () => { await vi.dynamicImportSettled(); });
  };

  beforeEach(() => {
    api.mockReset();
    api.mockImplementation(async (path: string) => {
      const repositories = /^\/todos\/([^/]+)\/repositories$/.exec(path);
      if (repositories?.[1] === "todo_od_planned") throw new ApiError(404, "Repository store is unavailable", {});
      if (repositories) return { schema_version: 1, manager: "assistant", todo_id: repositories[1], revision: 0, repositories: [] };
      if (path.endsWith("/decisions?all=1")) return { decisions: [] };
      return {};
    });
    seed({ todos: [planned, briefed, plain], todosLoaded: true, machines: [], sessions: {}, interactions: [], features: [] });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
  });

  describe("a to-do's page", () => {

    it("draws no empty boxes on a new task, only a link that opens the notes editor", async () => {
      await open("plain");
      const order = ["todos.detail_actions"];
      const heads = [...detail().querySelectorAll<HTMLElement>("section[data-todo-section]")].map((region) => document.getElementById(region.getAttribute("aria-labelledby")!)?.textContent);
      expect(heads).toEqual(order.map((key) => t(key)));
      const add = detail().querySelector<HTMLButtonElement>("[data-testid=todo-add-note]")!;
      expect(add.textContent).toBe("添加备注");
      await act(async () => add.click());
      expect(document.activeElement).toBe(detail().querySelector("[data-testid=todo-edit] textarea"));
    });

    it("ends with when it was created and offers no pin, whatever pin date the manager still sends", async () => {
      for (const pinned_at of [null, iso(60_000)]) {
        seed({ todos: [{ ...plain, pinned_at } as Todo] });
        await open("plain");
        const foot = detail().lastElementChild!.lastElementChild!;
        expect(foot.textContent).toBe(t("todos.created_at", { time: clock(plain.created_at) }));
        expect(foot.querySelector("button, svg")).toBeNull();
        expect(host.querySelector("[aria-label*='置顶']")).toBeNull();
      }
    });

    it("puts the brief's criteria under Acceptance criteria, not in the brief", async () => {
      await open("briefed");
      await unfoldDetails();
      expect(section("todos.detail_notes")?.textContent ?? "").not.toContain("The redirect keeps the path");
      expect([...detail().querySelectorAll("[data-testid=todo-section-criteria] li")].map((li) => li.textContent))
        .toEqual(["The redirect keeps the path", "A test covers it"]);
    });

    it("shows the title and the notes as text, with no field, menu or action that changes the to-do", async () => {
      await open("todo_od_planned");
      const page = detail();
      expect(page.querySelector("[data-testid=todo-plan]")).toBeNull();
      expect(page.textContent).not.toMatch(/截止|提醒|优先级/);
      expect(page.querySelectorAll("input, textarea, select, [contenteditable=true]")).toHaveLength(0);
      expect(page.querySelector("[data-testid=todo-section-actions]")).toBeNull();
      // the notes, whole and at once
      const notes = page.querySelector("[data-testid=todo-notes]")!;
      expect(notes.querySelector("strong")?.textContent).toBe("staging");
      expect(page.querySelector('a[href="https://example.com/report"]')).not.toBeNull();
      expect(page.querySelector('a[href="https://github.com/example/project/pull/42"]')).not.toBeNull();
      const ask = page.querySelector("[data-testid=todo-ask-panel]")!;
      expect(ask.textContent).toContain("Choose a rollout");
      expect(ask.querySelector("button, a")).toBeNull();
      const panel = page.querySelector("[data-todo-action-panel]");
      expect(panel?.textContent).toContain("此设备只能查看这个待办");
      expect(panel?.querySelector("button, input")).toBeNull();
      // the old page's ⋯ menu, Hand to agent, Complete, Link existing agents, Add repository, Record one
      expect(page.querySelector("[aria-label='更多选项']")).toBeNull();
      const labels = [...page.querySelectorAll("button")].map((b) => b.textContent?.trim());
      for (const gone of ["交给 Agent", "完成", "重新打开", "关联已有 Agent", "添加仓库", "记一条", "清除", "解绑"]) expect(labels).not.toContain(gone);
      expect(writes()).toEqual([]);
    });
  });

  describe("owner actions", () => {
    it("answers an expired question that cannot be undone by a choice and its button, in the round it was asked", async () => {
      const round = iso(600_000);
      const ask: Todo = todo("todo_ask_example", "Choose a rollout", {
        ask: { outcome: "decide", verdict: "Choose a rollout", asked_at: round, default: "never", deadline: iso(-5000),
          questions: [{ question: "Which rollout?", recommend: "Canary", options: [
            { label: "Canary", description: "Observe one site" }, { label: "Wait", description: "Keep the current version" },
            { label: "Cancel", description: "Discard the proposal" },
          ] }] },
        view: { section: "needs_you", phase: "needs_you", reason: "owner_decides", rank: 0,
          attention: { reason: "expired_question", state: "actionable", revision: round, primary_action_id: "answer" },
          actions: [{ id: "answer", kind: "answer_question", round, form_ref: "ask.questions", requires_confirm: true }] },
      });
      const recorded: Todo = { ...ask, ask: undefined, view: undefined, done_at: round, answer_status: "recorded" };
      const base = api.getMockImplementation()!;
      api.mockImplementation(async (path, init) => {
        if (path.endsWith("/accept")) return { ok: true, answer_status: "recorded" };
        if (path === "/todos/todo_ask_example") return { todo: recorded };
        if (path === "/todos") return { todos: [recorded] };
        return base(path, init);
      });
      seed({ todos: [ask] });
      await open(ask.id);
      const panel = detail().querySelector("[data-pending-card]")!;
      for (const words of ["Keep the current version", t("chat-interactions.late"), t("chat-interactions.late_final")]) expect(panel.textContent).toContain(words);
      const submit = () => [...panel.querySelectorAll("button")].find((button) => button.textContent === t("decisions.send_confirm"))!;
      expect(submit().disabled).toBe(true);
      await act(async () => [...panel.querySelectorAll("button")].find((button) => button.textContent?.includes("Wait"))!.click());
      expect([submit().disabled, writes()]).toEqual([false, []]);
      await act(async () => submit().click());
      expect(writes()).toEqual([["/todos/todo_ask_example/accept", expect.objectContaining({
        method: "POST", json: { asked_at: round, answers: { "Which rollout?": "Wait" } },
      })]]);
      const receipt = () => detail().querySelector("[data-todo-action-settled]")?.textContent;
      await vi.waitFor(() => expect(receipt()).toContain(t("todo-actions.recorded")));
      expect(detail().querySelector("[data-pending-card]")).toBeNull();
      await act(async () => putTodoReadOnly({ ...recorded, updated_at: iso(0), answer_status: "delivered" }));
      expect(receipt()).toContain(t("todo-actions.delivered"));
      expect(writes()).toHaveLength(1);
    });
  });
});

describe("refresh", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (original) => ({
      ...(await original<typeof import("../lib/api")>()),
      api: (path: string, options?: { signal?: AbortSignal }) => /^\/todos(\/[ab])?$/.test(path)
        ? new Promise((resolve) => reads.push({ path, signal: options?.signal, resolve }))
        : Promise.resolve({ decisions: [] }),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = refreshStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver ??= refreshStubs.ResizeObserver;
  }));

  const reads: { path: string; signal?: AbortSignal; resolve: (value: unknown) => void }[] = [];

  const row = (id: string, title = id): Todo => ({
    id, title, manager: "assistant", light: true, agents: [], spaces: [],
    created_at: "2026-06-01T00:00:00Z", updated_at: "2026-06-01T00:00:00Z",
  });

  const full = (id: string, title: string) => ({ ...row(id, title), light: false, notes: "needle\n" + title });

  const before = { ...getStateRefresh() };

  const original = getToken();

  let root: Root;

  let host: HTMLDivElement;

  const render = (id: string) => act(async () => root.render(<TaskDetails selectedId={id} />));

  const detail = () => host.querySelector<HTMLElement>('[data-testid="todo-detail"]');

  const reply = async (path: string, answer: unknown) => {
    const next = reads.shift();
    expect(next?.path).toBe(path);
    await act(async () => next!.resolve(answer));
  };

  beforeEach(() => {
    reads.length = 0;
    setToken("first-owner");
    Object.assign(getStateRefresh(), { todos: [row("a"), row("b")], todosLoaded: true });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    Object.assign(getStateRefresh(), before);
    setToken(original);
  });

  it("refreshes a selected light row without unmounting its detail or showing the picker", async () => {
    await render("a");
    expect(host.querySelector('[data-testid="todo-detail-pending"]')).not.toBeNull();
    await reply("/todos/a", { todo: full("a", "First") });
    const mounted = detail()!;
    const notes = mounted.querySelector('[data-testid="todo-notes"]');
    expect(notes).toBeTruthy();
    const column = host.querySelector<HTMLElement>('[data-testid="task-details"]')!;
    column.scrollTop = 120;
    await act(async () => putTodoRefresh(row("a", "Delta")));
    expect(detail() === mounted).toBe(true);
    expect(mounted.textContent).toContain("First");
    await reply("/todos/a", { todo: full("a", "Updated") });
    expect(detail() === mounted).toBe(true);
    expect(mounted.querySelector('[data-testid="todo-notes"]')).toBe(notes);
    expect(mounted.textContent).toContain("Updated");
    expect(column.scrollTop).toBe(120);
  });

  it("retires pending details across selections, managers and credentials", async () => {
    await render("a");
    await reply("/todos/a", { todo: full("a", "First") });
    await act(async () => putTodoRefresh(row("a", "Delta")));
    await render("b");
    expect(detail()).toBeNull();
    expect(reads[0].signal?.aborted).toBe(true);
    await reply("/todos/a", { todo: full("a", "Late") });
    expect(detail()).toBeNull();
    await reply("/todos/b", { todo: full("b", "Second") });
    expect(detail()?.textContent).toContain("Second");
    await act(async () => putTodoRefresh({ ...row("b"), manager: "other" }));
    expect(detail()).toBeNull();
    await reply("/todos/b", { todo: full("b", "Other manager") });
    expect(detail()?.textContent).toContain("Other manager");
    await act(async () => setToken("second-owner"));
    expect(detail()).toBeNull();
    await reply("/todos/b", { todo: full("b", "New owner") });
    expect(detail()?.textContent).toContain("New owner");
  });

  it("shows what the selected task's supervision came to as it was read last, though another task was opened meanwhile", async () => {
    const at = "2026-06-01T00:04:00Z";
    const receipt = (says: string) => ({
      todo: { ...full("a", "Publish the release notes"), done_at: at, supervision: { supervisor: "main", state: "accepted" } },
      supervision: { verdict: { at, kind: "verified", final: true, by: { kind: "persona" }, says }, log: [{ at, kind: "verified", final: true, by: { kind: "persona" }, says }] },
    });
    const said = () => [host.querySelector("[data-verdict-line]")?.textContent, ...[...host.querySelectorAll("[data-log-line]")].map((line) => line.querySelector("strong")!.nextSibling!.nextSibling!.textContent)];
    const line = (says: string) => tRefresh("todos.verdict_line", { word: tRefresh("todos.verdict_accepted"), says });
    const listed: Todo = { ...row("a"), done_at: at, supervision: { supervisor: "main", state: "accepted" } };
    await act(async () => putTodoRefresh(listed));
    await render("a");
    await reply("/todos/a", receipt("Verified the draft"));
    await unfoldDetails();
    expect(said()).toEqual([line("Verified the draft"), "Verified the draft"]);

    await act(async () => putTodoRefresh({ ...listed, title: "Revalidating the receipt" }));
    const retired = reads.shift()!;
    expect(retired.path).toBe("/todos/a");
    await render("b");
    await reply("/todos/b", { todo: full("b", "Check the published site") });
    await unfoldDetails();
    expect(said()).toEqual([undefined]);

    await render("a");
    await reply("/todos/a", receipt("Verified the publication"));
    await act(async () => retired.resolve(receipt("Late draft receipt")));
    await unfoldDetails();
    expect(said()).toEqual([line("Verified the publication"), "Verified the publication"]);
  });
});

describe("responsible", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = responsibleStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({
    id,
    title,
    created_at: iso(7_200_000),
    updated_at: iso(600_000),
    ...patch,
  });

  const machines: Machine[] = [{ id: "box-1", name: "Build Box", online: true }];

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  const open = async (id: string) => {
    await act(async () => root.render(<TaskDetails selectedId={id} />));
    await flush();
  };

  beforeEach(() => {
    api.mockReset();
    api.mockImplementation(async (path: string, init?: unknown) => {
      if (path.endsWith("/decisions?all=1")) return { decisions: [] };
      if (path === "/todos" && !init) return { todos: getState().todos };
      return {};
    });
    seed({
      todos: [
        todo("t-session", "Watch canary rollout", {
          responsible: { kind: "session", name: "deploy-watch", machine_id: "box-1", session_id: "tmux-9" },
        }),
        todo("t-person", "Confirm legal sign-off", {
          responsible: { kind: "person", name: "Alex" },
        }),
        todo("t-plain", "Plain unassigned to-do"),
      ],
      todosLoaded: true,
      machines,
      sessions: {},
      features: [],
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    vi.restoreAllMocks();
  });

  describe("a to-do's responsible party (#12712)", () => {
    it("names a session responsible party in the detail's meta line", async () => {
      await open("t-session");

      const detailResp = document.querySelector<HTMLElement>("[data-testid=todo-detail-responsible]");
      expect(detailResp?.textContent).toContain("deploy-watch");
      expect(detailResp?.dataset.kind).toBe("session");
      // no section of its own, and nothing that clears it: the meta line names it, and the roster says who tracks it
      expect(document.querySelector("[data-testid=todo-responsible-section]")).toBeNull();
    });

    it("names a person responsible party in the detail's meta line", async () => {
      await open("t-person");

      const responsible = document.querySelector<HTMLElement>("[data-testid=todo-detail-responsible]");
      expect(responsible?.textContent).toContain("Alex");
      expect(responsible?.dataset.kind).toBe("person");
    });

    it("renders no responsible markup when responsible is unset", async () => {
      await open("t-plain");

      expect(document.querySelector("[data-testid=todo-detail-responsible]")).toBeNull();
    });

    it("keeps linked Persona agent status precedence when both linked agent and responsible are present", async () => {
      const workingSession: Session = {
        machine_id: "box-1",
        session_id: "agent-1",
        title: "Linked Worker",
        cwd: "/code/app",
        status: "working",
        state: "working",
        updated_at: iso(10_000),
      };
      seed({
        todos: [
          todo("t-both", "Both linked agent and responsible", {
            view: todoView("agent_running"),
            responsible: { kind: "person", name: "Alex" },
            agents: [{ machine_id: "box-1", session_id: "agent-1", linked_at: iso(60_000) }],
          }),
        ],
        sessions: { "box-1": [workingSession] },
      });

      await open("t-both");
      expect(document.querySelector<HTMLElement>("[data-task-people] [data-agent-row]")!.title).toContain("Linked Worker");
      await unfoldDetails();
      expect(document.querySelector("[data-testid=todo-detail-responsible]")?.textContent).toContain("Alex");
    });
  });
});

// A to-do split into steps on the To-dos page (#11858): its row and its page say the hub's count of its steps instead
// of "Not started · Not handed to an agent yet": "Subtasks 1/3" while some are open, "3/3 subtasks done · Next step not
// arranged yet" once all are closed, "· Subtasks 1/2" after the Agent count of one its own Agent is on. A row without the
// hub's view, or without steps, says what it said before. The hub is faked; the data made up.
describe("steps", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver ??= stepsStubs.ResizeObserver;
  }));

  beforeAll(() => {
    mediaStub.use = stepsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();

  const HOUR = 3_600_000;

  const view = (steps: { done: number; total: number; closeout?: string }): TodoSummary => ({ phase: "todo", section: "todo", reason: "rest", rank: 0, steps });

  const link = (sid: string) => ({ machine_id: "mac", session_id: sid, linked_at: iso(2 * HOUR) });

  const agent = (sid: string): Session => ({ machine_id: "mac", session_id: sid, title: `agent ${sid}`, cwd: "/code/a", status: "working", state: "working", updated_at: iso(HOUR) }) as Session;

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: iso(5 * HOUR), updated_at: iso(HOUR), ...patch }) as Todo;

  const todos: Todo[] = [
    // every step closed, the hub is closing it
    todo("done-goal", "Move the photo library", { view: view({ done: 3, total: 3, closeout: "closing" }) }),
    ...[1, 2, 3].map((n) => todo(`d${n}`, `Photo step ${n}`, { part_of: "done-goal", quiet: true, origin: "conv", done_at: iso(3 * HOUR) })),
    // one of three closed, one being done
    todo("busy-goal", "Ship the settings page", { view: view({ done: 1, total: 3 }) }),
    todo("b1", "Settings: search", { part_of: "busy-goal", origin: "conv", agents: [link("b")] }),
    // its own Agent works on it, and it has steps
    todo("own", "Draft the newsletter", { origin: "conv", agents: [link("o")], view: view({ done: 1, total: 2 }) }),
    // the owner's errand: no steps, no view
    todo("errand", "Replace the disk in the home server"),
  ];

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  beforeEach(async () => {
    await initI18nSteps("en");
    api.mockReset();
    api.mockImplementation(async () => ({}));
    localStorage.clear();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    localStorage.clear();
    seed(before);
    await initI18nSteps("zh-Hans");
  });

  const render = async (selectedId?: string) => {
    localStorage.setItem("persona.todos.grouping", "status");
    seed({ todos, todosLoaded: true, todosSupported: true, sessions: { mac: [agent("b"), agent("o")] }, interactions: [], answered: {} });
    await act(async () => root.render(<TaskDetails selectedId={selectedId} />));
    await flush();
  };

  describe("a to-do split into steps on the To-dos page (#11858)", () => {

    it("says the same on its page", async () => {
      await render("done-goal");
      const page = host.querySelector<HTMLElement>("[data-testid=todo-detail]")!;
      expect([host.querySelector("[data-task-parts-line]")?.textContent, host.querySelectorAll("[data-part=done]").length]).toEqual(["3 done", 3]);
      expect(page.querySelector("[data-testid=todo-detail-steps-next]")?.textContent).toBe("closing");
      await act(async () => root.unmount());
      root = createRoot(host);
      await render("own");
      const own = host.querySelector<HTMLElement>("[data-testid=todo-detail]")!;
      expect(own.querySelector("[data-testid=todo-detail-steps]")?.textContent).toBe("Subtasks 1/2");
      expect(own.querySelector("[data-testid=todo-detail-steps-next]")).toBeNull();
    });
  });
});

// A to-do a supervisor Agent runs (lib/todo-supervisor.ts): its supervisor first among the linked sessions with the
// workers it handed out beneath it, supervision runs between the criteria and the sessions, and a worker's way back
// to its root. The hub is faked; the data made up.
describe("supervisor", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: (path: string, init?: unknown) => api(path, init),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = supervisorStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));

  let host: HTMLDivElement;

  let root: Root;

  // the clock is held at noon, so "today" is never cut by midnight
  const NOW = new Date(2026, 10, 28, 12);

  const iso = (agoMs: number) => new Date(NOW.getTime() - agoMs).toISOString();

  const DAY = 86_400_000;

  const agent = (mid: string, sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: mid, session_id: sid, linked_at: iso(DAY * 3), ...patch });

  const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: iso(DAY * 3), updated_at: iso(60_000), ...patch });

  const session = (mid: string, sid: string, title: string, state: Session["state"]) => ({ machine_id: mid, session_id: sid, title, status: state, state }) as Session;

  const lead = "m1/s-lead";

  const release = todo("root", "Ship the release notes", { agents: [agent("m1", "s-lead", { source: "leader" })], supervision: { supervisor: "main", runs: [{ at: iso(1_000_000), duration_ms: 11500 }, { at: iso(40_000), duration_ms: 18400, signals: ["worker_stopped", "spec_updated"], summary: { action: "scheduled_check", detail: "Check the rollout after staging." } }] } });

  const tests = todo("w-tests", "Fix the flaky tests", {
    view: todoView("agent_running"),
    created_at: iso(30_000),
    agents: [agent("m2", "s-tests", { source: "worker", via: "root" })],
    supervision: { supervisor: lead, state: "rework", round: 2, reviews: [{ at: iso(20_000), verdict: "rework", round: 2, note: "The retry loop is still there." }] },
  });

  const parser = todo("w-parser", "Write the parser", {
    agents: [agent("m2", "s-parser", { source: "worker", via: "root" })],
    supervision: { supervisor: lead, state: "accepted", reviews: [{ at: iso(DAY * 2), verdict: "accepted" }] },
    done_at: iso(DAY * 2),
    done_by: "review",
  });

  const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

  const before = { ...getState() };

  const open = async (id: string) => {
    history.replaceState(null, "", `/todos?id=${id}`);
    await act(async () => root.render(<TaskDetails selectedId={id} />));
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"], now: NOW });
    api.mockReset();
    api.mockImplementation(async (path: string) => {
      if (path.endsWith("/decisions?all=1")) return { decisions: [] };
      const repositories = /^\/todos\/([^/]+)\/repositories$/.exec(path);
      if (repositories) return { schema_version: 1, manager: "assistant", todo_id: repositories[1], revision: 0, repositories: [] };
      return {};
    });
    seed({
      todos: [release, tests, parser],
      todosLoaded: true, conn: "online",
      machines: [{ id: "m1", name: "Desk computer", online: true }, { id: "m2", name: "Build box", online: true }],
      sessions: { m1: [session("m1", "s-lead", "Supervise the release", "working")], m2: [session("m2", "s-tests", "Tests worker", "working")] },
      interactions: [],
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    seed(before);
    history.replaceState(null, "", "/");
    vi.useRealTimers();
  });

  describe("a to-do a supervisor Agent runs", () => {
    const line = () => document.querySelector<HTMLButtonElement>("[data-supervisor]")!;

    it("is Main's until a supervisor Agent is there, and leads to whichever it is", async () => {
      seed({ todos: [{ ...release, agents: [], supervision: { supervisor: "main" }, supervisor_pending: true }] });
      await open("root");
      expect([line().dataset.supervisor, line().textContent]).toEqual(["main", "主对话督办"]);
      seed({ todos: [release] });
      await open("root");
      expect([line().dataset.supervisor, line().textContent]).toEqual(["m1/s-lead", "督办 Agent"]);
      await act(async () => line().click());
      expect(location.pathname).toBe("/s/m1/s-lead");
    });

    it("leads to Main where Main supervises it", async () => {
      history.replaceState(null, "", "/s/m1/s-lead");
      seed({ todos: [{ ...release, agents: [], supervision: { supervisor: "main", supervisor_source: "explicit" } }] });
      await act(async () => root.render(<TaskDetails selectedId="root" />));
      await act(async () => line().click());
      expect(location.pathname).toBe("/");
    });

    it("stands over the Agent of a task it handed out, whose conversation opens without a word to the supervisor", async () => {
      await open("w-tests");
      expect(line().dataset.supervisor).toBe("m1/s-lead");
      const worker = document.querySelector<HTMLElement>("[data-task-people] [data-agent-row]")!;
      expect([worker.textContent, worker.title]).toEqual(["Build box", "Tests worker"]);
      await act(async () => worker.click());
      expect(location.pathname).toBe("/s/m2/s-tests");
      expect(api.mock.calls.some(([, init]) => (init as { method?: string } | undefined)?.method === "POST")).toBe(false);
    });

    it("stays with the task it was released from, over what it handed out", async () => {
      seed({ todos: [{ ...release, done_at: iso(1000), agents: [{ ...release.agents![0], released_at: iso(1000) }] }, tests, parser] });
      await open("root");
      await unfoldDetails();
      expect([...document.querySelectorAll<HTMLElement>("[data-testid=todo-subtasks] [data-related-todo]")].map((el) => el.dataset.relatedTodo)).toEqual(["w-parser", "w-tests"]);
      await act(async () => line().click());
      expect(location.pathname).toBe("/s/m1/s-lead");
    });

    it("goes from the task it supervises to one it handed out and back", async () => {
      await open("root");
      await unfoldDetails();
      await act(async () => (document.querySelector('[data-testid=todo-subtasks] [data-related-todo="w-tests"]') as HTMLElement).click());
      expect(document.querySelector("[data-task-heading] h2")?.textContent).toBe("Fix the flaky tests");
      const back = document.querySelector<HTMLElement>("[data-task-team] [data-open-todo=root]")!;
      expect(back.textContent).toBe("由 Ship the release notes 督办");
      await act(async () => back.click());
      expect(document.querySelector("[data-task-heading] h2")?.textContent).toBe(release.title);
    });

    it("turns while it looks at what nobody works on, and names its computer to whoever points at it", async () => {
      await open("root");
      expect(line().querySelector("[data-spinner]")).toBeNull();
      seed({ todos: [{ ...release, supervision: { ...release.supervision!, run_started_at: iso(12_000) } }, tests, parser] });
      await open("root");
      expect(line().querySelector("[data-spinner]")).not.toBeNull();
      expect([line().querySelector("[data-verdict-meta]")!.textContent, line().title]).toEqual(["督办 Agent · 正在看", "督办 Agent · Desk computer"]);
    });

    it("removes the redundant Agent activity section even when agent_lifecycle_v1 is advertised", async () => {
      seed({ features: ["agent_lifecycle_v1"] });
      await open("root");
      expect(document.querySelector("[data-testid=todo-section-lifecycle]")).toBeNull();
      expect(api.mock.calls.some(([path]) => path.includes("/lifecycle"))).toBe(false);
    });
  });
});
