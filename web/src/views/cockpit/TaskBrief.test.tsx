// @vitest-environment jsdom
// A task as a page of the right column, with parts or without: its mark and its name, who is on it by what they run on, its
// parts as rows of the list it was opened from, what it must meet, and the box that talks to Main. A question it asks is answered
// in the tray, which the word beside its name leads to. The store is real, the hub faked, the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { clock, shortDuration } from "../../lib/format";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { column } from "../../lib/entry";
import { consumeMainMessageJump, openTask, useMainMessageJump } from "../../lib/handoff";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { setRoster } from "../../lib/managers";
import { missionOf } from "../../lib/mission";
import { stateName } from "../../lib/state-labels";
import { applyMachine, getState, putTodo, reset, upsertSession } from "../../lib/store";
import { makeSessionLookup, type Todo, type TodoAgent } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { TaskPage } from "./TaskBrief";
import { TreeRewokenAgentRow } from "./TreeRows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = new Date().toISOString(), ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const link = (id: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "mac", session_id: id, linked_at: at, ...patch }) as TodoAgent;
const lead = link("lead", { source: "leader" });
const session = (id: string, state: string, patch: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: id, title: `Title of ${id}`, cwd: "/w", status: state, state, updated_at: at, last_text: "said this", ...patch }) as Session;
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: `Task ${id}`, origin: "main", created_at: at, updated_at: at, view: todoView("agent_running"), ...patch }) as Todo;
const supervised = (state: string, round = 0) => ({ supervision: { supervisor: "mac/lead", state, round, done_when: ["It ships"] } }) as Partial<Todo>;
const question = (id: string, sid: string) => ({ id, kind: "question", machine_id: "mac", session_id: sid, created_at: at, questions: [{ question: `Question ${id}?` }] }) as Interaction;

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const load = (todos: Todo[], sessions: Session[], interactions: Interaction[] = []) => Object.assign(getState(), { assistant: { machine_id: "mac", main: "main", conversations: [] }, todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
  machines: [{ id: "mac", name: "MacBook", online: true }], sessions: { mac: sessions }, interactions });
const draw = async (id: string, agent?: string, title = "") => {
  await act(async () => root.render(<MissionProvider><TaskPage key={id} id={id} title={title} agent={agent ? { mid: "mac", sid: agent } : undefined} /></MissionProvider>));
  await settle();
};
const open = async (todos: Todo[], sessions: Session[] = [], interactions: Interaction[] = [], agent?: string) => { load(todos, sessions, interactions); await draw(todos[0].id, agent); };
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const heading = () => q("[data-task-heading]")!;
const mark = (el: Element | null | undefined) => el?.querySelector<HTMLElement>("[data-mark]")?.dataset.mark;
const row = (id: string) => q<HTMLButtonElement>(`[data-rail-task="${id}"]`);
const end = (id: string) => row(id)!.querySelector(".ck-end")!.textContent;
const parts = () => [...host.querySelectorAll<HTMLElement>("[data-task-parts] [data-rail-stop]:not([data-fold-dots])")].map((el) => el.dataset.railTask ?? el.dataset.agentRow);
const dots = (key: string) => q<HTMLButtonElement>(`[data-fold-dots="${key}"]`)!;
const drawn = (el: HTMLElement) => [...el.querySelectorAll<HTMLElement>("[data-state]")].map((dot) => dot.dataset.state);
const people = () => [...host.querySelectorAll<HTMLElement>("[data-task-people] [data-agent-row]")];
/** The line of whoever checks the task. */
const checks = () => q<HTMLButtonElement>("[data-supervisor]");
/** What turns on the page, by the heading or the Agent it is on. */
const turning = () => [...host.querySelectorAll("[data-spinner]")].map((el) => {
  const row = el.closest<HTMLElement>("[data-task-heading], [data-agent-row], [data-worker-agent], [data-supervisor]");
  return row?.dataset.agentRow ?? row?.dataset.workerAgent ?? row?.dataset.supervisor ?? (row ? "heading" : "");
});
const click = async (el: Element | null | undefined) => { await act(async () => (el as HTMLElement).click()); await settle(); };
const fold = (testId: string) => q<HTMLButtonElement>(`[data-testid=${testId}] [data-detail-fold]`);

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: url.split("/").at(-2), revision: 1, repositories: [] } : {})));
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  for (const name of getCockpit().whole) setWhole(name, false);
  setRoster(null);
  resetManagerChoice();
  reset();
  vi.unstubAllGlobals();
});

describe("a task without parts", () => {
  const building = task("t", { agents: [link("work"), lead], ...supervised("") });

  it("is its name, what its Agent runs on, what it must meet, a record behind a line, and one box; nothing an Agent said or its live step", async () => {
    await open([{ ...building, notes: "Mind the old clients" }], [session("work", "working", { activity: "npm run build" }), session("lead", "idle")]);
    expect([...host.querySelectorAll("h2")].map((el) => el.textContent)).toEqual(["Task t"]);
    expect([checks()!.textContent, people().map((el) => el.textContent)]).toEqual(["Title of lead" + t("cockpit.role_supervisor"), ["Title of workMacBook · w"]]);
    expect(host.innerHTML).not.toContain("said this");
    // what it must meet stands open, what was written down is a click away
    expect(fold("todo-section-criteria")!.textContent).toBe(t("todos.detail_criteria") + t("todos.criteria_checked", { count: "0/1" }));
    expect(host.textContent).toContain("It ships");
    expect(host.textContent).not.toContain("Mind the old clients");
    await click(fold("todo-record"));
    await click(fold("todo-order"));
    expect(host.textContent).toContain("Mind the old clients");
    expect(host.querySelectorAll("textarea")).toHaveLength(1);
    expect(q("[data-task-parts], [role=tablist], header [aria-label]")).toBeNull();
  });

  it("omits a repeated task title and tells several workers apart", async () => {
    await open([building], [session("work", "working", { title: "Task  t", activity: "npm run build" }), session("lead", "idle")]);
    expect([people()[0].textContent, people()[0].title]).toEqual(["MacBook · w", "Task t\n/w"]);
    await open([task("t", { agents: [link("bare"), link("gone", { title: "Collector retries" })] })], [session("bare", "working", { title: "", cwd: "/code/collector" })]);
    expect(people().map((el) => el.querySelector("[data-agent-name]")!.textContent)).toEqual(["collector", "Collector retries"]);
  });

  it.each<[string, Todo, string[], string[]]>([
    ["the task heading and worker while it builds", building, ["work"], ["heading", "mac/work"]],
    ["the supervisor while it checks, the worker being through", task("t", { agents: [link("work"), lead], ...supervised("pending_review") }), ["lead"], ["mac/lead"]],
    ["nobody once Main has it", task("t", { agents: [link("work"), lead], ...supervised("ready_for_main_closeout") }), [], []],
  ])("shows motion on %s", async (_, todo, busy, want) => {
    await open([todo], ["work", "lead"].map((id) => session(id, busy.includes(id) ? "working" : "idle")));
    expect(turning()).toEqual(want);
    if (busy.includes("lead")) {
      await click(checks());
      await draw(todo.id, "lead");
      expect(checks()!.getAttribute("aria-current")).toBe("true");
      expect(turning()).toEqual(want);
    }
  });

  it("a click on an Agent gives it the middle, the column stays on the task, and going between two of them moves no word", async () => {
    const pair = task("t", { agents: [link("helper", { source: "spawned", linked_at: ago(5) }), link("work", { linked_at: ago(50) })] });
    const busy = [session("work", "working", { activity: "Running the tests" }), session("helper", "working", { activity: "Reading" })];
    await open([pair], busy);
    const before = people().map((el) => el.textContent);
    expect(before).toEqual(["Title of workMacBook · w", "Title of helperw"]);
    expect.soft(heading().querySelector("[data-spinner].busy-motion"), "working task heading").not.toBeNull();
    expect(people().map((el) => el.querySelector("[data-spinner].busy-motion") !== null)).toEqual([true, true]);
    for (const sid of ["helper", "work"]) {
      await click(q(`[data-agent-row="mac/${sid}"]`));
      expect([location.pathname, column().task]).toEqual([`/s/mac/${sid}`, null]);
      await draw("t", sid);
      expect(people().filter((el) => el.getAttribute("aria-current")).map((el) => el.dataset.agentRow)).toEqual([`mac/${sid}`]);
      expect.soft(people().map((el) => el.querySelector("[data-spinner].busy-motion") !== null), `working rows after selecting ${sid}`).toEqual([true, true]);
      expect.soft(heading().querySelector("[data-spinner].busy-motion"), "working task heading after selection").not.toBeNull();
      expect(people().map((el) => el.textContent)).toEqual(before);
    }
  });

  it("stops turning when the selected worker hands in", async () => {
    await open([building], [session("work", "working"), session("lead", "idle")], [], "work");
    expect(turning()).toEqual(["heading", "mac/work"]);
    const later = new Date(Date.now() + 1).toISOString();
    await act(async () => {
      upsertSession(session("work", "unread", { completed_at: later, updated_at: later }));
      putTodo({ ...building, ...supervised("pending_review"), view: todoView("finished_unseen"), updated_at: later });
    });
    await settle();
    expect([mark(heading()), mark(people()[0]), people()[0].getAttribute("aria-current")]).toEqual(["handed", "unread", "true"]);
    expect(people()[0].querySelector('span[data-state="unread"][data-shape="dot"]')).toBeTruthy();
    expect(turning()).toEqual([]);
  });

  it("shows a selected supervisor as offline when its computer disconnects during review", async () => {
    const todo = task("t", { agents: [link("work"), lead], supervision: {
      supervisor: "mac/lead", state: "pending_review", run_started_at: at,
    } });
    await open([todo], [session("work", "idle"), session("lead", "working")], [], "lead");
    expect(turning()).toEqual(["mac/lead"]);
    await act(async () => applyMachine({ id: "mac", name: "MacBook", online: false }));
    await settle();
    expect([getState().conn, checks()!.getAttribute("aria-current")]).toEqual(["online", "true"]);
    expect([mark(heading()), mark(checks()), turning()]).toEqual(["away", "away", []]);
  });

  it("marks where it stands and says at the end what is wrong, and what else the mark leaves open", async () => {
    const says = () => [mark(heading()), q("[data-task-end]")?.textContent];
    await open([task("t", { view: todoView("rest"), launch_state: "queued" })]);
    expect(says()).toEqual(["waits", stateName("waiting")]);
    await open([task("t", { start_error: "The port is taken", view: todoView("failed_start") })]);
    expect([says(), q("[data-testid=todo-detail-start-failed]") !== null]).toEqual([["failed", stateName("failed")], true]);
    await open([task("t", { done_at: at, cancelled_at: at, done_by: "cancelled", view: todoView("canceled") })]);
    expect(says()).toEqual(["undone", expect.stringMatching(new RegExp(`^${t("lib-todos.review_cancelled")} · \\d\\d:\\d\\d$`))]);
    // the mark says that it is done; the end, when
    await open([task("t", { done_at: at, view: todoView("completed") })]);
    expect(says()).toEqual(["done", expect.stringMatching(/^\d\d:\d\d$/)]);
    // a wait outside stands in the page with all there is to it
    const gate = { label: "PR review", summary: "Merge once it is approved", actor: "@reviewer", link: "https://github.com/example/app/pull/530", until: ago(180) };
    await open([task("t", { view: todoView("parked", { since: ago(300), gate }) })]);
    expect(says()).toEqual(["waits", stateName("waiting")]);
    for (const said of [gate.label, gate.summary, gate.actor]) expect(q("[data-task-evidence]")!.textContent).toContain(said);
    expect(q("[data-task-evidence] a")!.getAttribute("href")).toBe(gate.link);
  });

  it("asks nothing here: one that somebody checks has the question as its first line, any other says that it needs the owner, and both lead to it in the tray", async () => {
    const ends = () => q("[data-task-end]")?.textContent, needs = [session("work", "needs_you"), session("lead", "idle")];
    await open([{ ...building, supervision_log: { log: [] } }], needs, [question("one", "work"), question("two", "work")]);
    expect([mark(heading()), ends()]).toEqual(["needs", undefined]);
    expect(q("[data-verdict-line]")!.textContent).toBe(t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: "Question one?" }));
    expect(q("[data-verdict-meta]")!.textContent).toBe([t("todos.verdict_asked", { time: clock(at) }), t("todos.verdict_questions", { count: 2 })].join(" · "));
    await click(q("[data-ask]"));
    expect(getCockpit()).toMatchObject({ openNeed: expect.stringContaining("one"), summoned: true, trayFolded: false });
    // without a named supervisor, the root still shows the question once
    await open([task("t", { agents: [link("work")] })], needs, [question("three", "work")]);
    expect([mark(heading()), ends(), checks()!.dataset.supervisor]).toEqual(["needs", undefined, ""]);
    expect(q("[data-verdict-line]")!.textContent).toBe(t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: "Question three?" }));
    await click(q("[data-ask]"));
    expect(getCockpit().openNeed).toContain("three");
    expect(q("[data-need], [data-card-frame]")).toBeNull();
  });

  it("once it is over it keeps who did it, has what it had to meet behind a line, and still has the box", async () => {
    await open([task("t", { done_at: at, agents: [link("work", { released_at: at })], view: todoView("completed"), ...supervised("accepted") })], [session("work", "idle")]);
    expect([mark(heading()), people().map((el) => el.dataset.agentRow)]).toEqual(["done", ["mac/work"]]);
    expect(fold("todo-section-criteria")!.getAttribute("aria-expanded")).toBe("false");
    expect(q<HTMLTextAreaElement>("[data-task-composer] textarea")!.placeholder).toContain(t("cockpit.arrange_next"));
  });

  it("says whose answer its Agent waits for under its name, once, with the way to that Agent", async () => {
    const waiting = session("work", "idle", { wait: { kind: "agent", who: "Codex" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: "other" } } });
    await open([task("t", { agents: [link("work")], view: todoView("someone_else", { wait: { kind: "agent", who: "Codex" } }) })], [waiting, session("other", "working", { title: "Build the seam" })]);
    const blocker = () => q<HTMLButtonElement>('[data-blocker="agent:mac/other"]')!;
    expect([blocker().querySelector("[data-blocker-title]")!.textContent, mark(blocker())]).toEqual(["Build the seam", "live"]);
    // the worker's own line does not say it again, and nor does the end of the name
    expect([people()[0].textContent!.includes(t("lib-state-labels.wait_agent", { who: "Codex" })), q("[data-task-end]")]).toEqual([false, null]);
    await click(blocker());
    expect([location.pathname, column().task]).toEqual(["/s/mac/other", null]);
  });

  it("names whom it waits for where no run says which session that is, with nothing to press", async () => {
    await open([task("t", { view: todoView("someone_else", { wait: { kind: "agent", who: "Release bot" } }) })], []);
    expect([q('[data-blocker="agent:Release bot"]')!.tagName, q('[data-blocker="agent:Release bot"]')!.textContent]).toEqual(["DIV", "Release bot"]);
  });

  it.each([false, true])("opens the task's Main supervision turn from the detail link (shared supervisor: %s)", async (shared) => {
    const supervision = { supervisor: "main", state: "pending_review", done_when: ["It ships"] } as const;
    const parent = task("parent", { supervision: { ...supervision, done_when: ["All parts ship"] } });
    const todo = task("t", { supervision: { ...supervision, done_when: ["It ships"] }, part_of: shared ? parent.id : undefined });
    let request: ReturnType<typeof useMainMessageJump> = null;
    const Asked = () => { request = useMainMessageJump(); return null; };
    load(shared ? [todo, parent] : [todo], []);
    await act(async () => root.render(<MissionProvider><TaskPage id={todo.id} title="" /><Asked /></MissionProvider>));
    await settle();
    if (shared) await click(fold("todo-supervision-log"));
    await click(q('button[data-supervisor="main"]'));
    expect(request).toMatchObject({ supervisionTodo: todo.id });
    await act(async () => { if (request) consumeMainMessageJump(request.seq); });
  });

  it("leads from when it was given out to the place in Main where that was said, beside an Agent and beside Main, and stays where it is", async () => {
    let asked: string | undefined;
    const Asked = () => { asked = useMainMessageJump()?.dispatch.todoId; return null; };
    for (const from of ["/s/mac/work", "/"]) {
      await open([building], [session("work", "working"), session("lead", "idle")]);
      history.pushState(null, "", from);
      openTask("t");
      await act(async () => root.render(<MissionProvider><TaskPage id="t" title="" /><Asked /></MissionProvider>));
      await settle();
      if (fold("todo-record")!.getAttribute("aria-expanded") === "false") await click(fold("todo-record"));
      await click(q("[data-testid=todo-record] p button"));
      expect([location.pathname, column().task?.id, asked]).toEqual(["/", "t", "t"]);
    }
    // one that Main did not give out has no such place
    await open([{ ...building, origin: "another" }], [session("work", "working"), session("lead", "idle")]);
    expect(q("[data-testid=todo-record] p button")).toBeNull();
  });

  it("lists what it must meet two lines each, the rest of a long one a click away", async () => {
    const cut = (name: "scrollHeight" | "clientHeight", value: (el: HTMLElement) => number) => Object.defineProperty(HTMLElement.prototype, name, { configurable: true, get(this: HTMLElement) { return value(this); } });
    const long = "Check it read only, then raise the change for the staging cluster. ".repeat(4).trim();
    cut("scrollHeight", (el) => (el.textContent ?? "").length > 100 ? 80 : 40);
    cut("clientHeight", () => 40);
    try {
      await open([task("t", { agents: [link("work")], brief: { done_when: ["It ships", long] } } as Partial<Todo>)], [session("work", "working")]);
      const rows = [...host.querySelectorAll<HTMLElement>("[data-testid=todo-brief-criteria] li")];
      const toggle = () => rows[1].querySelector<HTMLButtonElement>("[data-criterion-toggle]")!, words = () => rows[1].querySelector<HTMLElement>(".select-text")!;
      expect(rows.map((el) => el.querySelectorAll("[data-criterion-toggle]").length)).toEqual([0, 1]);
      expect(words().className).toContain("line-clamp-2");
      await click(toggle());
      expect([toggle().getAttribute("aria-expanded"), words().className.includes("line-clamp-2")]).toEqual(["true", false]);
    } finally {
      for (const name of ["scrollHeight", "clientHeight"]) Reflect.deleteProperty(HTMLElement.prototype, name);
    }
  });
});

describe("a goal", () => {
  const goal = task("p", { title: "Collector", view: todoView("agent_running", { steps: { done: 1, total: 5, running: 2 } }), ...supervised("") });
  const past = task("past", { part_of: "p", done_at: at, view: todoView("completed"), agents: [link("early", { released_at: at })] });
  const busy = task("busy", { part_of: "p", agents: [link("work"), lead], ...supervised("") });
  const asks = task("asks", { part_of: "p", agents: [link("asker")], view: todoView("agent_asks") });
  const next = task("next", { part_of: "p", launch_state: "queued", view: todoView("rest", { reason: "queued", next_actor: "system" }) });
  const still = task("still", { part_of: "p", agents: [link("quiet")], updated_at: ago(44), view: todoView("rest") });
  const sessions = [session("work", "working", { activity: "npm run build" }), session("lead", "idle"), session("early", "idle"), session("asker", "needs_you"), session("quiet", "idle", { updated_at: ago(44) })];

  it("tracks the language of each live title in the heading, pinned bar and nested rows", async () => {
    await open([{ ...goal, title: "Review 骨直令返" }, busy], sessions);
    const langs = () => [q("header span[aria-hidden]")!.lang, heading().querySelector("h2")!.lang, row("busy")!.querySelector<HTMLElement>("[data-flip-title]")!.lang];
    expect(langs()).toEqual(["zh-Hans", "zh-Hans", ""]);
    await act(async () => {
      putTodo(goal);
      putTodo({ ...busy, title: "Check 123 字形" });
    });
    expect(langs()).toEqual(["", "", "zh-Hans"]);
  });

  it("keeps a mixed question in the same language on its row and its task page", async () => {
    const text = "检查「テスト」的字形吗？";
    await open([goal, busy, asks], sessions, [{ ...question("check", "asker"), questions: [{ question: text }] }]);
    const line = q('[data-task-parts] [data-baton="owner"] .ck-words')!;
    expect(line.textContent).toContain(text);
    expect(line.lang).toBe("zh-Hans");
    await draw(asks.id);
    const detail = q("[data-verdict-line]")!;
    expect(detail.textContent).toBe(line.textContent);
    expect(detail.lang).toBe(line.lang);
  });

  it("shapes the parent and supervisor titles in the task record independently", async () => {
    const topic = task("topic", { title: "复盘（ツ）", part_of: goal.id });
    const step = task("step", { part_of: topic.id, agents: [link("work", { source: "worker", via: goal.id })] });
    await open([step, topic, { ...goal, title: "Review 骨直令返", agents: [lead] }], sessions);
    await click(fold("todo-record"));
    const parent = q('[data-open-todo="topic"]')!, supervisor = q('[data-open-todo="p"]')!;
    expect([parent.lang, supervisor.lang]).toEqual(["zh-Hans", "zh-Hans"]);
    await act(async () => putTodo({ ...topic, title: "Review 123" }));
    expect([parent.lang, supervisor.lang]).toEqual(["", "zh-Hans"]);
  });

  it("lists its parts as the list it was opened from does: who needs the owner, who is at work by what they run on, and behind the root's dots who waits and what is over", async () => {
    await open([goal, past, still, next, busy, asks], sessions, [question("one", "asker")]);
    expect([heading().querySelector("h2")!.textContent, q("[data-task-end]")!.textContent]).toEqual(["Collector", stateName("needs_you")]);
    // a dot for each part under its name, and what they count to
    expect([[...host.querySelectorAll<HTMLElement>("[data-task-heading] [data-part]")].map((dot) => dot.dataset.part), q("[data-task-parts-line]")!.textContent]).toEqual([["done", "live", "needs", "rest", "rest"],
      [t("cockpit.parts_done", { count: 1 }), t("cockpit.parts_at", { count: 1 }), t("cockpit.parts_needs", { count: 1 }), t("cockpit.parts_waiting", { count: 2 })].join(" · ")]);
    // what waits and what is over stand behind the root's dots, a dot a part, and no row stands there only to be pressed
    const root = () => dots("x:root:p");
    expect([parts(), drawn(root()), root().getAttribute("aria-expanded"), root().getAttribute("aria-label"), row("next"), row("past")])
      .toEqual([["asks", "busy"], ["waits", "waits", "done"], "false", `${t("cockpit.fold_more", { count: 3 })} · ${stateName("waiting")} 2 · ${t("cockpit.finished")} 1`, null, null]);
    await click(root());
    expect([parts(), root().getAttribute("aria-expanded")]).toEqual([["asks", "busy", "next", "still"], "true"]);
    // what asks or is under way stands on the unified running ground, what waits does not
    expect(["asks", "busy", "next", "still"].map((id) => row(id)!.closest('[data-zone="run"]') !== null)).toEqual([true, true, false, false]);
    expect([q('[data-task-parts] [data-baton="works"]')!.textContent, q('[data-task-parts] [data-baton="works"]')!.title.split("\n")[0]]).toEqual(["w", "Title of work"]);
    expect(["asks", "busy", "still", "next"].map((id) => mark(row(id)))).toEqual(["needs", "live", "waits", "waits"]);
    expect([end("busy"), row("still")!.parentElement!.querySelector(".ck-words")!.textContent]).toEqual(["", `w · ${shortDuration(44 * 60_000)}`]);
    // The goal needs the owner. Its active part still shows who is at work.
    expect(turning()).toEqual(["mac/work"]);
    // what is over stands after what waits
    expect(row("still")!.compareDocumentPosition(row("past")!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect([mark(row("past")), end("past")]).toEqual(["done", expect.stringMatching(/^\d\d:\d\d$/)]);
    await click(root());
    expect([parts(), row("past")]).toEqual([["asks", "busy"], null]);
    await click(root());
    // it stays so while the column has been on a part
    await draw("busy");
    await draw("p");
    expect(row("past")).not.toBeNull();
    // what the goal itself must meet waits under its parts
    expect(fold("todo-section-criteria")!.getAttribute("aria-expanded")).toBe("false");
  });

  it("says that it needs the owner while a part does, and leads to that question", async () => {
    await open([goal, busy, asks], sessions, [question("one", "asker")]);
    expect(mark(heading())).toBe("needs");
    await click(q("[data-task-end] [data-ask]"));
    expect(getCockpit().openNeed).toContain("one");
  });

  it("three levels deep, says how many parts failed, never that it is at work, and takes the owner to the first of them", async () => {
    const topic = task("inbox", { part_of: "p", title: "Inbox" });
    // at work and broken off at once: the goal's own state is still running, so its word would be that
    const broke = task("a-broke", { part_of: "inbox", agents: [link("broke")], start_error: "Branch conflict", view: todoView("failed_start", { section: "working", next_actor: "system" }) });
    const live = task("b-live", { part_of: "inbox", agents: [link("live")] });
    await open([goal, topic, broke, live], [session("broke", "working"), session("live", "working")]);
    const end = () => q<HTMLButtonElement>("[data-task-end] [data-ask]")!;
    expect([mark(heading()), end().textContent, end().classList.contains("text-red")]).toEqual(["failed", t("cockpit.parts_failed", { count: 1 }), true]);
    // shut, the press opens the topic again and lands on the part that failed; it asks nothing, so the tray is left alone
    const before = getCockpit().openNeed, topicHead = () => q('[data-branch-head="grp:inbox"]')!;
    await click(topicHead());
    expect([topicHead().getAttribute("aria-expanded"), row("a-broke")]).toEqual(["false", null]);
    await click(end());
    expect([topicHead().getAttribute("aria-expanded"), document.activeElement === row("a-broke"), getCockpit().openNeed]).toEqual(["true", true, before]);
  });

  it("keeps folder · model · effort on working parts, never switching to session activity or background command progress", async () => {
    const claudeTask = task("p-claude", { part_of: "p", agents: [link("c1"), lead], ...supervised("") });
    const agyTask = task("p-agy", { part_of: "p", agents: [link("a1", { agent: "agy" }), lead], ...supervised("") });
    const bareTask = task("p-bare", { part_of: "p", agents: [link("b1", { machine_id: "unknown" })] });
    const claudeSession = session("c1", "idle", {
      agent: "claude", cwd: "/home/u/code/persona", model: "claude-sonnet-5-6", effort: "max",
      background_working: true, background_tasks_count: 1, activity: "Running bash",
    });
    const agySession = session("a1", "working", {
      agent: "agy", cwd: "/home/u/code/persona", model: "Gemini Neon (XHigh)", effort: "xhigh",
      activity: "在调用 a2a_send",
    });
    const bareSession = session("b1", "working", {
      machine_id: "unknown", cwd: "", model: undefined, effort: undefined, activity: "在调用 tool",
    });
    await open([goal, claudeTask, agyTask, bareTask], [claudeSession, agySession, bareSession, session("lead", "idle")]);
    const words = (id: string) => row(id)!.parentElement!.querySelector(".ck-words")!.textContent;
    expect(words("p-claude")).toBe(`persona · Sonnet 5.6 · ${t("lib-session-actions.effort_max")}`);
    expect(words("p-agy")).toBe(`persona · Gemini Neon · ${t("chat-modelpill.effort_xhigh_short")}`);
    expect(words("p-bare")).toBe(stateName("working"));
    expect(words("p-bare")).not.toContain("tool");
    // changing or clearing activity never replaces folder · model · effort
    await act(async () => { upsertSession({ ...agySession, updated_at: new Date(Date.now() + 1).toISOString(), activity: "在调用 bash" }); });
    await settle();
    expect(words("p-agy")).toBe(`persona · Gemini Neon · ${t("chat-modelpill.effort_xhigh_short")}`);
  });

  it("shows folder · model · effort instead of session activity on a released Agent still running in a goal, even when mission and lookup snapshots carry different activities", async () => {
    const handed = task("handed", { part_of: "p", agents: [link("old", { released_at: ago(2) }), link("work")] });
    const oldSession = session("old", "working", { cwd: "/home/u/code/persona", model: "claude-sonnet-5-6", effort: "high", activity: "在调用 a2a_send" });
    await open([goal, handed], [oldSession, session("work", "working")]);
    const agentLine = () => q('[data-task-parts] [data-agent-row="mac/old"]')!;
    expect(agentLine().querySelector(".ck-words")!.textContent).toBe(`persona · Sonnet 5.6 · ${t("lib-session-actions.effort_high")}`);
    expect(agentLine().textContent).not.toContain("a2a_send");
    // let go of a part that is still open: nothing says that its task closed
    expect(agentLine().querySelector("[data-after-close]")).toBeNull();

    // mission row built from an earlier activity snapshot, while lookup already holds a newer activity
    const earlier = { ...oldSession, activity: "在调用 a2a_send" };
    const newer = { ...oldSession, updated_at: new Date(Date.now() + 1).toISOString(), activity: "在调用 read_file" };
    const [rowFromMission] = missionOf({
      loaded: true,
      todos: [goal, handed],
      needsYou: { actions: [], entries: { needsYou: [], agents: [earlier] } },
      lookup: makeSessionLookup([earlier, session("work", "working")]),
      interactions: [],
      now: Date.now(),
    }).tasks.get("p")!.group!.agents;
    expect(rowFromMission.line).toBe("");
    load([goal, handed], [newer, session("work", "working")]);
    await act(async () => root.render(<MissionProvider><TreeRewokenAgentRow {...rowFromMission.session!} name={rowFromMission.title} afterClose={rowFromMission.afterClose} /></MissionProvider>));
    await settle();
    const standalone = q('[data-agent-row="mac/old"]')!;
    expect(standalone.querySelector(".ck-words")!.textContent).toBe(`persona · Sonnet 5.6 · ${t("lib-session-actions.effort_high")}`);
    expect(standalone.textContent).not.toContain("a2a_send");
    expect(standalone.textContent).not.toContain("read_file");
  });

  it("a part's row opens the part, and the line under it goes to its Agent (with zero duplicate right supervisor icon)", async () => {
    await open([goal, busy], sessions);
    expect(host.querySelector('[data-side="checks"]')).toBeNull();
    await click(q("[data-baton]"));
    expect([location.pathname, column().task]).toEqual(["/s/mac/work", null]);
    await click(row("busy"));
    expect(column().task).toEqual({ id: "busy", title: "Task busy" });
  });

  it("shows recursive collaborating sub-agents in P1 goals: those at work, and behind the part's dots those that wait and are through", async () => {
    const withCollabs = task("collab-part", {
      part_of: "p",
      agents: [
        link("work"),
        link("live-h", { source: "spawned", via: "mac/work", title: "verify: telemetry", linked_at: ago(20) }),
        link("wait-h", { source: "spawned", via: "mac/work", title: "probe: self-wake", linked_at: ago(30) }),
        link("done-h", { source: "spawned", via: "mac/work", title: "old: baseline", linked_at: ago(40), released_at: ago(5) }),
      ],
    });
    const collabSessions = [
      session("work", "working", { cwd: "/code/persona", model: "claude-sonnet-5-6", effort: "max", activity: "Calling bash" }),
      session("live-h", "working", { title: "verify: telemetry", cwd: "/code/persona", model: "gpt-5.4", effort: "high", activity: "Reading file" }),
      session("wait-h", "idle", { title: "probe: self-wake", cwd: "/code/probe", model: "Gemini Neon (XHigh)", effort: "xhigh" }),
      session("lead", "idle"),
    ];
    await open([goal, withCollabs], collabSessions);
    // Running collab is visible straight out on top with static folder·model·effort (never session.activity)
    const liveRow = q<HTMLElement>('[data-agent-row="mac/live-h"]')!;
    expect(liveRow).not.toBeNull();
    expect(liveRow.textContent).toContain("verify: telemetry");
    expect(liveRow.textContent).not.toContain("Reading file");
    // The waiting and the finished one start behind one dot each and open together, where they hang
    expect([q('[data-agent-row="mac/wait-h"]'), q('[data-agent-row="mac/done-h"]'), drawn(dots("x:collab-part"))]).toEqual([null, null, ["done", "agent"]]);
    await click(dots("x:collab-part"));
    expect(q('[data-agent-row="mac/wait-h"]')!.textContent).toContain("probe: self-wake");
    expect(q('[data-agent-row="mac/done-h"]')!.textContent).toContain("old: baseline");
    expect([...host.querySelectorAll<HTMLElement>('[data-up="collab-part"] [data-agent-row]')].map((el) => el.dataset.agentRow)).toEqual(["mac/live-h", "mac/wait-h", "mac/done-h"]);
  });

  it("an Agent that goes on after its part was closed stands among those at work, whenever that is known", async () => {
    const motion = { ...past, id: "motion", title: "Task motion", agents: [link("early")] } as Todo;
    await open([goal, motion, busy, next], sessions);
    await click(dots("x:root:p"));
    expect(parts()).toEqual(["busy", "next"]);
    await act(async () => { upsertSession(session("early", "working", { updated_at: new Date(Date.now() + 1).toISOString(), activity: "Last words" })); });
    await settle();
    expect(parts()).toEqual(["busy", "mac/early", "next"]);
  });

  it("says on a helper that waits for another Agent whose answer it waits for, and keeps what it runs on in its tip", async () => {
    const part = task("collab-part", { part_of: "p", agents: [link("work"), link("helper", { source: "spawned", via: "mac/work", title: "probe" })] });
    const helper = session("helper", "idle", { title: "probe", cwd: "/code/probe", wait: { kind: "agent", who: "Codex" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: "other" } } });
    await open([goal, part], [session("work", "working"), helper, session("other", "working", { title: "Build the seam" }), session("lead", "idle")]);
    await click(dots("x:collab-part"));
    const row = q<HTMLButtonElement>('[data-agent-row="mac/helper"]')!;
    expect([row.querySelector("[data-agent-step]")!.textContent, row.title.includes("probe")]).toEqual([`${t("cockpit.wait_row")}Build the seam`, true]);
  });

  it("draws a part with one Agent as one node with one light and no branch of its own, what it runs on under its name", async () => {
    await open([goal, busy], sessions);
    const node = row("busy")!.closest<HTMLElement>(".ut-node")!;
    expect([node.querySelectorAll("[data-spinner]").length, row("busy")!.querySelectorAll("[data-spinner]").length]).toEqual([1, 1]);
    expect(node.querySelector(".ut-node-meta [data-agent-mark]")).not.toBeNull();
    expect(node.closest(".ut-u")!.querySelector(".ut-child-stem")).toBeNull();
    expect(host.querySelector('[data-task-parts] [data-up="busy"]')).toBeNull();
  });

  it("branches only to what a part owns, and leaves its mark still while only a helper is at work", async () => {
    const helped = task("helped", { part_of: "p", agents: [link("lone"), link("helper", { source: "spawned", via: "mac/lone", title: "verify: telemetry" })] });
    await open([goal, helped], [session("lone", "idle"), session("helper", "working", { title: "verify: telemetry" }), session("lead", "idle")]);
    expect([mark(row("helped")), row("helped")!.querySelector("[data-spinner]")]).toEqual(["live", null]);
    expect(turning()).toEqual(["heading", "mac/helper"]);
    expect(row("helped")!.closest(".ut-u")!.querySelector(".ut-child-stem")).not.toBeNull();
    expect(q('[data-agent-row="mac/helper"]')!.closest(".ut-u")!.getAttribute("data-d")).toBe("2");
  });

  it("draws an Agent woken after its part closed as a node like the others, with what it runs on and that it goes on after close", async () => {
    const closed = { ...past, id: "closed", title: "Task closed", agents: [link("early", { released_at: at })] } as Todo;
    await open([goal, closed, busy], [...sessions.filter((s) => s.session_id !== "early"), session("early", "working", { title: "Audit watch", cwd: "/home/u/code/persona", model: "claude-sonnet-5-6", effort: "max", activity: "在调用 a2a_send" })]);
    const woken = q('[data-task-parts] [data-agent-row="mac/early"]')!;
    const node = woken.closest<HTMLElement>(".ut-node")!;
    expect([node.hasAttribute("data-two-line"), host.querySelector("[data-task-parts] .ck-row")]).toEqual([true, null]);
    expect(woken.querySelector("[data-flip-title]")!.textContent).toBe("Audit watch");
    expect([woken.querySelector(".ck-words")!.textContent, woken.querySelector("[data-after-close]")!.textContent]).toEqual([`persona · Sonnet 5.6 · ${t("lib-session-actions.effort_max")}`, ` · ${t("cockpit.agent_after_close")}`]);
    expect([woken.querySelector("[data-agent-mark]") !== null, woken.textContent!.includes("a2a_send"), woken.title.split("\n").includes(t("cockpit.agent_goes_on"))]).toEqual([true, false, true]);
    expect(node.querySelectorAll("[data-spinner]")).toHaveLength(1);
    await click(woken);
    expect(location.pathname).toBe("/s/mac/early");
    await draw("p", "early");
    const selected = q('[data-task-parts] [data-agent-row="mac/early"][aria-current="true"]')!;
    expect(selected.querySelector("[data-spinner].busy-motion")).not.toBeNull();
  });

  it("a part that finishes meanwhile goes to the others that are over, and once all are they are simply there", async () => {
    await open([goal, past, busy], sessions);
    const later = new Date(Date.now() + 1).toISOString();
    await act(async () => { putTodo({ ...busy, updated_at: later, done_at: later, agents: [], view: todoView("completed") }); });
    await settle();
    expect([parts(), q("[data-rail-more]"), [...host.querySelectorAll<HTMLElement>("[data-task-over] [data-rail-task]")].map((el) => el.dataset.railTask).sort()]).toEqual([[], null, ["busy", "past"]]);
  });

  it("a part that waits for others says the first of them on its second line, which leads there, and all of them under its name on its page", async () => {
    const after = task("after", { part_of: "p", title: "③ Release", agents: [link("next")], view: todoView("parked", { reason: "queued", next_actor: "system", waiting_on: [{ id: "far", title: "Rollout", parent: "Another goal" }, { id: "busy", title: "① Build" }] }) });
    await open([goal, busy, after], [...sessions, session("next", "idle")]);
    await click(dots("x:root:p"));
    // nothing beside its name; under it the worse of the two, the one at work, by its whole name, and how many more
    const line = () => row("after")!.parentElement!.querySelector<HTMLElement>("[data-wait-row]")!;
    expect([end("after"), line().textContent, mark(line())]).toEqual(["", `${t("cockpit.wait_row")}Task busy+1`, "live"]);
    // it leads to what is waited for, never to whoever waits
    await click(line());
    expect([column().task?.id, location.pathname]).toEqual(["busy", "/"]);
    await draw("after");
    const blockers = () => [...host.querySelectorAll<HTMLElement>("[data-blocker]")].map((el) => [el.dataset.blocker, el.querySelector("[data-blocker-title]")!.textContent]);
    expect(blockers()).toEqual([["task:busy", "Task busy"], ["task:far", "Rollout"]]);
    expect([q("[data-blocker='task:far']")!.textContent!.includes(t("cockpit.wait_in", { title: "Another goal" })), q("[data-task-end]")]).toEqual([true, null]);
    // under the name, over the tree and the details
    expect(heading().compareDocumentPosition(q("[data-wait-chain]")!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(q("[data-wait-chain]")!.compareDocumentPosition(q("[data-supervisor]")!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await click(q('[data-blocker="task:far"]'));
    expect(column().task).toMatchObject({ id: "far", title: "Rollout" });
  });

  it("a prerequisite that ended without being done holds its part for good: it says so where the part failed, and still leads there", async () => {
    const gone = task("gone", { part_of: "p", title: "Old relay", done_at: at, cancelled_at: at, done_by: "cancelled", view: todoView("canceled") });
    const held = task("held", { part_of: "p", title: "Switch over", launch_state: "waiting_prerequisites", view: todoView("rest", { waiting_on: [{ id: "gone", title: "Old relay", ended: true }] }) });
    await open([goal, gone, held, busy], sessions);
    const line = () => row("held")!.parentElement!.querySelector<HTMLElement>("[data-wait-row]")!;
    expect([mark(row("held")), mark(line()), line().querySelector(".ck-words")!.className.includes("line-through")]).toEqual(["failed", "failed", true]);
    await draw("held");
    const blocker = q<HTMLButtonElement>('[data-blocker="task:gone"]')!;
    expect([blocker.querySelector("[data-blocker-end]")!.textContent, blocker.querySelector("[data-blocker-context]")!.textContent]).toEqual([t("lib-todos.review_cancelled"), t("cockpit.wait_ended")]);
    await click(blocker);
    expect(column().task).toMatchObject({ id: "gone" });
  });

  it("a touch shows the same line, which takes no press of its own there", async () => {
    const after = task("after", { part_of: "p", launch_state: "queued", view: todoView("rest", { reason: "queued", waiting_on: [{ id: "busy", title: "Task busy" }] }) });
    await open([goal, busy, after], sessions);
    await click(dots("x:root:p"));
    const line = row("after")!.parentElement!.querySelector<HTMLElement>("[data-wait-row]")!;
    // the stylesheet takes it out of the finger's way (unified-tree.css), and it is no part of the row's own button
    expect([line.closest("button") === line, line.classList.contains("ut-node-meta"), row("after")!.contains(line)]).toEqual([true, true, false]);
  });

  it("a wait of its own is said once, where a part has it on that part", async () => {
    const gate = { label: "Approval", actor: "Release desk" }, since = ago(10);
    const parked = { ...goal, view: todoView("parked", { since, gate, steps: { done: 0, total: 1 } }) };
    await open([parked, { ...next, launch_state: undefined, view: todoView("parked", { since, gate }) } as Todo], []);
    expect(row("next")!.parentElement!.querySelector(".ck-words")!.textContent).toContain("Release desk");
    expect(q("[data-task-evidence]")).toBeNull();
    await open([parked, past], []);
    expect(q("[data-task-evidence]")!.textContent).toContain("Release desk");
  });

  it("says under its title who checks its open parts and the exception on the affected branch", async () => {
    const supervisorIsTheAgent = { ...goal, agents: [lead] } as Todo;
    const page = task("page", { part_of: "p", title: "Page", agents: [link("work")], supervision: { supervisor: "mac/lead", state: "ready_for_main_closeout", round: 0, done_when: ["x"], reviews: [{ at: ago(3), verdict: "ready_for_main_closeout" }] } });
    const kept = task("kept", { part_of: "p", supervision: { supervisor: "main", state: "", round: 0, done_when: ["y"] } });
    await open([supervisorIsTheAgent, page, busy, kept], sessions);
    expect(checks()!.dataset.supervisor).toBe("mac/lead");
    expect(q("[data-verdict-meta]")!.textContent).toBe(t("todos.verdict_parts", { count: 2 }));
    expect(q(".ut-exception")!.textContent).toBe(t("todos.branch_supervisor", { name: "Persona" }));
    expect(checks()!.textContent).not.toContain(page.title);
    await open([goal, page, kept], sessions);
    expect([checks()!.dataset.supervisor, q("[data-verdict-meta]")!.textContent]).toEqual(["mac/lead", t("todos.verdict_parts", { count: 1 })]);
    await open([goal, next], sessions);
    expect(checks()!.dataset.supervisor).toBe("mac/lead");
  });
});

describe("a reminder", () => {
  const memo = (patch: Partial<Todo> = {}): Todo => ({ id: "memo", title: "Collect the parcel", created_at: at, updated_at: at, remind_at: new Date(Date.now() + 86_400_000).toISOString(),
    view: todoView("rest", { next_actor: "owner", action_policy_version: 1, attention: { state: "actionable", reason: "unassigned", revision: at, primary_action_id: "complete" }, actions: [{ id: "complete", kind: "complete_plain_todo", requires_confirm: true }] }), ...patch });
  const completes = () => [...host.querySelectorAll("button")].filter((b) => b.textContent === t("assistant-tasks.personal_complete"));

  it.each<[string, Partial<Todo>]>([["not due", {}], ["due", { remind_at: ago(1) }]])("%s offers Complete once, at the top, without quick actions", async (_, patch) => {
    await open([memo(patch)]);
    expect(completes()).toHaveLength(1);
    expect(completes()[0].closest("[data-task-evidence]")).not.toBeNull();
    expect(host.textContent).toContain(t("cockpit.reminder_defer"));
    expect(q("[data-testid=todo-section-actions]")).toBeNull();
    expect(q("[data-testid=todo-add-note]")).toBeNull();
  });

  it("with parts is a task: has no reminder actions or quick actions", async () => {
    await open([memo(), task("part", { part_of: "memo" })]);
    expect(parts()).toEqual(["part"]);
    expect(completes()).toEqual([]);
    expect(q("[data-testid=todo-section-actions]")).toBeNull();
    expect(host.textContent).not.toContain(t("cockpit.reminder_defer"));
  });

  it("is completed against the version shown", async () => {
    const sent: unknown[] = [];
    vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method !== "PATCH") return Response.json({});
      sent.push(JSON.parse(String(init.body)));
      return Response.json({ todo: { ...memo({ done_at: at }), view: undefined } });
    }));
    await open([memo()]);
    await click(completes()[0]);
    expect([sent, completes(), q("[data-testid=todo-section-actions]")]).toEqual([[{ done: true, expected_updated_at: at }], [], null]);
  });
});

describe("a task the list does not have", () => {
  const gone = () => host.textContent!.includes(t("assistant-taskpanel.gone"));

  it("is called gone only once the list can tell, and the list can be read again when it could not be", async () => {
    load([], []);
    await draw("nope");
    expect(gone()).toBe(true);
    Object.assign(getState(), { todosLoaded: false });
    await draw("later");
    expect(gone()).toBe(false);
    Object.assign(getState(), { todosLoaded: true, todosError: "hub down" });
    await draw("unread");
    expect([gone(), host.textContent!.includes("hub down")]).toEqual([false, true]);
    await click([...host.querySelectorAll("button")].find((b) => b.textContent === t("app.retry")));
    expect(vi.mocked(fetch).mock.calls.some(([url]) => new URL(String(url), "http://x").pathname.endsWith("/todos"))).toBe(true);
  });

  it("names the assistant that is offline instead, and says it once that is back", async () => {
    const roster = (online: boolean) => ({ default: "assistant", managers: [{ id: "assistant", name: "Assistant", online: true }, { id: "m-home", name: "Home", online, last_seen: at }] });
    load([], []);
    setRoster(roster(false));
    act(() => chooseManager("m-home"));
    await draw("nope");
    expect([gone(), host.textContent!.includes(t("settings-managers.offline_page_title", { name: "Home" }))]).toEqual([false, true]);
    await act(async () => setRoster(roster(true)));
    expect(gone()).toBe(true);
  });

  it("but another names it: it is read the way details are, once, however often other Agents move meanwhile", async () => {
    const reads: { aborted: boolean }[] = [];
    let answer!: (response: Response) => void;
    vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => {
      if (!url.endsWith("/todos/older")) return Promise.resolve(Response.json({}));
      const read = { aborted: false };
      reads.push(read);
      init?.signal?.addEventListener("abort", () => { read.aborted = true; });
      return new Promise<Response>((done) => { answer = done; });
    }));
    load([], [session("other", "working")]);
    await draw("older", undefined, "An older task");
    for (let i = 1; i <= 20; i++) await act(async () => { upsertSession(session("other", "working", { updated_at: new Date(Date.now() + i).toISOString() })); });
    expect(reads).toEqual([{ aborted: false }]);
    await act(async () => answer(Response.json({ todo: task("older", { title: "An older task", notes: "What was agreed" }) })));
    await settle();
    expect(heading().textContent).toContain("An older task");
    expect(q("[data-testid=todo-detail-pending]")).toBeNull();
  });

  it("under todos_recent_v1 fetches an unlisted older task by id and marks 404 as gone", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url.endsWith("/todos/old-done")) {
        return Response.json({ todo: task("old-done", { title: "Archived milestone", done_at: at, view: todoView("completed") }) });
      }
      if (url.endsWith("/todos/really-gone")) {
        return new Response(JSON.stringify({ error: "not found", code: "todo_not_found" }), { status: 404, headers: { "Content-Type": "application/json" } });
      }
      return Response.json({});
    }));
    load([], []);
    Object.assign(getState(), { features: ["todos_recent_v1"] });
    await draw("old-done");
    await settle();
    expect(heading().textContent).toContain("Archived milestone");
    await draw("really-gone");
    await settle();
    expect(gone()).toBe(true);
    Object.assign(getState(), { features: [] });
  });
});
