// @vitest-environment jsdom
// The cockpit over the real shell: the sidebar on the left, a conversation in the middle, the tasks on the right. What an address
// opens, what the strip of a folded column says, the day before the first task, the receipts that name tasks, and the way to a
// question from anywhere. (The steps from task to Agent and back: AppColumn.test.tsx.) The chats are stand-ins; the hub is faked.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
const media = vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  const state = { wide: true, narrow: false };
  window.matchMedia = ((query: string) => ({ get matches() { return query.startsWith("(min-width") ? state.wide : query.startsWith("(max-width") && state.narrow; }, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  return state;
});
vi.mock("./views/PersonaAssistant", () => ({ PersonaAssistant: () => <div data-main-chat data-chat-dock><RailToggle /><RailFold /><MainTray /><textarea data-composer-input /><DispatchAnchors /></div> }));
vi.mock("./views/chat/ChatView", async (load) => ({ ...(await load<typeof import("./views/chat/ChatView")>()), ChatView: ({ sid, embedded }: { sid: string; embedded?: boolean }) => <div data-transcript={sid}>{!embedded && <><RailToggle /><RailFold /><Ring sid={sid} /></>}</div> }));
vi.mock("./views/Machines", () => ({ Machines: () => <button data-machines-page>Machines</button> }));
vi.mock("./views/Settings", () => ({ Settings: () => <button data-settings-page>Settings</button> }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { t } from "./i18n";
import { openTask } from "./lib/handoff";
import { setLit } from "./lib/lit";
import { ContextRing } from "./views/chat/ConversationBar";
import { ChatDockCards } from "./views/chat/ChatDock";
import { RailFold, RailToggle } from "./views/cockpit/RailStrip";
import { TaskAnchorLine, useDispatchAnchors } from "./views/cockpit/TaskAnchor";
import { setToken } from "./lib/api";
import { afterBack, onOverlayEntry } from "./lib/back-close";
import { foldTray, setOpenNeed, setRail } from "./lib/cockpit";
import { resetDecisionDrafts } from "./lib/decision-drafts";
import { resetCachedDecisions } from "./lib/decisions";
import { FOCUS_DECISION_EVENT, type FocusDecisionDetail } from "./lib/entity-reference-live";
import { getFeedState } from "./lib/feed";
import { loadPages } from "./lib/lazy-page";
import { getPanel, openPanel } from "./lib/panel";
import { navigate } from "./lib/router";
import { getSession, getState, refresh, reset } from "./lib/store";
import type { Todo } from "./lib/todos";
import type { ExternalDecision } from "./lib/types";
import { App } from "./App";
import { todoView } from "./test-support/todo-view";
import "./views/NotFound";
import "./views/cockpit/DecisionDock";
import "./views/cockpit/TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
await loadPages();

const at = "2026-11-10T08:00:00Z";
const session = { machine_id: "mac", session_id: "s1", title: "Release worker", cwd: "/code", status: "working", state: "working", updated_at: at };
const todo: Todo = { id: "t1", title: "Ship the release", created_at: at, updated_at: at, origin: "main", agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }], view: todoView("agent_running") };
function Ring({ sid }: { sid: string }) {
  const row = getSession("mac", sid);
  return row && <ContextRing session={row} main={false} />;
}
function DispatchAnchors() {
  const anchors = useDispatchAnchors(dispatched);
  return anchors.map((anchor, index) => <TaskAnchorLine key={index} {...anchor} />);
}
const MainTray = () => <ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} />;
let dispatched: { id: string; plan?: string }[];

const answers: Record<string, unknown> = {
  "/api/v1/sessions": { sessions: [session] }, "/api/v1/machines": { machines: [{ id: "mac", name: "MacBook", online: true }] }, "/api/v1/todos": { todos: [todo] },
  "/api/v1/assistant": { machine_id: "mac", main: "main", conversations: [] },
};
let host: HTMLDivElement;
let root: Root;
const settle = async (ms = 0) => {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms + 17); });
};
let mounted = false;
const open = async (path: string) => {
  history.replaceState(null, "", path);
  await act(() => refresh());
  await act(async () => root.render(<App />));
  mounted = true;
  await settle();
};
const go = async (to: Parameters<typeof navigate>[0]) => { act(() => navigate(to)); await settle(); };
const press = async (key: string, init: KeyboardEventInit = {}) => {
  act(() => void (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init })));
  // a layer leaves the page once its exit has run
  await settle(320);
};
const sidebar = () => document.querySelector<HTMLElement>("[data-sidebar-column]")!;
const column = () => document.querySelector<HTMLElement>("[data-rail]");
const rail = () => document.querySelector<HTMLElement>("[data-mission-rail]");
const strip = () => document.querySelector<HTMLElement>("[data-rail-strip]");
const tray = () => document.querySelector<HTMLElement>("[data-main-chat] [data-decision-dock]");
const address = () => location.pathname + location.search;

const decision = (id: string, title: string): ExternalDecision => ({ id, state: "pending", state_hash: "h", source: "persona.internal", dedupe_key: `main/${id}`, resume_policy: "wake_main", created_at: at, updated_at: at,
  card: { title, summary: "", actions: [{ id: "o1", label: "Today", on_pick: "answer" }, { id: "o2", label: "Tomorrow", on_pick: "answer" }] } });
const ask = (...decisions: ExternalDecision[]) => { answers["/api/v1/decisions"] = { decisions }; };

beforeAll(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterAll(async () => {
  await act(async () => root.unmount());
  host.remove();
});
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "requestAnimationFrame", "cancelAnimationFrame"] });
  localStorage.clear();
  media.wide = true;
  media.narrow = false;
  dispatched = [];
  answers["/api/v1/todos"] = { todos: [todo] };
  setRail("open");
  setToken("tok");
  Object.assign(getState(), { conn: "online" }); // the socket is not opened here: what is read is from a hub in reach
  vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(Response.json(answers[new URL(url, "http://x").pathname] ?? {}))));
});
afterEach(async () => {
  // an overlay left open takes its history entry off a moment after it: here, not out of the next test's history
  const off = onOverlayEntry() && new Promise<void>((done) => afterBack(() => done()));
  if (mounted) {
    await act(async () => {
      root.render(null);
      if (off) await vi.advanceTimersByTimeAsync(50);
    });
    mounted = false;
  }
  await off;
  history.pushState(null, "", "/");
  setOpenNeed(undefined);
  setLit(null);
  resetDecisionDrafts();
  delete answers["/api/v1/decisions"];
  resetCachedDecisions();
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("what an address opens", () => {
  it("the old task list is the rail: standing where there is room, over the page where there is none", async () => {
    await open("/todos");
    expect(address()).toBe("/");
    expect(rail()?.textContent).toContain(todo.title);
    media.wide = false;
    await act(async () => root.render(null));
    await open("/todos");
    expect(address()).toBe("/");
    expect(column()?.dataset.rail).toBe("floating");
    expect(rail()?.textContent).toContain(todo.title);
  });

  it.each(["/terminal", "/terminal?view=sessions"])("%s, the History page that is gone, is the main conversation under its own address", async (old) => {
    await open(old);
    expect(address()).toBe("/");
    expect(document.querySelector("[data-main-chat]")).not.toBeNull();
    expect(sidebar().querySelector('a[href^="/terminal"]')).toBeNull();
  });

  it("a session opened in the History page is the session's own page, with its Option A live inspector", async () => {
    await open("/s/mac/s1?work=1");
    expect(address()).toBe("/s/mac/s1");
    expect(document.querySelector("main [data-transcript]")?.getAttribute("data-transcript")).toBe("s1");
    expect(column()?.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(column()?.querySelector("[data-page-back]")?.textContent).toBe(todo.title);
  });

  it("no page is named as such, under its own address, with the tasks beside it as beside every page", async () => {
    await open("/no-such-page");
    expect(document.querySelector("[data-main-chat]")).toBeNull();
    expect(address()).toBe("/no-such-page");
    expect(rail()).not.toBeNull();
  });

  it("the terminals have the whole width: no column, no strip", async () => {
    await open("/terminal?view=terminals");
    expect([rail(), strip()]).toEqual([null, null]);
  });
});

describe("the column folds and stands again", () => {
  it("⌘\\ folds the rail to its strip and stands it again, and this browser keeps which", async () => {
    await open("/");
    expect(rail()).not.toBeNull();
    expect(strip()).toBeNull();
    await press("\\", { ctrlKey: true, code: "Backslash" });
    expect(rail()).toBeNull();
    expect(strip()?.textContent).toContain(todo.title);
    expect(localStorage.getItem("persona.rail")).toBe("strip");
    await press("\\", { ctrlKey: true, code: "Backslash" });
    expect(rail()).not.toBeNull();
    expect(strip()).toBeNull();
  });

  it("the rail goes as one movement with the page, seen to its end by the eyes alone; with another page it stands or is gone at once", async () => {
    Object.assign(Element.prototype, { animate: () => ({ finished: new Promise(() => {}), cancel() {} }), getAnimations: () => [] });
    const moves = () => document.querySelector<HTMLElement>("[data-app-shell]")!.dataset.sliding, goes = () => document.querySelector("[data-stage] > [data-rail=standing][aria-hidden]");
    const painted = () => act(async () => { await vi.advanceTimersByTimeAsync(17); });
    try {
      await open("/");
      await painted();
      await press("\\", { ctrlKey: true, code: "Backslash" });
      expect([moves(), Boolean(goes())]).toEqual(["out", true]);
      await go({ name: "session", mid: "mac", sid: "s1" });
      expect([moves(), Boolean(goes())]).toEqual([undefined, false]);
    } finally {
      for (const key of ["animate", "getAnimations"] as const) delete (Element.prototype as Partial<Element>)[key];
    }
  });
});

describe("the sidebar and an Agent in the middle", () => {
  const agentRow = (sid: string) => sidebar().querySelector<HTMLAnchorElement>(`a[href$="/s/mac/${sid}"]`)!;
  const mainRow = () => sidebar().querySelector<HTMLAnchorElement>('a[href="/"]')!;
  const follow = async (link: HTMLElement) => { act(() => link.click()); await settle(); };
  const other = { ...session, session_id: "s2", title: "Free worker", status: "idle", state: "idle", updated_at: new Date().toISOString() };
  beforeEach(() => { answers["/api/v1/sessions"] = { sessions: [session, other] }; });
  afterEach(() => { answers["/api/v1/sessions"] = { sessions: [session] }; });

  it("is the one column on the left, with nothing across the top", async () => {
    await open("/");
    expect(document.querySelectorAll("[data-sidebar-column]")).toHaveLength(1);
    expect(sidebar().textContent).toContain(t("sidebar.search"));
    expect(agentRow("s1").textContent).toContain(session.title);
    expect(document.querySelector("[data-execution-sidebar], [data-horizon]")).toBeNull();
    expect(rail()?.textContent).toContain(todo.title);
  });

  it("opens an Agent in the middle from its row, landing on Option A live inspector with Back to its task or task list, and Main from its own", async () => {
    await open("/");
    await follow(agentRow("s1"));
    expect(address()).toBe("/s/mac/s1");
    expect(document.querySelector("main [data-transcript]")?.getAttribute("data-transcript")).toBe("s1");
    expect(document.querySelector("[data-main-chat]")).toBeNull();
    expect(agentRow("s1").getAttribute("aria-current")).toBe("page");
    expect(column()?.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(column()?.querySelector("[data-page-back]")?.textContent).toBe(todo.title);
    expect(document.querySelectorAll("[data-transcript]")).toHaveLength(1);
    // an Agent with no task: Option A live inspector with Back to every task
    await follow(agentRow("s2"));
    expect(address()).toBe("/s/mac/s2");
    expect(column()?.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(column()?.querySelector("[data-page-back]")?.textContent).toBe(t("cockpit.palette_tasks"));
    await follow(column()!.querySelector<HTMLButtonElement>("[data-page-back]")!);
    expect(rail()?.textContent).toContain(todo.title);
    await follow(mainRow());
    expect(address()).toBe("/");
    expect(document.querySelector("[data-main-chat]")).not.toBeNull();
    expect(column()?.dataset.task).toBeUndefined();
    expect(document.querySelector("[data-agent-live-strip]")).toBeNull();
  });

  it("opens a folded Agent inspector from the ring without a header strip", async () => {
    await open("/s/mac/s1");
    await press("\\", { ctrlKey: true, code: "Backslash" });
    expect(column()).toBeNull();
    expect(strip()).toBeNull();
    // it opens the floating column on the Agent's live inspector, without changing the middle address
    await follow(document.querySelector<HTMLElement>("[data-context-value]")!);
    expect([column()?.dataset.rail, Boolean(column()?.querySelector("[data-agent-inspector]")), column()?.querySelector("[data-page-back]")?.textContent]).toEqual(["floating", true, todo.title]);
    expect(address()).toBe("/s/mac/s1");
  });

  it("the folded strip names the task at hand only in Main, never a question", async () => {
    const goal: Todo = { ...todo, id: "goal", title: "Collector", agents: [] };
    const asks: Todo = { ...todo, id: "asks", title: "Another task" };
    answers["/api/v1/todos"] = { todos: [goal, { ...todo, part_of: "goal" }, { ...asks, agents: [] }] };
    ask({ ...decision("d0", "Which colour?"), todo_id: "asks" });
    setRail("strip");
    await open("/s/mac/s1");
    expect(strip()).toBeNull();
    answers["/api/v1/todos"] = { todos: [asks] };
    await act(() => refresh());
    await go({ name: "persona" });
    // the question open over the message box says its task there already: the strip says it only once that is folded
    expect(strip()).toBeNull();
    onTestFinished(() => foldTray(false));
    await act(async () => foldTray(true));
    expect(strip()?.closest("[data-agent-fold-strip]")).toBeNull();
    expect(strip()?.textContent).toBe(`Another task${t("lib-state-labels.needs_you")}`);
    expect(strip()!.querySelector("[data-strip-state]")!.classList.contains("sr-only")).toBe(false);
    expect(document.querySelector("[data-strip]")!.querySelectorAll("button")).toHaveLength(1);
    // it opens the list of tasks; under it the strip is out of sight, and there again, with the keyboard, once that is gone
    await follow(strip()!);
    expect(document.querySelector('[data-rail="floating"] [data-rail-task="asks"]')).not.toBeNull();
    // there the question is the line under it, which leads to the tray
    expect(document.querySelector('[data-rail="floating"] [data-baton="owner"]')!.textContent).toContain("Which colour?");
    const shown = () => !strip()!.closest("[data-strip]")!.classList.contains("invisible");
    expect(shown()).toBe(false);
    await press("Escape");
    expect([shown(), document.activeElement]).toEqual([true, strip()]);
  });

  it("a question a script asks, which no session holds, stands over Main's message box", async () => {
    answers["/api/v1/interactions"] = { interactions: [{ id: "ix1", machine_id: "mac", session_id: "", kind: "question", tool_name: "personad_ask", agent_label: "Script", created_at: at,
      questions: [{ question: "Publish the draft?", options: [{ label: "Yes" }, { label: "No" }] }] }] };
    onTestFinished(() => { delete answers["/api/v1/interactions"]; });
    await open("/");
    expect(tray()!.textContent).toContain("Publish the draft?");
    expect(rail()!.textContent).not.toContain("Publish the draft?");
  });

  describe("before the first task", () => {
    beforeEach(() => {
      answers["/api/v1/todos"] = { todos: [] };
      answers["/api/v1/sessions"] = { sessions: [] }; // an Agent at work with no task is work too
      answers["/api/v1/decisions"] = { decisions: [] };
    });
    afterEach(() => { answers["/api/v1/sessions"] = { sessions: [session] }; });
    const toggle = () => document.querySelector("[data-rail-toggle]");

    it.each([["a wide window", true], ["a narrow one", false]])("has no rail, no strip and no button for one in %s, and all of it with the first task", async (_on, wide) => {
      media.wide = wide;
      await open("/");
      expect(document.querySelector("[data-main-chat]")).not.toBeNull();
      expect([rail(), strip(), toggle()]).toEqual([null, null, null]);
      // the key of a rail that is not there does not change what the owner chose for it
      await press("\\", { ctrlKey: true, code: "Backslash" });
      expect(rail()?.closest("[data-rail]")?.getAttribute("data-rail")).toBe("floating");
      await press("Escape");
      expect(rail()).toBeNull();
      answers["/api/v1/todos"] = { todos: [todo] };
      await act(() => refresh());
      await settle();
      expect(toggle()).not.toBeNull();
      expect(Boolean(rail())).toBe(wide);
      expect(Boolean(strip())).toBe(!wide);
    });

    it.each([["keeps its place while the tasks are read", "main", true], ["takes none before that where the main conversation has not begun", "", false]])("%s", async (_what, main, stands) => {
      const assistant = answers["/api/v1/assistant"];
      onTestFinished(() => { answers["/api/v1/assistant"] = assistant; });
      answers["/api/v1/assistant"] = { machine_id: "mac", main, conversations: [] };
      const read = vi.mocked(fetch).getMockImplementation()!;
      vi.mocked(fetch).mockImplementation((...args) => String(args[0]).includes("/api/v1/todos") ? new Promise(() => {}) : read(...args));
      history.replaceState(null, "", "/");
      void refresh().catch(() => {});
      await act(async () => root.render(<App />));
      mounted = true;
      await settle();
      expect(Boolean(rail())).toBe(stands);
    });
  });

  it.each<[string, Parameters<typeof openPanel>[0]]>([
    ["its files", { kind: "files", mid: "mac", sid: "s1", cwd: "/code" }], ["Git", { kind: "git", mid: "mac", sid: "s1", cwd: "/code" }],
    ["its review", { kind: "review", mid: "mac", sid: "s1", cwd: "/code" }], ["a file a reply names", { kind: "file", mid: "mac", path: "/code/a.log" }],
  ])("goes Back from an Agent with %s open and Forward to it again, twice", async (_, panel) => {
    const step = async (way: "back" | "forward") => {
      await act(async () => {
        const gone = new Promise((r) => addEventListener("popstate", r, { once: true }));
        history[way]();
        await vi.advanceTimersByTimeAsync(300);
        await gone;
      });
      await settle();
    };
    await open("/");
    await go({ name: "session", mid: "mac", sid: "s1" });
    await act(async () => openPanel(panel));
    await settle();
    for (let i = 0; i < 2; i++) {
      const stood = [];
      for (const way of ["back", "back", "forward", "forward"] as const) { await step(way); stood.push([address(), getPanel()?.kind]); }
      expect(stood).toEqual([["/s/mac/s1", undefined], ["/", undefined], ["/s/mac/s1", undefined], ["/s/mac/s1", panel!.kind]]);
    }
  });
});

describe("a goal beside Main", () => {
  const build = { ...todo, id: "build", part_of: "parent", title: "Build the collector" };
  const schema = { ...todo, id: "schema", part_of: "parent", title: "Settle the schema", agents: [], done_at: at, view: todoView("completed") };
  const release = { ...todo, id: "release", part_of: "parent", title: "Release the collector", agents: [], view: todoView("parked", { reason: "queued", next_actor: "system", waiting_on: [{ id: build.id, title: build.title }] }) };
  const parent = { ...todo, id: "parent", title: "Collector", agents: [], view: todoView("agent_running", { steps: { done: 1, total: 3, running: 1, queued: 1 } }) };
  const card = (id: string) => column()!.querySelector<HTMLButtonElement>(`[data-rail-task="${id}"]`)!;
  const drill = async (button: HTMLElement) => { act(() => { button.focus(); button.click(); }); await settle(); };
  beforeEach(() => { answers["/api/v1/todos"] = { todos: [release, build, schema, parent, todo] }; });

  it("is one row, which the receipts of its parts light with it", async () => {
    dispatched = [{ id: "schema", plan: "synthetic-plan" }, { id: "build", plan: "synthetic-plan" }, { id: "release" }];
    await open("/");
    const dots = (id: string) => [...card(id).closest(".ck-row")!.querySelectorAll<HTMLElement>("[data-part]")].map((dot) => dot.dataset.part);
    expect([dots("parent").length, dots("t1")]).toEqual([3, []]);
    expect(card("build")).toBeNull();
    expect(host.querySelector('[data-task-anchor="parent"]')!.textContent).toContain(t("cockpit.anchor_subtasks", { title: parent.title, count: 2 }));
    expect(host.querySelector('[data-task-anchor="release"]')!.textContent).toContain(t("cockpit.anchor_added"));
    act(() => setLit({ ids: ["release"], from: "chat" }));
    expect(card("parent").closest(".ck-row")!.hasAttribute("data-lit")).toBe(true);
  });

  it("ends the line of a task with why it takes a new agent, and where it runs", async () => {
    const task = { title: "Task", prompt: "p", machine: "mac", cwd: "/code" };
    getFeedState().plans["synthetic-plan"] = { id: "synthetic-plan", conversation: "main", state: "started", tasks: [{ ...task, todo_id: "t1", new_agent: "final review" }, { ...task, todo_id: "build" }] };
    getFeedState().plans["synthetic-join"] = { id: "synthetic-join", conversation: "main", state: "started", tasks: [{ ...task, reuse_todo: "release", new_agent: "agent could not return" }] };
    dispatched = [{ id: "t1", plan: "synthetic-plan" }, { id: "build", plan: "synthetic-plan" }, { id: "release", plan: "synthetic-join" }];
    await open("/");
    delete getFeedState().plans["synthetic-plan"];
    delete getFeedState().plans["synthetic-join"];
    const end = (id: string) => host.querySelector(`[data-task-anchor="${id}"] [data-task-anchor-end]`)!.textContent;
    expect([end("t1"), end("build"), end("release")]).toEqual([
      `${t("assistant-tasks.new_agent_why", { why: "final review" })} · MacBook`,
      "MacBook",
      t("assistant-tasks.new_agent_why", { why: "agent could not return" }),
    ]);
  });

  /** Writes to Main about the goal, in the box at its foot. */
  const send = async () => {
    await drill(card("parent"));
    const field = column()!.querySelector("textarea")!;
    await act(async () => {
      field.focus();
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(field, "Hold it");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => {
      field.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", metaKey: true, bubbles: true, cancelable: true }));
      await vi.advanceTimersByTimeAsync(400);
    });
    await settle();
  };

  it("sending about it leaves the column where it stands; one that floats over Main makes room for the message, and the keyboard goes to Main", async () => {
    await open("/");
    await send();
    expect([column()?.dataset.task, column()!.querySelector("textarea")!.value]).toEqual(["parent", ""]);
    await act(async () => root.render(null));
    media.wide = false;
    await open("/");
    await drill(document.querySelector<HTMLButtonElement>("[data-rail-toggle]")!);
    const main = host.querySelector<HTMLTextAreaElement>("[data-main-chat] textarea")!;
    main.getClientRects = () => [new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList;
    await send();
    expect([column(), strip() !== null, onOverlayEntry(), document.activeElement]).toEqual([null, true, false, main]);
  });
});

describe("from anywhere to anywhere", () => {
  const click = async (el: Element | null | undefined) => { act(() => { (el as HTMLElement).focus(); (el as HTMLElement).click(); }); await settle(); };
  /** What the owner sees: the address, and what of the column lies over the page there. */
  const seen = () => [address(), ...(column()?.dataset.rail === "page" || column()?.dataset.rail === "floating" ? [column()!.dataset.task ?? "list"] : [])];
  const back = async () => {
    await act(async () => {
      const gone = new Promise((r) => addEventListener("popstate", r, { once: true }));
      history.back();
      await vi.advanceTimersByTimeAsync(50);
      await gone;
    });
    await settle();
  };
  const card = () => document.querySelector<HTMLElement>("[data-open-need]");
  const name = async (id: string) => {
    const detail: FocusDecisionDetail = { id };
    act(() => void window.dispatchEvent(new CustomEvent(FOCUS_DECISION_EVENT, { detail })));
    await settle(40);
    return detail.handled;
  };

  // Opens over a conversation what `from` says, then goes where `to` says.
  const FROM = {
    "the list": async () => { await click(document.querySelector("[data-rail-toggle]")); },
    "a task": async () => { act(() => openTask("t1")); await settle(); },
    "a page": async () => { await go({ name: "machines" }); },
    "Settings": async () => { await go({ name: "settings" }); },
  };
  const TO: Record<string, [Parameters<typeof navigate>[0], string]> = { "an Agent": [{ name: "session", mid: "mac", sid: "s1" }, "/s/mac/s1"], "a page": [{ name: "machines" }, "/machines"], "Settings": [{ name: "settings" }, "/settings"] };
  it.each(Object.keys(FROM).flatMap((from) => Object.keys(TO).filter((to) => to !== from).map((to) => [from, to] as const)))("from %s to %s on a phone: that is what is seen, and Back always changes something", async (from, to) => {
    media.wide = false;
    media.narrow = true;
    await open("/s/mac/s1");
    await go({ name: "persona" });
    await FROM[from as keyof typeof FROM]();
    const [route, want] = TO[to];
    await go(route);
    expect(seen()).toEqual([want]);
    let last = JSON.stringify(seen());
    for (let i = 0; i < 6 && address() !== "/s/mac/s1" || i === 0; i++) {
      await back();
      expect(JSON.stringify(seen())).not.toBe(last);
      last = JSON.stringify(seen());
    }
    expect(address()).toBe("/s/mac/s1");
  });

  it.each<[string, string, () => Promise<void>, boolean]>([
    ["with a task beside Main", "/", FROM["a task"], true], ["with a task over Main", "/", FROM["a task"], false],
    ["on another page", "/", FROM["a page"], true], ["beside an Agent", "/s/mac/s1", async () => {}, true], ["on the terminals", "/terminal?view=terminals", async () => {}, true],
  ])("a decision named %s is put in front of the owner, with the keyboard", async (_, path, over, wide) => {
    media.wide = wide;
    ask(decision("d0", "Which colour?"), decision("d1", "Which day?"));
    await open(path);
    await over();
    const stood = column()?.dataset.rail === "standing" ? column()?.dataset.task ?? (column()?.querySelector("[data-agent-inspector]") ? "t1" : undefined) : undefined;
    expect(await name("d1")).toBe(true);
    await settle();
    expect(card()?.textContent).toContain("Which day?");
    expect(card()!.closest("[inert]")).toBeNull();
    expect(seen()).toEqual(["/"]);
    // The column keeps its task on Main.
    expect(column()?.dataset.task).toBe(stood);
    expect(document.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(card()!.contains(document.activeElement)).toBe(true);
  });

  it("⌘J goes to the open question, then on to the next at each press, and round again", async () => {
    ask(decision("d0", "Which colour?"), decision("d1", "Which day?"), decision("d2", "Which city?"));
    await open("/");
    const next = async () => {
      act(() => void (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent("keydown", { key: "j", code: "KeyJ", ctrlKey: true, bubbles: true, cancelable: true })));
      await settle(40);
      return card()!.querySelector("[data-card-frame-title]")?.textContent;
    };
    act(() => document.querySelector<HTMLElement>("[data-composer-input]")!.focus());
    expect([await next(), await next(), await next(), await next()]).toEqual(["Which colour?", "Which day?", "Which city?", "Which colour?"]);
    // one opened by hand is where it goes on from
    await click(tray()!.querySelector('[data-seg][title="Which day?"]'));
    expect(await next()).toBe("Which city?");
  });

  it.each<[string, string, () => Promise<void>]>([
    ["over a task", "/", FROM["a task"]],
    ["on an Agent's page, whose terminal has a key of its own", "/s/mac/s1", async () => {}],
  ])("⌘J %s goes to the open question, over Main's message box", async (_, path, over) => {
    media.wide = false;
    ask(decision("d0", "Which colour?"), decision("d1", "Which day?"));
    await open(path);
    await over();
    await press("j", { ctrlKey: true, code: "KeyJ" });
    await settle();
    expect(seen()).toEqual(["/"]);
    expect(card()?.textContent).toContain("Which colour?");
    expect(card()!.contains(document.activeElement)).toBe(true);
  });

  it.each([{ isComposing: true }, { keyCode: 229 }])("Esc that ends an input method's word (%o) takes no step back", async (composing) => {
    media.wide = false;
    await open("/");
    await FROM["a task"]();
    act(() => column()!.querySelector("textarea")!.focus());
    await press("Escape", composing);
    expect(seen()).toEqual(["/", "t1"]);
    await press("Escape");
    expect(seen()).toEqual(["/"]);
  });

  it("the floating column takes the keyboard as it opens and gives it back as it goes; over a phone's page nothing else takes input", async () => {
    media.wide = false;
    await open("/");
    const toggle = document.querySelector<HTMLElement>("[data-rail-toggle]")!;
    toggle.getClientRects = () => [new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList;
    await click(toggle);
    expect([column()?.getAttribute("role"), column()?.getAttribute("aria-label"), column()?.contains(document.activeElement)]).toEqual(["dialog", t("cockpit.rail"), true]);
    expect(document.querySelector("main")?.hasAttribute("inert")).toBe(false);
    await press("Escape");
    expect([column(), document.activeElement]).toEqual([null, toggle]);
    media.narrow = true;
    await act(async () => root.render(null));
    await open("/");
    await click(document.querySelector("[data-rail-toggle]"));
    expect(column()?.getAttribute("aria-modal")).toBe("true");
    expect(document.querySelector("main")?.hasAttribute("inert")).toBe(true);
  });

  it("⌘K over an open menu closes it: the keys are the palette's, and nothing the menu holds runs", async () => {
    Element.prototype.scrollIntoView ??= () => {};
    await open("/todos?id=t1");
    await click(sidebar().querySelector(`[aria-label="${t("sidebar.add_agent")}"], [aria-haspopup=menu]`));
    const menu = () => document.querySelector("[role=menu]");
    expect(menu()).not.toBeNull();
    await press("k", { ctrlKey: true });
    await act(() => vi.dynamicImportSettled());
    await settle();
    expect(document.activeElement?.closest("[data-shortcut-layer]")).not.toBeNull();
    expect(menu()).toBeNull();
    await press("Escape");
    expect([address(), column()?.dataset.task]).toEqual(["/", "t1"]);
  });
});
