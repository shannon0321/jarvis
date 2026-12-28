import { describe, expect, it } from "vitest";
import type { TaskReview } from "./supervision";
import { countedAgents, hasParts, isSupervisorAgent, memberAgents } from "./todo-members";
import { makeSessionLookup, mostUrgentAgent, type Todo, type TodoAgent } from "./todos";
import type { Interaction, Session } from "./types";
import { handedIn, rootOf, subtasksOf, supervisionRole, supervisorOf, turnTaking, workerSupervision } from "./todo-supervisor";

const at = (day: number, hour: number, minute = 0) => new Date(2026, 10, day, hour, minute).toISOString();

const agent = (sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "m1", session_id: sid, linked_at: at(28, 8), ...patch });
const todo = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, created_at: at(28, 8), updated_at: at(28, 8), ...patch });
const review = (time: string, verdict: TaskReview["verdict"], patch: Partial<TaskReview> = {}): TaskReview => ({ at: time, verdict, ...patch });

const LEAD = "m1/lead";
const root = todo("root", "Ship the release notes", {
  agents: [agent("old-lead", { source: "leader", released_at: at(27, 9), linked_at: at(27, 8) }), agent("lead", { source: "leader" })],
  supervision: { supervisor: "main", state: "pending_review", pending_since: at(28, 11) },
});

describe("a worker conversation's supervision status", () => {
  const worker: Session = { machine_id: "m1", session_id: "w2", title: tests.title, cwd: "", status: "idle",
    state: "idle", state_since: at(28, 11), todo: { id: tests.id, title: tests.title } };
  const card: Interaction = {
    id: "question", kind: "question", machine_id: "m1", session_id: "w2", created_at: at(28, 11), supervisor_pending: true,
  };
  const read = (ledger: Partial<NonNullable<Todo["supervision"]>>, cards: Interaction[] = [], session = worker) =>
    workerSupervision(session, [{ ...tests, supervision: { ...tests.supervision, supervisor: LEAD, ...ledger } }], cards)?.state;

  it("follows a fresh stop into the supervisor's run and back to nothing to say", () => {
    expect(read({})).toBe("processing");
    expect(read({ run_started_at: at(28, 11, 1) }, [], { ...worker, state: "working" })).toBe("processing");
    expect(read({ runs: [{ at: at(28, 11, 1), duration_ms: 8200 }] })).toBeUndefined();
    expect(read({ next_check_at: at(28, 12) })).toBeUndefined();
  });

  it("does not present a direct terminal card, a generic owner flag or a worker wait as a Main handoff", () => {
    expect(read({ next_check_at: at(28, 12) }, [card])).toBe("processing");
    expect(read({ run_started_at: at(28, 11) }, [{ ...card, kind: "screen", interactive_terminal_id: "lease", supervisor_pending: false }])).toBeUndefined();
    expect(read({}, [], { ...worker, owner_needs_you: true })).toBe("processing");
    expect(read({ next_check_at: at(28, 12) }, [{ ...card, machine_id: "another" }])).toBeUndefined();
  });

  it("shows Main's handoff only for an active owner decision linked to this task", () => {
    const linked: Todo = { ...tests, view: { phase: "needs_you", section: "needs_you", reason: "agent_asks", rank: 0,
      asks: [{ id: "ask", kind: "question", home: "run", interaction: card.id }] } };
    const current = (ix: Interaction) => workerSupervision(worker, [linked], [ix], "main")?.state;
    expect(current({ ...card, supervisor_pending: false })).toBe("processing");
    expect(current({ ...card, session_id: "main" })).toBe("processing");
    expect(current({ ...card, id: "unlinked", session_id: "main", supervisor_pending: false })).toBe("processing");
    expect(current({ ...card, session_id: "main", supervisor_pending: false })).toBe("owner");
  });

  it("shows active Main handling before a direct worker's static status", () => {
    const ledger = {
      supervisor: "main", auto_supervisor: false, control_phase: "ready_for_review", next_check_at: at(29, 11),
    };
    const direct: Todo = { ...tests, supervision: ledger };
    const working: Todo = { ...direct, view: { phase: "working", section: "working", reason: "persona_working", rank: 0 } };
    expect(workerSupervision(worker, [direct], [], "main")).toBeUndefined();
    expect(workerSupervision(worker, [working], [], "main")?.state).toBe("main");
    for (const phase of ["waiting_external", "running"]) {
      const pending = { ...direct, supervision: { ...ledger, control_phase: phase } };
      expect(workerSupervision(worker, [pending], [card], "main")?.state).toBe("main");
      expect(workerSupervision(worker, [pending], [{ ...card, machine_id: "another" }], "main")?.state).not.toBe("main");
    }
  });

  it("never says someone else has a card only the owner can answer", () => {
    const working: Todo = { ...tests, supervision: { supervisor: "main", auto_supervisor: false },
      view: { phase: "working", section: "working", reason: "persona_working", rank: 0 } };
    const line = (ix: Partial<Interaction>) => workerSupervision(worker, [working], [{ ...card, ...ix }], "main");
    for (const kind of ["permission", "plan", "screen"] as const) expect(line({ kind, supervisor_pending: false })).toBeUndefined();
    expect(line({})?.state).toBe("main"); // a question Main holds
    expect(line({ kind: "permission", supervisor_pending: false, session_id: "another" })?.state).toBe("main");
    // an older manager may still hold an approval: that is not Main answering it
    const quiet: Todo = { ...working, view: undefined };
    expect(workerSupervision(worker, [quiet], [card], "main")?.state).toBe("main");
    expect(workerSupervision(worker, [quiet], [{ ...card, kind: "permission" }], "main")?.state).not.toBe("main");
  });

  it("clears supervision for detached, closed and supervisor sessions", () => {
    expect(workerSupervision(worker, [{ ...tests, done_at: at(28, 11) }], [])).toBeUndefined();
    expect(workerSupervision(worker, [{ ...tests, agents: [agent("w2", { source: "worker", released_at: at(28, 11) })] }], [])).toBeUndefined();
    expect(workerSupervision({ ...worker, session_id: "lead", todo: { id: root.id, title: root.title } }, [root], [])).toBeUndefined();
  });
});
// accepted by the supervisor, which closed it
const parser = todo("w-parser", "Write the parser", {
  created_at: at(27, 10),
  agents: [agent("w1", { machine_id: "m2", source: "worker", via: "root" })],
  supervision: { supervisor: LEAD, state: "accepted", reviews: [review(at(28, 9, 30), "accepted", { round: 1, note: "Every criterion met." })] },
  done_at: at(28, 9, 30),
  done_by: "review",
});
// sent back twice
const tests = todo("w-tests", "Fix the flaky tests", {
  created_at: at(28, 8, 5),
  agents: [agent("w2", { source: "worker", via: "root" })],
  supervision: { supervisor: LEAD, state: "rework", round: 2, reviews: [review(at(28, 9), "rework", { round: 1, note: "The retry loop is still there." }), review(at(28, 10), "rework", { round: 2 })] },
});
// found by its ledger alone; says it is done, no review since
const docs = todo("w-docs", "Update the docs", {
  created_at: at(28, 8, 10),
  supervision: { supervisor: LEAD, progress: { kind: "done", text: "Docs updated", at: at(28, 10, 30) } },
});
// cancelled without a verdict
const spike = todo("w-spike", "Try the other parser", {
  created_at: at(25, 16),
  agents: [agent("w4", { source: "worker", via: "root", released_at: at(25, 18) })],
  supervision: { supervisor: LEAD },
  done_at: at(25, 18),
  cancelled_at: at(25, 18),
  done_by: "cancelled",
  cancelled_reason: "Not needed after all.",
});
const unrelated = todo("other", "Water the plants", { supervision: { supervisor: "main" }, agents: [agent("x", { source: "manual" })] });
const list = [unrelated, docs, root, spike, tests, parser];

describe("a supervisor and its workers", () => {
  it("finds the supervisor on it now, and its workers by their worker row or their ledger, oldest first", () => {
    expect(supervisorOf(root)?.session_id).toBe("lead");
    expect(supervisorOf({ agents: [agent("gone", { source: "leader", dismissed_at: at(28, 9) })] })).toBeUndefined();
    const role = supervisionRole(root, list);
    expect(role?.kind === "root" && role.workers.map((w) => w.id)).toEqual(["w-spike", "w-parser", "w-tests", "w-docs"]);
  });

  it("knows a worker's root, by its worker row or by the supervisor its ledger names, and leaves other to-dos alone", () => {
    expect(supervisionRole(parser, list)).toEqual({ kind: "worker", root });
    expect(supervisionRole(docs, list)).toEqual({ kind: "worker", root });
    expect(supervisionRole({ ...parser, id: "w-alone" }, [])).toEqual({ kind: "worker", root: undefined });
    expect(supervisionRole(unrelated, list)).toBeUndefined();
  });

  it("has work handed in until a review answers the report", () => {
    expect([docs, tests, parser].map(handedIn)).toEqual([true, false, false]);
    expect(handedIn({ ...docs, supervision: { ...docs.supervision!, reviews: [review(at(28, 11), "rework", { round: 1 })], state: "rework" } })).toBe(false);
  });
});

describe("two tasks under one supervisor", () => {
  it("are not each other's sub-tasks", () => {
    const [a, b] = ["a", "b"].map((id) => todo(id, id, { agents: [agent(`work-${id}`), agent("lead", { source: "leader" })], supervision: { supervisor: LEAD, state: "pending_review" } }));
    expect(subtasksOf(a, [a, b], supervisionRole(a, [a, b]))).toEqual([]);
    const handed = todo("c", "Handed out", { agents: [agent("work-c")], supervision: { supervisor: LEAD, state: "" } });
    expect(subtasksOf(a, [a, b, handed], supervisionRole(a, [a, b, handed])).map((t) => t.id)).toEqual(["c"]);
  });
});

describe("supervisor membership and urgency", () => {
  const lead = agent("lead", { source: "leader" });
  const a = agent("a", { assignment: { title: "Server side", criteria: ["Tests pass", "Docs updated"], expect_minutes: 40 } });
  const b = agent("b", { assignment: { title: "Web side", criteria: ["Docs updated"], state: "done" } });
  const group = (...agents: TodoAgent[]) => todo("t1", "Ship it", { agents });
  const session = (session_id: string, state: Session["state"]): Session =>
    ({ machine_id: "m1", session_id, title: session_id, cwd: "", status: state ?? "idle", state });

  it("counts active members and falls back to the lead only when it works alone", () => {
    const team = group(lead, a, b);
    expect(isSupervisorAgent(lead)).toBe(true);
    expect(isSupervisorAgent(a)).toBe(false);
    expect(memberAgents(team)).toEqual([a, b]);
    expect(countedAgents(team)).toEqual([a, b]);
    expect(memberAgents(group(lead, a, { ...b, released_at: at(28, 9) }))).toEqual([a]);
    const solo = group(lead);
    expect(countedAgents(solo)).toEqual([lead]);
    expect(mostUrgentAgent(solo, makeSessionLookup([session("lead", "working")]))?.agent.session_id).toBe("lead");
    expect(countedAgents(group())).toEqual([]);
  });

  it("preserves ordinary agent counts on legacy tasks without assignments", () => {
    expect(countedAgents(group(agent("solo")))).toHaveLength(1);
    const old = group(agent("x"), agent("y"));
    expect(countedAgents(old)).toHaveLength(2);
    expect(hasParts(old)).toBe(false);
  });
});

describe("whose turn it is", () => {
  const shared = (state: string, patch: Partial<NonNullable<Todo["supervision"]>> = {}, more: Partial<Todo> = {}) => todo("t", "One policy for every retry", {
    agents: [agent("work"), agent("lead", { source: "leader" })], supervision: { supervisor: LEAD, state, ...patch } as Todo["supervision"], ...more });
  const says = (t: Todo, others: Todo[] = [], asking = false) => turnTaking(t, [t, ...others], asking)?.map(({ agent: a, does }) => `${a.session_id} ${does}`);

  it("names who acts first, then who waits, through a round", () => {
    expect(says(shared(""))).toEqual(["work 正在做", "lead 等提交"]);
    expect(says(shared("pending_review", { round: 1 }))).toEqual(["lead 正在核对第 2 轮", "work 已交付，等核对"]);
    expect(says(shared("rework", { round: 2 }))).toEqual(["work 正在返工（第 2 轮）", "lead 已打回，等返工"]);
    expect(says(shared("ready_for_main_closeout"))).toEqual(["lead 复核通过，等 Persona 验收", "work 已交付"]);
    expect(says(shared(""), [], true)).toEqual(["work 等你决定", "lead 等提交"]);
  });

  it("says nothing where one Agent is all there is, once it is done or while it is put off", () => {
    expect(says(todo("t", "Alone", { agents: [agent("work")], supervision: { supervisor: "main", state: "" } }))).toBeUndefined();
    expect(says(shared("accepted", {}, { done_at: at(28, 12) }))).toBeUndefined();
    expect(says(shared("parked", { parked: { reason: "x", until: at(29, 9), waiting_on: "date", count: 1 } }))).toBeUndefined();
  });

  it("names who leads and who watches a task handed on in pieces", () => {
    expect(says(shared(""), [todo("p", "Piece", { part_of: "t" })])).toEqual(["work 在牵头", "lead 在督办这些子任务"]);
  });
});

describe("a part of a topic", () => {
  const goal = todo("goal", "Release", { agents: [agent("lead", { source: "leader" })], supervision: { supervisor: "main", state: "" } });
  const topic = todo("polish", "Visual polish", { part_of: "goal" });
  const slice = todo("vc1", "Contrast", { part_of: "polish", agents: [agent("w1", { source: "worker", via: "polish" })], supervision: { supervisor: "m1/lead", state: "" } });
  const session: Session = { machine_id: "m1", session_id: "w1", title: "Contrast", cwd: "", status: "idle", state: "idle", state_since: at(28, 11), todo: { id: "vc1", title: "Contrast" } };

  it("works for the goal whose supervisor Agent checks it, though its row names the topic", () => {
    expect(rootOf(slice, [goal, topic, slice])?.id).toBe("goal");
    expect(supervisionRole(slice, [goal, topic, slice])).toMatchObject({ kind: "worker", root: { id: "goal" } });
    // a topic with a supervisor Agent of its own is where it works for
    const own = { ...topic, agents: [agent("sub-lead", { source: "leader" })] };
    expect(rootOf({ ...slice, supervision: { supervisor: "m1/sub-lead", state: "" } }, [goal, own, slice])?.id).toBe("polish");
  });

  it("waits for Main while Main holds what the goal asks, or a topic's supervisor Agent does", () => {
    const state = (todos: Todo[]) => workerSupervision(session, todos, [], "main-chat")?.state;
    const stopped = { ...slice, supervision: { supervisor: "m1/lead", state: "" as const } };
    expect(state([goal, topic, stopped])).toBe("processing");
    expect(state([{ ...goal, supervision: { ...goal.supervision!, escalation: { kind: "blocked", text: "stuck", at: at(28, 11) }, above: "main-chat" } }, topic, stopped])).toBe("main");
    expect(state([goal, { ...topic, agents: [agent("sub", { source: "leader" })], view: { section: "working", phase: "working", reason: "persona_working", rank: 0 } }, stopped])).toBe("main");
  });
});
