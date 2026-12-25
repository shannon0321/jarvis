import { describe, expect, it } from "vitest";
import type { Session } from "./types";
import { DECISIONS_FIRST, shownDecisions, heldDelivery, isCancelled, isAutoDone, TODO_STATUS_INFO, todoLook, dockAgents, findTodoForSpace, interruption, isSpacesSupported, makeSessionLookup, mostUrgentAgent, responsibleOf, todoDueBy, todoStatus, type Todo } from "./todos";
import { cancellationReason } from "./todo-details";
import { todoView } from "../test-support/todo-view";

const mockSession = (mid: string, sid: string, state: Session["state"], patch: Partial<Session> = {}): Session => ({
  machine_id: mid,
  session_id: sid,
  title: sid,
  cwd: `/code/${sid}`,
  status: state ?? "idle",
  state,
  updated_at: "2026-11-02T10:00:00Z",
  ...patch,
});

describe("todoStatus reads the manager's view", () => {
  const at = "2026-11-02T10:00:00Z";
  const agents = [{ machine_id: "mac-1", session_id: "s1", linked_at: at }];
  const base: Todo = { id: "t1", title: "Task", created_at: at, updated_at: at, agents };
  const status = (reason: Parameters<typeof todoView>[0], patch: Partial<Todo> = {}) => todoStatus({ ...base, view: todoView(reason), ...patch });

  it("names each reason, whatever its Agents' sessions last said", () => {
    expect([status("agent_asks"), status("owner_decides"), status("awaits_reply")]).toEqual(["needs_you", "needs_you", "needs_you"]);
    // its own work goes on after the turn; a timer, or a command that only waits, brings it back
    expect([status("agent_running"), status("persona_working"), status("background"), status("timer"), status("command")]).toEqual(["working", "working", "working", "waiting", "waiting"]);
    expect([status("usage_limit"), status("finished_unseen"), status("parked"), status("rest")]).toEqual(["usage_limit", "unread", "follow_up", "follow_up"]);
  });

  it("is Interrupted only while the view files the cut run under Needs you; its supervisor works on any other", () => {
    expect(status("interrupted")).toBe("interrupted");
    expect(status("interrupted", { view: todoView("interrupted", { phase: "working", section: "working", next_actor: "supervisor" }) })).toBe("working");
  });

  it("is at work once every card it asked by was answered here, until the manager's next view (#4186)", () => {
    const asks = ["s1", "s2"].map((session_id) => ({ id: session_id, kind: "tool", home: "run", run: { machine_id: "mac-1", session_id } }));
    const asking = { ...base, view: todoView("agent_asks", { asks }) };
    const read = (...states: Session["state"][]) => todoStatus(asking, makeSessionLookup(states.map((state, i) => mockSession("mac-1", `s${i + 1}`, state))));
    expect([read("needs_you", "needs_you"), read("working", "needs_you"), read("working"), read("working", "working")])
      .toEqual(["needs_you", "needs_you", "needs_you", "working"]);
  });

  it("is Not started until an Agent is on it, and closed whatever the view last said", () => {
    expect(status("rest", { agents: [] })).toBe("not_started");
    expect(status("rest", { agents: [{ ...agents[0], released_at: at }] })).toBe("not_started");
    expect(status("rest", { agents: [], launch_state: "queued" })).toBe("not_started");
    expect(status("agent_asks", { done_at: at })).toBe("done");
  });

  it("knows only open and closed for a row without a view", () => {
    expect([todoStatus(base), todoStatus({ ...base, agents: [] }), todoStatus({ ...base, done_at: at })]).toEqual(["follow_up", "not_started", "done"]);
  });

  it("has one word for every wait, neutral: nothing is needed from the owner", () => {
    const waits = (on: string) => ({ ...base, view: todoView("someone_else", { line: { key: "run_waits", args: { on } } }) });
    for (const todo of [waits("agent"), waits("external"), { ...base, view: todoView("timer") }]) {
      expect(todoStatus(todo)).toBe("waiting");
      expect(todoLook(todo, "waiting")).toEqual({ label: "等待中", tone: "idle" });
    }
  });
});

describe("Agent 没开起来的任务 (#1077 / #1142)", () => {
  const failed: Todo = {
    id: "t9",
    title: "设置页按钮对齐",
    created_at: "2026-11-04T10:00:00Z",
    updated_at: "2026-11-04T10:00:05Z",
    done_at: "2026-11-04T10:00:05Z",
    start_error: "rpc: connection closed",
    origin: "c1",
    plan_id: "p1",
    agents: [],
  };

  it("hub 结束掉的失败任务是「没开起来」，不是已完成", () => {
    expect(todoStatus(failed)).toBe("failed");
    expect(TODO_STATUS_INFO.failed).toEqual({ label: "没开起来", tone: "red" });
    expect(todoLook(failed, "failed").label).toBe("没开起来");
    const done = { ...failed, id: "done", start_error: undefined };
    expect(todoStatus(done)).toBe("done");
  });
});

describe("截止时间（#1683）", () => {
  it("截止日期算到当天结束", () => {
    const day: Todo = { id: "d", title: "d", created_at: "", updated_at: "", due_date: "2026-11-12" };
    expect(todoDueBy(day)).toBe(new Date(2026, 10, 13).getTime() - 1000);
    expect(todoDueBy({ ...day, due_date: "soon" })).toBeUndefined();
  });
});

describe("最要紧的 Agent (mostUrgentAgent)", () => {
  it("选出最高优先级的 Agent", () => {
    const sIdle = mockSession("mac-1", "s1", "idle");
    const sNeeds = mockSession("mac-1", "s2", "needs_you", { last_text: "请选择测试框架" });
    const lookup = makeSessionLookup([sIdle, sNeeds]);

    const todo: Todo = {
      id: "t1",
      title: "待办",
      created_at: "",
      updated_at: "",
      agents: [
        { machine_id: "mac-1", session_id: "s1", linked_at: "" },
        { machine_id: "mac-1", session_id: "s2", linked_at: "" },
      ],
    };

    const best = mostUrgentAgent(todo, lookup);
    expect(best?.agent.session_id).toBe("s2");
    expect(best?.status).toBe("needs_you");
    expect(best?.session?.last_text).toBe("请选择测试框架");
  });
});

describe("space links across hub versions", () => {
  const todo: Todo = { id: "t1", title: "Task", created_at: "", updated_at: "" };

  it("only enables links after an explicit spaces array arrives (#874)", () => {
    expect(isSpacesSupported([])).toBe(false);
    expect(isSpacesSupported([todo])).toBe(false);
    expect(isSpacesSupported([{ ...todo, spaces: [] }])).toBe(true);
  });

  it("looks up only open links by both machine and space", () => {
    const linked = (space: string) => ({ ...todo, id: space, spaces: [{ machine_id: "mac-1", space, linked_at: "" }] });
    const done = { ...linked("weather"), id: "old", done_at: "2026-11-02T12:00:00Z" };
    const todos = [done, linked("weather"), linked("blog")];
    expect(findTodoForSpace(todos, "mac-1", "weather")?.id).toBe("weather");
    expect(findTodoForSpace(todos, "mac-1", "blog")?.id).toBe("blog");
    expect(findTodoForSpace(todos, "mac-1", "other")).toBeUndefined();
    expect(findTodoForSpace(todos, "server-1", "weather")).toBeUndefined();
    expect(findTodoForSpace([done], "mac-1", "weather")).toBeUndefined();
    expect(findTodoForSpace([], "mac-1", "weather")).toBeUndefined();
    expect(findTodoForSpace([], "", "")).toBeUndefined();
  });
});

describe("交付与等待处理的状态标签 (#5732)", () => {
  const base: Todo = { id: "t", title: "交付任务", created_at: "2026-11-04T06:00:00Z", updated_at: "2026-11-04T08:00:00Z" };

  it("pending_review 和未验收的 live 的短标签都是待验收，不显示未开始", () => {
    const view = todoView("finished_unseen");
    const pending = { ...base, view, supervision: { supervisor: "main", state: "pending_review" as const } };
    const live = { ...base, view, delivery: { state: "live" as const, at: "2026-11-04T08:00:00Z" } };
    for (const todo of [pending, { ...pending, kind: "concern" }, live]) {
      expect(todoLook(todo, "not_started").label).toBe("待验收");
    }
    // the manager never reads an open concern as finished by its delivery
    const concern = { ...live, kind: "concern", view: todoView("rest") };
    expect(todoLook(concern, "not_started").label).toBe("未开始");
  });

  it("等你拍板的用待处理标签，而不是普通的需要你；完成后不再显示", () => {
    const waiting = { ...base, view: todoView("owner_decides"), ask: { outcome: "decide" as const, verdict: "Choose", asked_at: base.updated_at } };
    expect(todoLook(waiting, todoStatus(waiting)).label).toBe("待处理");
    const done = { ...waiting, done_at: "2026-11-04T09:00:00Z", done_by: "user" as const };
    expect(todoLook(done, todoStatus(done)).label).toBe("已完成");
  });
});

describe("自动完成 (docs/assistant/todos.md「Automatic completion」)", () => {
  const base = { id: "t", title: "统一连接器 logo 尺寸", created_at: "2026-11-04T06:00:00Z", updated_at: "2026-11-04T08:00:00Z" };
  it("clears automatic completion on reopen or owner completion", () => {
    const todo = { ...base, done_at: "2026-11-04T08:00:00Z", done_by: "auto", done_reason: "已合并 PR 并部署了新版本" };
    expect(isAutoDone(todo)).toBe(true);
    expect(todoLook(todo, todoStatus(todo)).label).toBe("自动完成");
    const byUser = { ...base, done_at: "2026-11-04T08:00:00Z" };
    expect(isAutoDone(byUser)).toBe(false);
    expect(todoLook(byUser, "done").label).toBe("已完成");
    const reopened = { ...base, done_at: null, done_by: "auto", reopened_at: "2026-11-04T09:00:00Z" };
    expect(isAutoDone(reopened)).toBe(false);
    expect(todoLook(reopened, todoStatus(reopened)).label).toBe("未开始");
  });
});

describe("交付 (docs/assistant/todos.md「Delivery」)", () => {
  const base = { id: "t", title: "修登录", created_at: "2026-11-06T06:00:00Z", updated_at: "2026-11-06T08:00:00Z" };
  it("shows delivery gates for finished work awaiting rollout, open or closed since", () => {
    const todo = { ...base, delivery: { state: "pr", gate: "等用户批准合并", unblock: "user" } };
    expect(heldDelivery(todo)?.gate).toBe("等用户批准合并");
    expect(heldDelivery({ ...base, delivery: { state: "merged" } })?.state).toBe("merged");
    expect(heldDelivery({ ...base, delivery: { state: "live" } })).toBeNull();
    expect(heldDelivery({ ...base, delivery: { state: "none" } })).toBeNull();
    expect(heldDelivery({ ...base, done_at: "2026-11-06T09:00:00Z", delivery: { state: "pr" } })?.state).toBe("pr");
    expect(heldDelivery({ ...base, done_at: "2026-11-06T09:00:00Z", cancelled_at: "2026-11-06T09:00:00Z", delivery: { state: "pr" } })).toBeNull();
    expect(heldDelivery(base)).toBeNull();
  });
});

describe("主对话任务坞里的手动 Agent (dockAgents)", () => {
  const task = (id: string, agents: [string, string][], patch: Partial<Todo> = {}): Todo => ({
    id,
    title: id,
    created_at: "2026-11-04T08:00:00Z",
    updated_at: "2026-11-04T08:00:00Z",
    origin: "main",
    agents: agents.map(([machine_id, session_id]) => ({ machine_id, session_id, linked_at: "2026-11-04T08:00:00Z" })),
    ...patch,
  });

  it("只带在做和等你的，去掉 Persona 自己的对话", () => {
    const s = [
      mockSession("mac-1", "w", "working"),
      mockSession("mac-1", "n", "needs_you"),
      mockSession("mac-1", "u", "unread"),
      mockSession("mac-1", "i", "idle"),
      mockSession("mac-1", "o", "offline"),
      mockSession("mac-1", "p", "working", { assistant: true }),
    ];
    expect(dockAgents(s, []).map((x) => x.session.session_id)).toEqual(["n", "w"]);
  });

  it("任务挂着的 Agent 不重复出现（不管哪段对话开的），任务完成或放开后才算手动的", () => {
    const s = [mockSession("mac-1", "a", "working"), mockSession("mac-1", "b", "working"), mockSession("mac-1", "c", "working"), mockSession("mac-1", "d", "working")];
    const todos = [
      task("t1", [["mac-1", "a"]]),
      task("t2", [["mac-1", "b"]], { origin: "other" }),
      task("t3", [["mac-1", "c"]], { done_at: "2026-11-04T09:00:00Z" }),
      { ...task("t4", []), agents: [{ machine_id: "mac-1", session_id: "d", linked_at: "x", released_at: "y" }] },
    ];
    expect(dockAgents(s, todos).map((x) => x.session.session_id)).toEqual(["c", "d"]);
  });

  it("hub 标了待办的：手动建的待办照样算手动的，任务（含列表还没刷新到的）不算", () => {
    const s = [
      mockSession("mac-1", "m", "working", { todo: { id: "hand", title: "手动" } }),
      mockSession("mac-1", "t", "working", { todo: { id: "t1", title: "任务" } }),
      mockSession("mac-1", "x", "working", { todo: { id: "not-yet", title: "新任务" } }),
    ];
    const todos = [task("hand", [], { origin: undefined }), task("t1", [])];
    expect(dockAgents(s, todos).map((x) => x.session.session_id)).toEqual(["m"]);
  });

  it("等你的在前，同一状态按进入状态的时间新的在前", () => {
    const s = [
      mockSession("mac-1", "old", "working", { state_since: "2026-11-04T08:00:00Z" }),
      mockSession("mac-1", "new", "working", { state_since: "2026-11-04T09:00:00Z" }),
      mockSession("mac-1", "ask", "needs_you", { state_since: "2026-11-04T07:00:00Z" }),
    ];
    expect(dockAgents(s, []).map((x) => x.session.session_id)).toEqual(["ask", "new", "old"]);
  });
});

describe("模型服务出错中断的任务 (#1516)", () => {
  const cut = "API Error: Connection lost mid-response. The response above may be incomplete.";
  const todo: Todo = {
    id: "t1",
    title: "任务完成卡片摘要渲染 Markdown",
    created_at: "2026-11-02T10:00:00Z",
    updated_at: "2026-11-02T10:00:00Z",
    origin: "conv1",
    agents: [{ machine_id: "mac-1", session_id: "s1", linked_at: "2026-11-02T10:00:00Z" }],
  };

  it("等你优先于中断；中断排在待查看前面", () => {
    const two: Todo = { ...todo, agents: [...todo.agents!, { machine_id: "mac-1", session_id: "s2", linked_at: "" }] };
    const sCut = mockSession("mac-1", "s1", "unread", { turn_error: cut });
    expect(mostUrgentAgent(two, makeSessionLookup([sCut, mockSession("mac-1", "s2", "needs_you")]))?.agent.session_id).toBe("s2");
    expect(mostUrgentAgent(two, makeSessionLookup([sCut, mockSession("mac-1", "s2", "unread")]))?.agent.session_id).toBe("s1");
    expect(TODO_STATUS_INFO.interrupted).toEqual({ label: "中断了", tone: "red" });
  });

  it("说清为什么中断、继续有没有用", () => {
    expect(interruption(mockSession("mac-1", "s1", "unread", { turn_error: cut }))).toEqual({ reason: "连不上模型服务", canContinue: true });
    expect(interruption(mockSession("mac-1", "s1", "unread", { turn_error: "API Error: 401 authentication_error" }))).toEqual({
      reason: "登录过期了，要在电脑上重新 /login",
      canContinue: false,
    });
    expect(interruption(mockSession("mac-1", "s1", "unread", { last_text: "修好了" }))).toBeUndefined();
  });

  it("没有输出的一轮说 hub 的原话，不说模型请求失败 (#10187)", () => {
    for (const kind of ["no_output", "stopped"]) {
      const s = mockSession("mac-1", "s1", "unread", { turn_error: "随对话一起停下了，这一轮还没有任何输出", turn_error_kind: kind });
      expect(interruption(s)).toEqual({ reason: "随对话一起停下了，这一轮还没有任何输出", canContinue: true });
    }
  });
});

describe("取消是独立状态，不是完成 (#5732)", () => {
  const closed: Todo = { id: "cancelled", title: "Cancelled", created_at: "2026-11-02T10:00:00Z", updated_at: "2026-11-02T11:00:00Z", done_at: "2026-11-02T11:00:00Z", done_by: "review", done_reason: "Not needed" };
  it("reads the additive projection and the legacy supervision marker", () => {
    const current = { ...closed, cancelled_at: closed.done_at, cancelled_reason: "Superseded" };
    expect(isCancelled(current)).toBe(true);
    expect(cancellationReason(current)).toBe("Superseded");
    expect(todoLook(current, "done").label).toBe("已取消");
    const legacy = { ...closed, supervision: { supervisor: "main", state: "cancelled" as const } };
    expect(isCancelled(legacy)).toBe(true);
    expect(cancellationReason(legacy)).toBe("Not needed");
    expect(todoLook(legacy, "done").label).toBe("已取消");
    expect(isCancelled(closed)).toBe(false);
  });

  it("does not reuse the old cancelled verdict after reopening and explicit completion", () => {
    const cancelled = { ...closed, cancelled_at: closed.done_at };
    const reopened = { ...cancelled, done_at: null, done_by: "", cancelled_at: null, reopened_at: "2026-11-03T09:00:00Z" };
    for (const doneBy of ["", "auto"]) {
      const completed: Todo = { ...reopened, done_at: "2026-11-03T10:00:00Z", done_by: doneBy,
        supervision: { supervisor: "main", state: "cancelled" } };
      expect(isCancelled(completed)).toBe(false);
      expect(cancellationReason(completed)).toBe("");
      expect(todoLook(completed, "done").label).not.toBe("已取消");
    }
  });
});

describe("a to-do's decisions shown (#6447)", () => {
  const list = Array.from({ length: 12 }, (_, i) => `d${i + 1}`);

  it("expands the first five decisions to the full list and folds without mutating it", () => {
    expect(DECISIONS_FIRST).toBe(5);
    expect(shownDecisions(list, "first")).toEqual(["d1", "d2", "d3", "d4", "d5"]);
    expect(shownDecisions(list, "all")).toEqual(list);
    expect(shownDecisions(list, "folded")).toEqual([]);
    expect(list).toHaveLength(12);
  });

  it("shows a short list whole by default", () => {
    expect(shownDecisions(["a", "b"], "first")).toEqual(["a", "b"]);
    expect(shownDecisions([], "first")).toEqual([]);
  });
});

describe("responsible party (#12712)", () => {
  const base: Todo = {
    id: "t-resp",
    title: "External tracking",
    created_at: "2026-11-22T01:00:00Z",
    updated_at: "2026-11-22T01:00:00Z",
    agents: [],
  };

  it("normalizes valid responsible entries and ignores invalid or empty ones", () => {
    expect(responsibleOf(base)).toBeUndefined();
    expect(responsibleOf({ responsible: { kind: "session", name: "  ops-watch  ", machine_id: " box-1 ", session_id: " s-1 " } }))
      .toEqual({ kind: "session", name: "ops-watch", machine_id: "box-1", session_id: "s-1" });
    expect(responsibleOf({ responsible: { kind: "person", name: "Alex" } }))
      .toEqual({ kind: "person", name: "Alex" });
    expect(responsibleOf({ responsible: { kind: "person", name: "   " } })).toBeUndefined();
    expect(responsibleOf({ responsible: { kind: "agent" as "person", name: "bot" } })).toBeUndefined();
  });

  it("derives follow_up instead of not_started when responsible is set without active linked agents", () => {
    const withSession: Todo = { ...base, responsible: { kind: "session", name: "ops-watch" } };
    const withPerson: Todo = { ...base, responsible: { kind: "person", name: "Alex" } };
    expect(todoStatus(withSession)).toBe("follow_up");
    expect(todoStatus(withPerson)).toBe("follow_up");
    expect(todoStatus(base)).toBe("not_started");
  });
});
