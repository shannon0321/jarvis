// @vitest-environment jsdom
// The mission rail over the real store: what became of a piece of work moves its line and nothing else, and it asks nothing
// itself (DecisionDock.test.tsx has the questions). The hub is faked; the data made up.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { resetCachedDecisions } from "../../lib/decisions";
import { column } from "../../lib/entry";
import { setLit, useLit } from "../../lib/lit";
import { getState, putTodo, refresh, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { TaskDetails } from "../../test-support/task-details";
import { ChatTasks } from "../people/ChatTasks";
import { MissionProvider } from "./mission-context";
import { MissionRail } from "./MissionRail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("the rail beside the main conversation", () => {
  const at = "2026-11-10T08:00:00Z";
  const revision = "2026-11-10T08:00:01.123456Z";
  const personal: Todo = {
    id: "errand", title: "Pick up the parcel", manager: "example", created_at: at, updated_at: revision, remind_at: at, agents: [],
    view: {
      phase: "todo", section: "todo", reason: "rest", rank: 0, next_actor: "owner", action_policy_version: 1,
      attention: { reason: "unassigned", state: "actionable", revision, primary_action_id: "complete" },
      actions: [{ id: "complete", kind: "complete_plain_todo", requires_confirm: true }],
    },
  };
  const view = { phase: "working", section: "working", reason: "agent_running", rank: 0, since: at, next_actor: "system", action_policy_version: 1 } as Todo["view"];
  const task = (id: string, patch: Partial<Todo> = {}) => ({ ...personal, id, title: id, remind_at: undefined, origin: "main", agents: [], view, ...patch }) as Todo;
  /** A task that waits for the owner: a question stands on it (lib/owner-actions.ts). */
  const asking = (id: string) => task(id, { ask: { verdict: "Which one?", question: "Which one?", asked_at: at, questions: [{ question: "Which one?", options: [{ label: "This" }, { label: "That" }] }] },
    view: { phase: "needs_you", section: "needs_you", reason: "owner_decides", rank: 0, since: at, next_actor: "owner", action_policy_version: 1,
      attention: { reason: "expired_question", state: "actionable", revision, primary_action_id: "answer" }, asks: [{ id: "a1", home: "todo", round: at, kind: "question" }],
      actions: [{ id: "answer", ask_id: "a1", kind: "answer_question", round: at, form_ref: "ask.questions" }] } } as unknown as Partial<Todo>);
  let host: HTMLDivElement;
  let root: Root;
  let todos: Todo[];
  let answer: () => Response;
  const button = (scope: Element, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent === text)!;
  const click = (button: HTMLButtonElement) => act(async () => button.click());
  const zone = (id: string) => host.querySelector<HTMLElement>(`[data-rail-zone="${id}"]`);
  const listed = (id: string) => [...zone(id)!.querySelectorAll<HTMLElement>("[data-rail-task]")].map((row) => row.dataset.railTask!);
  const folds = (id: string) => [...zone(id)!.querySelectorAll<HTMLElement>("[data-rail-more]")].map((line) => line.textContent);

  beforeEach(() => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    resetCachedDecisions();
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const path = new URL(url, location.href).pathname;
      if (init?.method && init.method !== "GET") return answer();
      return Response.json(path.endsWith("/todos") ? { todos } : path.endsWith("/assistant") ? { main: "main", conversations: [] } : path.endsWith("/decisions") ? { decisions: [] } : {});
    });
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    history.replaceState(null, "", "/");
    setLit(null);
    reset();
    for (const name of getCockpit().whole) setWhole(name, false);
    vi.unstubAllGlobals();
  });

  async function openRail() {
    await refresh();
    await act(async () => root.render(<MissionProvider><MissionRail /></MissionProvider>));
    await act(async () => vi.dynamicImportSettled());
  }

  it("shares a completion receipt with Room Tasks and shows only a newer result again", async () => {
    localStorage.clear();
    const done = new Date().toISOString().replace("Z", "001Z");
    const result = task("parcel", { updated_at: done, done_at: done, room_id: "chat", view: todoView("closed_unseen") });
    todos = [{ ...result, delivery: { state: "merged", at: done } }];
    await refresh();
    getState().features = ["todo_seen"];
    const saves = vi.fn(() => Response.json({ todo: result }));
    answer = saves;
    await act(async () => root.render(<MissionProvider><MissionRail /><ChatTasks room="chat" /><TaskDetails /></MissionProvider>));
    const dots = () => host.querySelectorAll('[data-rail-task="parcel"] span[data-state="unread"][data-shape="dot"]:empty');
    expect(dots()).toHaveLength(2);
    expect(host.querySelector('[data-rail-task] [data-icon="check"]')).toBeNull();
    await click(zone("done")!.querySelector<HTMLButtonElement>("[data-rail-task]")!);
    expect(dots()).toHaveLength(0);
    // The server's Got it action also settles Ship or Leave. Opening the detail is neither.
    expect(saves).not.toHaveBeenCalled();
    expect(getState().todos[0].seen_at).toBeUndefined();
    await act(async () => root.render(null));
    await openRail();
    expect(listed("done")).toEqual(["parcel"]);
    expect(dots()).toHaveLength(0);
    const later = done.replace("001Z", "002Z");
    await act(async () => putTodo({ ...todos[0], updated_at: later }));
    expect(dots()).toHaveLength(1);
    await act(async () => putTodo({ ...todos[0], done_at: later, updated_at: later }));
    expect(dots()).toHaveLength(1);
  });

  it("never folds away a task that waits for the owner, also while one that just finished stands over it", async () => {
    const owned = Array.from({ length: 8 }, (_, i) => asking(`ask${i}`));
    const running = Array.from({ length: 4 }, (_, i) => task(`run${i}`));
    todos = [...running, ...owned];
    await openRail();
    const sees = () => owned.every(({ id }) => listed("active").includes(id));
    expect([sees(), listed("active").length, zone("active")!.querySelector("h2")!.textContent, folds("active")])
      .toEqual([true, 8, `${t("cockpit.zone_active")}12`, [t("cockpit.more_running", { count: 4 })]]);
    // what finishes stands at the head of the zone for a moment, and pushes none of them under the fold
    const done = new Date().toISOString();
    await act(async () => putTodo({ ...running[0], updated_at: done, done_at: done, view: undefined }));
    expect([listed("active")[0], sees(), listed("active").length]).toEqual(["run0", true, 9]);
  });

  it("shows every reminder that is due, which asks, and folds the rest", async () => {
    const reminder = (id: string, remind_at: string) => ({ ...personal, id, title: id, remind_at });
    todos = [...[0, 1, 2].map((i) => reminder(`due${i}`, at)), ...[0, 1].map((i) => reminder(`later${i}`, "2099-01-01T00:00:00Z"))];
    await openRail();
    expect([listed("reminders"), folds("reminders")]).toEqual([["due0", "due1", "due2"], [t("cockpit.more_running", { count: 2 })]]);
  });

  it("keeps the date in the reminder button and lets the title shrink beside both actions", async () => {
    const style = document.head.appendChild(document.createElement("style"));
    onTestFinished(() => style.remove());
    style.textContent = readFileSync(join(__dirname, "cockpit.css"), "utf8");
    todos = [{ ...personal, title: "Collect the parcel from the station ".repeat(4) }];
    await openRail();
    const row = zone("reminders")!.querySelector("li")!;
    const [task, actions] = row.children;
    expect(task.querySelector<HTMLTimeElement>("[data-rail-task] time")?.dateTime).toBe(at);
    expect(getComputedStyle(row).display).toBe("flex");
    expect(parseFloat(getComputedStyle(task).minWidth)).toBe(0);
    expect(getComputedStyle(task.querySelector("[data-flip-title]")!).textOverflow).toBe("ellipsis");
    await act(async () => putTodo({ ...todos[0], title: "Plan 123 骨直令返".repeat(8) }));
    const title = task.querySelector<HTMLElement>("[data-flip-title]")!;
    expect(title.lang).toBe("zh-Hans");
    expect(getComputedStyle(title).textOverflow).toBe("ellipsis");
    await act(async () => putTodo(todos[0]));
    expect(title.lang).toBe("");
    expect(getComputedStyle(actions).position).not.toBe("absolute");
    expect(getComputedStyle(actions).flexShrink).toBe("0");
    expect([...actions.querySelectorAll("button")].map((b) => b.textContent))
      .toEqual([t("assistant-tasks.personal_complete"), t("cockpit.reminder_defer")]);
  });

  it("unfolds a long list ten rows at a time, and folds it back in one press from any depth", async () => {
    const done = new Date().toISOString();
    todos = Array.from({ length: 25 }, (_, i) => task(`done${i}`, { done_at: done, view: undefined }));
    await openRail();
    const more = (count: number) => t("cockpit.more_running", { count }), less = t("cockpit.show_less");
    const line = () => zone("done")!.querySelector<HTMLButtonElement>('[data-rail-more="done"]')!;
    const state = () => [listed("done").length, folds("done")];
    expect(state()).toEqual([3, [more(22)]]);
    const first = line();
    first.focus();
    await click(first);
    expect(state()).toEqual([13, [more(12), less]]);
    await click(first);
    expect(state()).toEqual([23, [more(2), less]]);
    await click(first);
    expect(state()).toEqual([25, [less]]);
    // one line all the way down, so the keyboard stays on it
    expect([line() === first, document.activeElement === first, first.getAttribute("aria-expanded")]).toEqual([true, true, "true"]);
    await click(first);
    expect(state()).toEqual([3, [more(22)]]);
    // part of the way the whole fold is one press, and the keyboard goes to the line that is left
    await click(first);
    const back = zone("done")!.querySelector<HTMLButtonElement>('[data-rail-more="done:less"]')!;
    back.focus();
    await click(back);
    expect([state(), document.activeElement === line()]).toEqual([[3, [more(22)]], true]);
  });

  it("says in red at a goal's end how many of its parts failed", async () => {
    const goal = task("goal", { view: { ...view!, steps: { done: 0, total: 3, running: 1 } } });
    const part = (id: string, patch: Partial<Todo> = {}) => task(id, { part_of: "goal", ...patch });
    const stuck = part("stuck", { start_error: "no such folder", view: { ...view!, section: "waiting", phase: "waiting", reason: "rest" } as Todo["view"] });
    const end = () => zone("active")!.querySelector('[data-rail-task="goal"] .ck-end')!;
    const red = () => [...end().querySelectorAll(".text-red")].map((word) => word.textContent);
    todos = [goal, part("busy"), stuck];
    // a part counts as at work only while the hub is there to say so
    Object.assign(getState(), { conn: "online" });
    await openRail();
    const live = t("cockpit.parts_live", { count: 1 }), failed = t("cockpit.parts_failed", { count: 1 });
    expect([red(), end().textContent]).toEqual([[failed], `${live}·${failed}`]);
    // with no part failed it says nothing of it
    await act(async () => putTodo({ ...stuck, updated_at: new Date().toISOString(), start_error: undefined }));
    expect([red(), end().textContent]).toEqual([[], live]);
  });

  it("marks a goal's row with who checks its parts, the supervisor Agent on it or else Main", async () => {
    const lead ={ machine_id: "mac", session_id: "lead", linked_at: at, source: "leader" } as const;
    const goal = task("goal", { view: { ...view!, steps: { done: 0, total: 1, running: 1 } } });
    const part = task("part", { part_of: "goal", supervision: { supervisor: "mac/lead", state: "", round: 0, done_when: ["x"] } });
    const mark = async (todos_: Todo[]) => {
      todos = todos_;
      await openRail();
      return host.querySelector("[data-goal-checks]")?.getAttribute("data-goal-checks") ?? null;
    };
    expect(await mark([{ ...goal, agents: [lead] }, part])).toBe("mac/lead");
    expect(await mark([goal, { ...part, supervision: { ...part.supervision!, supervisor: "main" } }])).toBe("main");
    expect(await mark([goal, { ...part, supervision: undefined }])).toBeNull();
  });

  it("finishes a reminder straight into today's, never through what is in progress, and says no time it took", async () => {
    const memo = { ...personal, title: "Keep the receipt", created_at: "2026-11-07T08:00:00Z", remind_at: null, view: { ...personal.view!, attention: undefined } };
    const work = { ...personal, id: "work", title: "Ship it", remind_at: undefined, origin: "main", agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }],
      view: { phase: "working", section: "working", reason: "agent_running", rank: 0, since: at, next_actor: "system", action_policy_version: 1 } } as Todo;
    todos = [memo, work];
    const zone = (id: string) => host.querySelector(`[data-rail-zone="${id}"]`);
    const heading = (id: string) => zone(id)?.querySelector("h2")?.textContent;
    await openRail();
    const before = heading("active");
    expect(zone("reminders")?.textContent).toContain(memo.title);
    const done = new Date().toISOString();
    answer = () => Response.json({ todo: { ...memo, updated_at: done, done_at: done, view: undefined } });
    await click(button([...host.querySelectorAll("li")].find((li) => li.textContent?.includes(memo.title))!, t("assistant-tasks.personal_complete")));
    expect(getState().todos.find((todo) => todo.id === memo.id)?.done_at).toBe(done);
    expect([heading("active"), zone("active")?.textContent?.includes(memo.title)]).toEqual([before, false]);
    expect(zone("reminders")).toBeNull();
    expect(zone("done")).not.toBeNull();
    expect(host.textContent).not.toContain("用时");
  });

  it("renders a workerless prerequisite wait on Line 2 (direct to blocker), keeps external status plain, and routes BatonLine to the upstream Agent", async () => {
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
    const upstreamSession = { machine_id: "mac", session_id: "s-up", title: "扩展平台 S5.4 入站接缝实现", cwd: "/w", status: "working", state: "working", updated_at: ago(1), todo: { id: "step_s54" } as Session["todo"] } as Session;
    const waiterSession = {
      machine_id: "mac", session_id: "s-wait", title: "联调验收与报告汇总", cwd: "/w", status: "idle", state: "idle", updated_at: ago(12),
      wait: { kind: "agent", who: "扩展平台 S5.4 入站接缝实现", since: ago(12) },
      work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: "s-up", label: "扩展平台 S5.4 入站接缝实现" }, turn_at: ago(12) },
    } as Session;
    const goal = task("goal_w", { title: "发布扩展平台 Wave 2", view: todoView("agent_running", { steps: { done: 0, total: 1, running: 1 } }) });
    const crossDep = task("step_s54", { part_of: "goal_w", title: "① 实现 S5.4 入站接缝与钩子评估", agents: [{ machine_id: "mac", session_id: "s-up", linked_at: ago(25) }], view: todoView("agent_running") });
    const siblingDep = task("sib_a", { title: "前置服务升级", agents: [{ machine_id: "mac", session_id: "s-up", linked_at: ago(25) }], view: todoView("agent_running") });
    const workerlessCross = task("wait_cross", {
      title: "同步上线公告",
      view: todoView("parked", { reason: "queued", next_actor: "system", since: ago(20), waiting_on: [{ id: "step_s54", title: "① 实现 S5.4 入站接缝与钩子评估", parent: "发布扩展平台 Wave 2" }, { id: "sib_a", title: "前置服务升级" }], wait: { kind: "task", what: "① 实现 S5.4 入站接缝与钩子评估", more: 1, since: ago(20) } }),
    });
    const workerlessSibling = task("wait_sib", {
      title: "执行灰度切换",
      view: todoView("parked", { reason: "queued", next_actor: "system", since: ago(15), waiting_on: [{ id: "sib_a", title: "前置服务升级" }], wait: { kind: "task", what: "前置服务升级", since: ago(15) } }),
    });
    const agentWait = task("wait_agent", {
      title: "汇总联调验收报告",
      agents: [{ machine_id: "mac", session_id: "s-wait", linked_at: ago(30) }],
      view: todoView("someone_else", { since: ago(12), wait: { kind: "agent", who: "扩展平台 S5.4 入站接缝实现", since: ago(12) } }),
    });
    const releaseQueue = task("wait_release", {
      title: "合入发布车次 #105",
      view: todoView("parked", { since: ago(8), wait: { kind: "outside", what: "已过审待发版" } }),
    });
    const readOnlyAgent = task("wait_bot", {
      title: "等外部机器人回执",
      view: todoView("someone_else", { since: ago(5), wait: { kind: "agent", who: "Release bot" } }),
    });
    todos = [goal, crossDep, siblingDep, workerlessCross, workerlessSibling, agentWait, releaseQueue, readOnlyAgent];
    let lit: string[] = [];
    function Lit() { lit = [...useLit()?.ids ?? []]; return null; }
    await refresh();
    Object.assign(getState(), { conn: "online", machines: [{ id: "mac", name: "MacBook", online: true }], sessions: { mac: [upstreamSession, waiterSession] } });
    for (const id of ["active", "waiting"]) setWhole(id, true);
    await act(async () => root.render(<MissionProvider><Lit /><MissionRail /></MissionProvider>));
    await act(async () => vi.dynamicImportSettled());

    const rowOf = (id: string) => host.querySelector<HTMLElement>(`[data-rail-task="${id}"]`)!.closest<HTMLElement>(".ck-row")!;
    // 1. Workerless task with upstream blockers: Line 1 drops "等 ① 做完" (keeps elapsed time); Line 2 has Mark + full title + +1 + chevron
    const crossRow = rowOf("wait_cross");
    expect(crossRow.querySelector(".ck-end")!.textContent).toBe("20 分钟");
    const crossWait = crossRow.querySelector<HTMLButtonElement>("[data-wait-row]")!;
    expect([crossWait.tagName, crossWait.dataset.waitRow, crossWait.querySelector("[data-mark]")!.getAttribute("data-mark"), crossWait.querySelector(".ck-wait-title")!.textContent, crossWait.textContent]).toEqual([
      "BUTTON", "step_s54", "live", "① 实现 S5.4 入站接缝与钩子评估", `${t("cockpit.waits_for")}① 实现 S5.4 入站接缝与钩子评估+1`,
    ]);
    expect(crossWait.querySelector('[data-icon="chevronRight"]')).not.toBeNull();
    expect(crossWait.querySelector<HTMLElement>(".ck-wait-title")!.lang).toBe("zh-Hans");
    // Clicking cross-Goal prerequisite opens it directly; mouse hover lights its parent goal row in the list
    await act(async () => {
      const ev = new MouseEvent("pointerover", { bubbles: true });
      Object.defineProperty(ev, "pointerType", { value: "mouse" });
      crossWait.dispatchEvent(ev);
    });
    expect([lit, rowOf("goal_w").hasAttribute("data-lit")]).toEqual([["step_s54"], true]);
    await click(crossWait);
    expect(column().task).toMatchObject({ id: "step_s54", title: "① 实现 S5.4 入站接缝与钩子评估" });

    // 2. Same-list visible prerequisite locates & focuses in place without turning the column page
    const beforeTask = column().task;
    const sibWait = rowOf("wait_sib").querySelector<HTMLButtonElement>("[data-wait-row]")!;
    await click(sibWait);
    expect(column().task).toEqual(beforeTask);
    expect(document.activeElement).toBe(host.querySelector('[data-rail-task="sib_a"]'));
    expect(rowOf("sib_a").hasAttribute("data-located") || rowOf("sib_a").querySelector(".ck-locate-wash") !== null).toBe(true);

    // 3. Task with worker waiting on upstream Agent routes to upstream Agent (s-up), NOT waiting worker (s-wait), and lights on mouse hover
    const agentRow = rowOf("wait_agent");
    const agentWaitBtn = agentRow.querySelector<HTMLButtonElement>("[data-wait-row]")!;
    expect(agentWaitBtn.querySelector(".ck-wait-title")!.textContent).toBe("扩展平台 S5.4 入站接缝实现");
    await act(async () => {
      const ev = new MouseEvent("pointerover", { bubbles: true });
      Object.defineProperty(ev, "pointerType", { value: "mouse" });
      agentWaitBtn.dispatchEvent(ev);
    });
    expect(lit).toEqual(["step_s54"]);
    await click(agentWaitBtn);
    expect(location.pathname).toBe("/s/mac/s-up");

    // 4. External release-queue status renders verbatim without "等" prefix, with zero blocker dot and zero chevron
    const relRow = rowOf("wait_release");
    expect(relRow.querySelector("[data-wait-row]")).toBeNull();
    expect(relRow.querySelector(".ck-holder [data-mark]")).toBeNull();
    expect(relRow.querySelector('.ck-holder [data-icon="chevronRight"]')).toBeNull();
    expect(relRow.querySelector(".ck-words")!.textContent).toBe("已过审待发版");

    // 5. Read-only agent wait without session address renders as <div> without chevron
    const botWait = rowOf("wait_bot").querySelector<HTMLElement>("[data-wait-row]")!;
    expect([botWait.tagName, botWait.querySelector('[data-icon="chevronRight"]')]).toEqual(["DIV", null]);
  });
});
