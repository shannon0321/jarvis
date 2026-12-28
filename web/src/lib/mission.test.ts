import { describe, expect, it } from "vitest";
import type { AssistantEntries } from "./assistant-entries";
import { askOf, closedWord, justFinished, lastEvent, missionOf, isQuiet, QUIET_MS, rowAlone, taskAnchorIds, taskLook, type Mission, type MissionRow, type TaskState } from "./mission";
import { partsOf } from "./baton";
import type { OwnerAction } from "./owner-actions";
import { makeSessionLookup, type Todo } from "./todos";
import type { TodoSummary } from "./todo-view-wire";
import { handedIn, turnTaking } from "./todo-supervisor";
import type { ExternalDecision, Interaction, Session } from "./types";
import { stateName } from "./state-labels";
import { t } from "../i18n";

const NOW = Date.parse("2026-12-23T14:41:00+08:00");
const at = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
const view = (section: string, extra: Partial<TodoSummary> = {}): TodoSummary =>
  ({ section, phase: section === "done" || section === "just_finished" ? "done" : "working", reason: "agent_running", rank: 0, since: at(10), ...extra });
const todo = (id: string, extra: Partial<Todo> = {}): Todo =>
  ({ id, title: `Task ${id}`, created_at: at(60), updated_at: at(1), view: view("working"), ...extra });
const session = (sid: string, minutes: number, extra: Partial<Session> = {}) =>
  ({ machine_id: "mac", session_id: sid, state: "working", updated_at: at(minutes), ...extra }) as Session;
const on = (sid: string) => [{ machine_id: "mac", session_id: sid, linked_at: at(50) }];
const ENTRIES: AssistantEntries = { needsYou: [], agents: [] };
const mission = (todos: Todo[], sessions: Session[] = [], actions: OwnerAction[] = [], entries: Partial<AssistantEntries> = {}): Mission =>
  missionOf({ loaded: true, todos, needsYou: { actions, entries: { ...ENTRIES, ...entries } }, lookup: makeSessionLookup(sessions), interactions: [], now: NOW });
const ids = (rows: readonly { id: string }[]) => rows.map((row) => row.id);

describe("missionOf", () => {
  it("files each task once, by its place, and counts today's finished work by the local day", () => {
    const m = mission([
      todo("run"),
      todo("ci", { view: view("waiting", { next_actor: "external", gate: { label: "CI", actor: "CI" } }) }),
      todo("today", { done_at: at(30), view: view("done") }),
      todo("yesterday", { done_at: at(60 * 20), view: view("done") }),
      todo("dropped", { done_at: at(5), cancelled_at: at(5), view: view("done") }),
    ]);
    expect([ids(m.active), ids(m.waiting), ids(m.done)]).toEqual([["run"], ["ci"], ["today", "dropped"]]);
  });

  it("lists what closed today without being done after what was, and never says it just finished", () => {
    const superseded = view("done", { line: { key: "superseded" } });
    const m = mission([
      todo("called-off", { done_at: at(1), cancelled_at: at(1), view: view("done") }),
      todo("replaced", { done_at: at(2), view: superseded }),
      todo("shipped", { done_at: at(30), view: view("done") }),
    ]);
    expect(ids(m.done)).toEqual(["shipped", "called-off", "replaced"]);
    const before = mission([todo("called-off"), todo("replaced"), todo("shipped")]);
    expect(justFinished(before, m)).toEqual(["shipped"]);
  });

  it("asks a question of its own about work that stopped or never began", () => {
    const recovery = (id: string, reason: "interrupted" | "failed_start") => ({ kind: "task_action", id, revision: at(3), todo: todo(id), action: { kind: "recovery", id: reason, revision: at(3) } }) as OwnerAction;
    const m = mission([todo("a"), todo("b")], [], [recovery("a", "interrupted"), recovery("b", "failed_start")]);
    expect(m.needs.map((n) => [n.ask, n.from])).toEqual([["「Task a」中断了", "Task a"], ["「Task b」没有启动", "Task b"]]);
  });

  it("keeps a task in flight, before the rest, while a question of its waits for the owner, and says so of no other", () => {
    const ix = { id: "ix", kind: "question", machine_id: "mac", session_id: "a", created_at: at(3), questions: [{ question: "Keep the old link?" }] } as Interaction;
    const asks = todo("asks", { view: view("needs_you", { next_actor: "owner" }), agents: on("a") });
    const stopped = todo("stopped", { view: view("needs_you", { next_actor: "owner" }) });
    const m = mission([asks, stopped], [], [{ kind: "interaction", id: "ix", revision: ix.created_at!, interaction: ix }],
      { needsYou: [{ kind: "task", key: "task:asks", todo: asks, asks: [ix] }] });
    expect(m.needs.map((n) => [n.todo?.id, n.ask, n.from])).toEqual([["asks", "Keep the old link?", "Task asks"]]);
    expect([ids(m.active), ids(m.waiting)]).toEqual([["asks"], ["stopped"]]);
    expect([...m.active, ...m.waiting].map((row) => taskLook(row, true).state)).toEqual(["needs", "waits"]);
  });

  it("ties a decision to its task and gives a new round a new card", () => {
    const decision = (hash: string) => ({ id: "d", state_hash: hash, todo_id: "t", created_at: at(1), card: { title: "Ship to 5%?", actions: [] } }) as unknown as ExternalDecision;
    const key = (hash: string) => mission([todo("t")], [], [{ kind: "decision", id: "d", revision: hash, decision: decision(hash) }]).needs[0].key;
    expect(mission([todo("t")], [], [{ kind: "decision", id: "d", revision: "1", decision: decision("1") }]).active).toMatchObject([{ id: "t", asking: true }]);
    expect(key("1")).not.toBe(key("2"));
  });

  it("draws a goal once, with the computers of its steps", () => {
    const m = mission([todo("goal"), todo("step", { part_of: "goal", agents: on("a") })], [session("a", 2)]);
    expect(ids(m.active)).toEqual(["goal"]);
    expect(m.active[0].machines).toEqual(["mac"]);
  });

  it("has an Agent at work that belongs to no task beside the tasks, and never among them", () => {
    const m = mission([todo("t", { agents: on("a") })], [session("a", 0)], [], { agents: [session("x", 0, { title: "Tidy up", activity: "running tests" })] });
    expect(ids(m.active)).toEqual(["t"]);
    expect(m.agents).toMatchObject([{ id: "agent:mac/x", title: "Tidy up", line: "" }]);
  });
});

describe("liveness", () => {
  it("moves only with what an Agent did, never with an edit of the task", () => {
    const lookup = makeSessionLookup([session("a", 5)]);
    expect(lastEvent(todo("t", { agents: on("a"), updated_at: at(0) }), lookup)).toBe(Date.parse(at(5)));
    expect(lastEvent(todo("none"), lookup)).toBe(0);
  });
  it("is quiet after 90 seconds, and never for a task with no event at all", () => {
    expect([NOW - QUIET_MS, NOW - QUIET_MS - 1, 0].map((movedAt) => isQuiet({ movedAt }, NOW))).toEqual([false, true, false]);
  });
});

describe("justFinished", () => {
  it("names what was open and is done now, and nothing on the first reading", () => {
    const open = mission([todo("a"), todo("b")]);
    const closed = mission([todo("a", { done_at: at(0), view: view("just_finished", { next_actor: "system", phase: "done" }) }), todo("b")]);
    expect(justFinished(open, closed)).toEqual(["a"]);
    expect(justFinished({ ...open, loaded: false }, closed)).toEqual([]);
    expect(justFinished(closed, closed)).toEqual([]);
  });

  it("leaves out a reminder and a wait that were never in progress", () => {
    const done = { done_at: at(0), view: view("just_finished", { next_actor: "system", phase: "done" }) };
    const reminder = todo("reminder", { remind_at: at(-1440), view: view("todo", { reason: "rest", next_actor: "owner" }) });
    const outside = todo("outside", { view: view("waiting", { next_actor: "external", gate: { label: "CI", actor: "CI" } }) });
    const before = mission([reminder, outside]);
    expect([ids(before.reminders), ids(before.waiting)]).toEqual([["reminder"], ["outside"]]);
    expect(justFinished(before, mission([{ ...reminder, ...done }, { ...outside, ...done }]))).toEqual([]);
  });
});

describe("where a task stands", () => {
  const superseded = view("done", { line: { key: "superseded" } });
  const outside = { next_actor: "external", gate: { label: "CI", actor: "CI" } } as const;
  const state = (extra: Partial<Todo>, minutes?: number, patch: Partial<MissionRow> = {}, online = true) =>
    taskLook({ ...mission([todo("t", extra)], minutes === undefined ? [] : [session("s", minutes)]).tasks.get("t")!, ...patch }, online).state;

  it.each<[string, TaskState, TaskState]>([
    ["done", state({ done_at: at(1), view: view("done") }), "done"],
    ["called off", state({ done_at: at(1), cancelled_at: at(1), view: view("done") }), "undone"],
    ["called off by its reviewer", state({ done_at: at(1), done_by: "cancelled", view: view("done") }), "undone"],
    ["taken over by another task", state({ done_at: at(1), view: superseded }), "undone"],
    ["asked about, whatever else is true of it", state({ start_error: "no" }, undefined, { asking: true, failed: true }), "needs"],
    ["not started, and nobody can", state({ start_error: "no", view: view("needs_you", { phase: "needs_you", reason: "failed_start" }) }), "failed"],
    ["not started, and Main sees to it", state({ start_error: "no", view: view("working", { reason: "persona_working", next_actor: "main" }) }), "handed"],
    ["cut off, and Main sees to it", state({ agents: on("s"), view: view("working", { reason: "interrupted", next_actor: "main" }) }, 1), "handed"],
    ["at work, and moved a moment ago", state({ agents: on("s") }, 1), "live"],
    ["at work on something long", state({ agents: on("s") }, 10), "live"],
    ["handed in, with Main to accept it", state({ agents: on("s"), supervision: { supervisor: "main", state: "pending_review" } }, 1), "handed"],
    ["checked by its supervisor, with Main to accept it", state({ agents: [...on("s"), { machine_id: "mac", session_id: "lead", linked_at: at(50), source: "leader" }], supervision: { supervisor: "mac/lead", state: "ready_for_main_closeout" } }, 1), "handed"],
    ["at its supervisor's check", state({ agents: [...on("s"), { machine_id: "mac", session_id: "lead", linked_at: at(50), source: "leader" }], supervision: { supervisor: "mac/lead", state: "pending_review" } }, 1), "handed"],
    ["handed in, with the hub out of reach", state({ agents: on("s"), supervision: { supervisor: "main", state: "pending_review" } }, 1, {}, false), "away"],
    ["at work, with the hub out of reach", state({ agents: on("s") }, 1, {}, false), "away"],
    ["waiting on somebody else", state({ view: view("waiting", outside) }), "waits"],
    ["waiting on somebody else for too long", state({ view: view("waiting", { ...outside, gate: { label: "CI", until: at(120) } }) }), "waits"],
    ["waiting for its turn", state({ view: view("todo", { reason: "queued" }) }), "waits"],
    ["with nobody on it", state({ view: view("todo") }), "waits"],
    ["its Agent at rest, whatever for", state({ agents: on("s"), view: view("todo") }, 1), "waits"],
  ])("%s", (_, got, want) => expect(got).toBe(want));

  it("is the same for a task the list does not hold", () => {
    expect(taskLook(rowAlone(todo("gone", { done_at: at(1), cancelled_at: at(1), view: view("done") }), () => undefined, NOW), true).state).toBe("undone");
  });
});

describe("one word for a task, wherever it is named", () => {
  type Supervision = NonNullable<Todo["supervision"]>;
  const supervised = (supervision: Partial<Supervision>): Partial<Todo> =>
    ({ agents: [...on("w"), { machine_id: "mac", session_id: "lead", linked_at: at(50), source: "leader" }], supervision: { supervisor: "mac/lead", ...supervision }, view: view("working") });
  const stopped = (supervision: Partial<Supervision>) => ({ ...supervised(supervision), view: view("just_finished", { phase: "ready", reason: "finished_unseen" }) });
  const reported = { progress: { kind: "done", text: "Built", at: at(2) } } as Partial<Supervision>;
  const done = { done_at: at(1), view: view("done") };
  // [what the hub says, the word, whether the work is in]
  it.each<[string, Partial<Todo>, string, boolean]>([
    ["at work", supervised({}), t("cockpit.zone_active"), false],
    ["sent back", supervised({ state: "rework", round: 1 }), t("cockpit.zone_active"), false],
    ["waiting for its supervisor, its Agent still running", supervised({ state: "pending_review" }), t("assistant-tasks.review_pending"), true],
    ["waiting for its supervisor by the older field", supervised({ control_phase: "ready_for_review" }), t("assistant-tasks.review_pending"), true],
    ["reported done and stopped", stopped(reported), t("assistant-tasks.review_pending"), true],
    ["reported done and still at work", supervised(reported), t("cockpit.zone_active"), false],
    ["reported done, and judged since", stopped({ ...reported, reviews: [{ at: at(1), verdict: "rework" }], state: "rework" } as Partial<Supervision>), stateName("waiting"), false],
    ["waiting on somebody else", { view: view("waiting", { next_actor: "external", gate: { label: "CI" } }) }, stateName("waiting"), false],
    ["a reminder not due", { remind_at: at(-1440), view: view("todo", { reason: "rest", next_actor: "owner" }) }, t("cockpit.reminders"), false],
    ["called off", { ...done, cancelled_at: at(1) }, t("lib-todos.review_cancelled"), false],
    ["finished", done, t("cockpit.finished"), false],
  ])("%s", (_, extra, word, isIn) => {
    const task = todo("t", extra);
    // by itself, as a name in the chat has it, and in the list, as every other place does
    expect(taskLook(rowAlone(task, () => undefined, NOW), true).word).toBe(word);
    expect(taskLook(mission([task]).tasks.get("t")!, true).word).toBe(word);
    // and whose turn it is, and its line under a parent, take the same side
    if (!task.supervision) return;
    expect(turnTaking(task, [task], false)?.[0].agent.session_id).toBe(isIn ? "lead" : "w");
    expect(handedIn(task)).toBe(isIn);
  });

  it("needs the owner with a question on their list, and never by the hub's filing alone", () => {
    const filed = todo("t", { view: view("needs_you", { phase: "needs_you", reason: "agent_asks", next_actor: "owner" }), agents: on("w") });
    const ix = { id: "ix", kind: "question", machine_id: "mac", session_id: "w", created_at: at(3), questions: [{ question: "Confirm it?" }] } as Interaction;
    const asked = mission([filed], [], [{ kind: "interaction", id: "ix", revision: ix.created_at!, interaction: ix }], { needsYou: [{ kind: "task", key: "task:t", todo: filed, asks: [ix] }] });
    expect([taskLook(asked.tasks.get("t")!, true).state, taskLook(asked.tasks.get("t")!, true).word, asked.needs.length]).toEqual(["needs", stateName("needs_you"), 1]);
    for (const row of [mission([filed]).tasks.get("t")!, rowAlone(filed, () => undefined, NOW)]) {
      expect(taskLook(row, true).state).not.toBe("needs");
      for (const said of [taskLook(row, true).word, row.label, row.line]) expect(said).not.toContain(stateName("needs_you"));
    }
  });
});

describe("how closed work ended", () => {
  const word = (extra: Partial<Todo>, more: Todo[] = []) => closedWord(mission([todo("t", { done_at: at(1), view: view("done"), ...extra }), ...more]).tasks.get("t")!);
  it("is shipped for work on code, finished for the rest and for a goal", () => {
    expect([word({ stage: "verify" }), word({ stage: "develop" }), word({}), word({ stage: "verify", stage_kind: "general" }), word({ stage: "verify" }, [todo("part", { part_of: "t", done_at: at(1), view: view("done") })])])
      .toEqual(["cockpit.shipped", "cockpit.shipped", "cockpit.finished", "cockpit.finished", "cockpit.finished"].map((key) => t(key)));
  });
  it("is what became of it where it went no further, or not live", () => {
    expect([word({ stage: "develop", cancelled_at: at(1) }), word({ stage: "review", view: view("done", { line: { key: "superseded" } }) }), word({ stage: "merge", delivery: { state: "pr" } as Todo["delivery"] })])
      .toEqual([t("lib-todos.review_cancelled"), t("cockpit.superseded"), t("todos.delivery_pr")]);
  });
});

describe("work that is in, its Agent stopped", () => {
  const ready = view("just_finished", { phase: "ready", reason: "finished_unseen", next_actor: "main" });
  const line = (extra: Partial<Todo>) => mission([todo("t", { agents: on("a"), view: ready, ...extra })], [session("a", 5, { state: "idle", status: "idle", last_text: "All three hold." })]).tasks.get("t")!.line;
  const lead = { machine_id: "mac", session_id: "lead", linked_at: at(50), source: "leader" };

  it("waits for Main where nobody else checks it, and once its supervisor is through", () => {
    expect(line({ supervision: { supervisor: "main", state: "pending_review" } })).toBe(t("cockpit.awaits_main"));
    expect(line({ supervision: { supervisor: "main", state: "", progress: { kind: "done", text: "Done", at: at(5) } } })).toBe(t("cockpit.awaits_main"));
    expect(line({ agents: [...on("a"), lead], supervision: { supervisor: "mac/lead", state: "ready_for_main_closeout" } })).toBe(t("cockpit.awaits_main"));
    // with its supervisor it says where it stands, never a piece of what its Agent said
    expect(line({ agents: [...on("a"), lead], supervision: { supervisor: "mac/lead", state: "pending_review" } })).toBe(t("assistant-tasks.review_pending"));
  });
});

describe("an offline computer", () => {
  const away = (todos: Todo[], sessions: Session[], agents: Session[] = []) => missionOf({ loaded: true, todos, needsYou: { actions: [], entries: { ...ENTRIES, agents } },
    lookup: makeSessionLookup(sessions), interactions: [], offline: new Map([["mac", "MacBook"]]), now: NOW });
  const elsewhere = { machine_id: "linux", session_id: "b", linked_at: at(50) };

  it("stills the work of its Agents and says why, on the task and on its goal", () => {
    const m = away([todo("goal"), todo("step", { part_of: "goal", agents: on("a") })], [session("a", 0)]);
    for (const id of ["goal", "step"]) {
      const row = m.tasks.get(id)!;
      expect([taskLook(row, true).state, taskLook(row, true).word, row.line]).toEqual(["away", t("sidebar.offline"), t("cockpit.computer_offline", { name: "MacBook" })]);
    }
  });

  it("says why once the hub has lost its Agent, and files the task as one nobody works on", () => {
    const row = away([todo("t", { agents: on("a"), view: view("todo", { phase: "todo", reason: "rest", next_actor: "main" }) })], [session("a", 9, { status: "unknown", state: "unknown" as Session["state"], last_text: "Batch 2 is out." })]).tasks.get("t")!;
    expect([taskLook(row, true).state, row.line]).toEqual(["away", t("cockpit.computer_offline", { name: "MacBook" })]);
  });

  it("says why nobody checks work that is in, once its supervisor's computer is lost", () => {
    const lead = { machine_id: "mac", session_id: "lead", linked_at: at(50), source: "leader" };
    const row = (supervisor: string, agents: Todo["agents"]) => away([todo("t", { agents, supervision: { supervisor, state: "pending_review" }, view: view("just_finished", { phase: "ready", reason: "finished_unseen", next_actor: "main" }) })],
      [session("a", 9, { machine_id: "linux", status: "idle", state: "idle", last_text: "Handled 429." }), session("lead", 9, { status: "unknown", state: "unknown" as Session["state"] })]).tasks.get("t")!;
    const worker = { machine_id: "linux", session_id: "a", linked_at: at(50) };
    expect(row("mac/lead", [worker, lead]).line).toBe(t("cockpit.computer_offline", { name: "MacBook" }));
    expect(row("main", [worker]).line).toBe(t("cockpit.awaits_main"));
  });

  it("says nothing of work another computer goes on with, of finished work, or of work its supervisor has", () => {
    const m = away([
      todo("both", { agents: [...on("a"), elsewhere] }), todo("done", { agents: on("a"), done_at: at(1), view: view("done") }),
      todo("in", { agents: on("a"), supervision: { supervisor: "linux/b", state: "pending_review" } }),
    ], [session("a", 0)]);
    expect([...m.tasks.values()].map((row) => row.away)).toEqual([undefined, undefined, undefined]);
    expect(taskLook(m.tasks.get("both")!, true).state).toBe("live");
  });

  it("stills an Agent of no task too", () => {
    const [row] = away([], [], [session("x", 0, { title: "Tidy up", activity: "running tests" })]).agents;
    expect([taskLook(row, true).state, row.line]).toEqual(["away", t("cockpit.computer_offline", { name: "MacBook" })]);
  });
});

describe("the order of the questions", () => {
  const decision = (id: string, minutes: number, todo_id?: string): OwnerAction => ({ kind: "decision", id, revision: "r", decision: { id, todo_id, source: "example", dedupe_key: id, state: "pending", resume_policy: "auto", state_hash: "r", created_at: at(minutes), updated_at: at(minutes), card: { title: id, actions: [] } } });
  const ask = (id: string, minutes: number, extra: Partial<Interaction> = {}): OwnerAction => ({ kind: "interaction", id, revision: at(minutes), interaction: { id, kind: "question", machine_id: "mac", session_id: id, created_at: at(minutes), questions: [{ question: id }], ...extra } as Interaction });
  const code: OwnerAction = { kind: "terminal_input", id: "code", revision: at(2), terminal: { id: "code", machine_id: "mac", session_id: "s", title: "One-time code", waiting: true, started_at: at(2), terminal_url: "/t" } as Extract<OwnerAction, { kind: "terminal_input" }>["terminal"] };
  const reminder = (id: string): OwnerAction => ({ kind: "task_action", id, revision: at(90), todo: todo(id, { remind_at: at(90) }), action: { kind: "personal", id: "complete", revision: at(90) } });

  it("is what runs out while it waits, then what holds up the most, then the oldest, and a reminder last", () => {
    const blocks = todo("blocks", { view: view("needs_you", { unblocks: [{ id: "x", title: "X" }, { id: "y", title: "Y" }] }) });
    const actions = [reminder("reply"), decision("new", 4), decision("old", 33), decision("gate", 1, "blocks"), ask("question", 7, { expires_at: at(-1440) }), ask("prompt", 3, { dialog: { deadline_at: at(-5) } as Interaction["dialog"] }), code];
    expect(mission([blocks], [], actions).needs.map((need) => need.action.id)).toEqual(["prompt", "code", "gate", "old", "question", "new", "reply"]);
  });
});

describe("grouped tasks", () => {
  const goal = (extra: Partial<Todo> = {}) => todo("goal", { created_at: at(90), ...extra });
  const step = (id: string, extra: Partial<Todo> = {}) => todo(id, { part_of: "goal", ...extra });
  const asks = (id: string): OwnerAction => ({ kind: "decision", id: `d-${id}`, revision: "round", decision: {
    id: `d-${id}`, source: "example", dedupe_key: id, state: "pending", resume_policy: "auto", todo_id: id, state_hash: "round", created_at: at(2), updated_at: at(2), card: { title: "Choose a date", actions: [] },
  } });
  const done = { done_at: at(3), view: view("done") };
  const queued = { view: view("todo", { reason: "queued" }) };
  const many = (n: number, id: string, extra: Partial<Todo> = {}) => Array.from({ length: n }, (_, i) => step(`${id}${i}`, extra));

  it("counts 17 subtasks as 14 at work, 1 that waits and 2 that are done", () => {
    const m = mission([goal(), ...many(14, "run"), ...many(1, "next", queued), ...many(2, "done", done)]);
    const row = m.tasks.get("goal")!;
    expect(ids(m.active)).toEqual(["goal"]);
    expect(row.group).toMatchObject({ needs: 0, running: 14, waiting: 1, done: 2, total: 17 });
  });

  // every state the hub or the owner can put a subtask in, and the one part it is counted in; none: it is no part of the goal any more
  const STATES: [string, Partial<Todo>, string | undefined, boolean?][] = [
    ["at work", {}, "running"],
    ["at work, and Main has to judge it", { supervision: { supervisor: "main", state: "pending_review" } }, "running"],
    ["at work, and the owner is asked about it", {}, "needs", true],
    ["stopped for the owner's answer", { view: view("needs_you", { phase: "needs_you", next_actor: "owner" }) }, "needs", true],
    ["filed under Needs you with no question on the owner's list", { view: view("needs_you", { phase: "needs_you", next_actor: "owner" }) }, "waiting"],
    ["queued for its Agent", queued, "waiting"],
    ["behind another task", { view: view("waiting", { reason: "queued", waiting_on: [{ id: "x", title: "X" }] }) }, "waiting"],
    ["waiting on somebody outside", { view: view("waiting", { reason: "someone_else", next_actor: "external", gate: { label: "CI" } }) }, "waiting"],
    ["out of quota", { view: view("waiting", { reason: "usage_limit", next_actor: "system" }) }, "waiting"],
    ["handed in, its Agent stopped", { view: view("just_finished", { phase: "ready", reason: "finished_unseen", next_actor: "main" }) }, "waiting"],
    ["that can wait for the owner", { view: view("can_wait", { phase: "needs_you", reason: "awaits_reply", next_actor: "owner" }) }, "waiting"],
    ["with nobody on it", { view: view("todo", { phase: "todo", reason: "rest" }) }, "waiting"],
    ["put off", { view: view("someday", { phase: "todo", reason: "deferred" }) }, "waiting"],
    ["never started", { start_error: "No such folder", view: view("needs_you", { phase: "needs_you", reason: "failed_start" }) }, "waiting"],
    ["filed where this page does not know yet", { view: view("elsewhere", { reason: "new" }) }, "waiting"],
    ["from a manager that sends no view", { view: undefined }, "waiting"],
    ["finished", done, "done"],
    ["finished a moment ago", { done_at: at(0), view: view("just_finished", { reason: "closed_unseen" }) }, "done"],
    ["finished short of live", { done_at: at(3), view: view("waiting", { phase: "done", reason: "delivering" }), delivery: { state: "pr" } as Todo["delivery"] }, "done"],
    ["called off", { ...done, cancelled_at: at(3) }, undefined],
    ["called off by its reviewer", { ...done, done_by: "cancelled" }, undefined],
    ["taken over by another task", { done_at: at(3), view: view("done", { line: { key: "superseded" } }) }, undefined],
  ];
  const PARTS = ["needs", "running", "waiting", "done"];

  it.each(STATES)("counts a subtask %s in one part at most", (_, extra, part, asked) => {
    // beside one at work and one that waits outside
    const others = [step("run"), step("ci", { view: view("waiting", { gate: { label: "CI" } }) })];
    const row = mission([goal(), step("it", extra), ...others], [], asked ? [asks("it")] : []).tasks.get("goal")!;
    const counts = Object.fromEntries(PARTS.map((name) => [name, Number(name === part) + Number(name === "running") + Number(name === "waiting")]));
    expect(row.group).toMatchObject({ ...counts, total: part ? 3 : 2 });
  });

  it("adds up to the total whatever its subtasks are, all of them at once too", () => {
    const steps = STATES.map(([, extra], i) => step(`s${i}`, extra));
    const actions = STATES.flatMap(([, , , asked], i) => asked ? [asks(`s${i}`)] : []);
    // the hub's own count of a moment ago changes nothing: what is counted is what the tree under it lists
    const parent = goal({ view: view("working", { steps: { done: 1, total: 3, running: 1 } }) });
    for (let from = 0; from < steps.length; from++) {
      const row = mission([parent, ...steps.slice(from)], [], actions).tasks.get("goal")!;
      const parts = STATES.slice(from).filter(([, , part]) => part).length;
      const { needs, running, waiting, done } = row.group!;
      expect([needs + running + waiting + done, row.group!.total, row.group!.children.length]).toEqual([parts, parts, steps.length - from]);
    }
  });

  it("counts a wait for the owner first, and stays in sight for it", () => {
    const m = mission([todo("other"), goal(), step("ask", { view: view("needs_you") }), step("run"), step("done", done)], [], [asks("ask")]);
    expect(ids(m.active)).toEqual(["goal", "other"]);
    expect(m.active[0].group).toMatchObject({ needs: 1, running: 1, waiting: 0, done: 1, total: 3 });
    expect([taskLook(m.active[0], true).state, taskLook(m.active[0], true).word]).toEqual(["needs", stateName("needs_you")]);
    // the goal's mark leads to its part's question, and to its own first where it has one
    const own = { ...asks("goal"), revision: "own" } as OwnerAction, key = m.needs[0].key;
    expect([m.needs[0].parent?.id, askOf("ask", m.needs), askOf("goal", m.needs), askOf("other", m.needs)]).toEqual(["goal", key, key, undefined]);
    expect(askOf("goal", mission([goal(), step("ask")], [], [asks("ask"), own]).needs)).toContain("d-goal");
  });

  it("names no second number: while nothing in it moves its word is not the hub's count, which has the ones called off as closed", () => {
    const parent = goal({ agents: [], view: view("waiting", { phase: "waiting", reason: "queued", next_actor: "system", steps: { done: 2, total: 4, queued: 2 } }) });
    const row = mission([parent, step("a", queued), step("b", queued), step("c", done), step("d", { ...done, cancelled_at: at(3) })]).tasks.get("goal")!;
    expect([taskLook(row, true).state, taskLook(row, true).word, row.group!.done, row.group!.total]).toEqual(["waits", stateName("waiting"), 1, 3]);
  });

  describe("an Agent that goes on after its subtask was closed", () => {
    const works = (extra: Partial<Session> = {}) => session("a", 0, { title: "Motion", ...extra });
    const closed = (extra: Partial<Todo> = {}) => step("motion", { agents: on("a"), ...done, ...extra });
    const file = (todos: Todo[], s = works()) => {
      const m = mission(todos, [s], [], { agents: [s] });
      return { rows: ids(m.active), alone: ids(m.agents), under: ids(m.tasks.get("goal")?.group?.agents ?? []), m };
    };

    it.each<[string, Partial<Todo>]>([
      ["accepted", {}],
      ["called off", { cancelled_at: at(3) }],
      ["taken over, and it was let go", { view: view("done", { line: { key: "superseded" } }), agents: [{ ...on("a")[0], released_at: at(3) }] }],
    ])("stays in its goal: %s", (_, extra) => {
      const { rows, under, m } = file([goal(), closed(extra), step("run")]);
      expect(rows).toEqual(["goal"]);
      expect(under).toEqual(["agent:mac/a"]);
      // what is closed stays closed: the Agent is at work, its subtask is not
      expect(taskLook(m.tasks.get("motion")!, true).state).toBe("cancelled_at" in extra || extra.view ? "undone" : "done");
      expect(m.tasks.get("goal")!.group).toMatchObject(m.tasks.get("motion")!.todo!.cancelled_at || extra.view ? { done: 0, total: 1, running: 1 } : { done: 1, total: 2, running: 1 });
    });

    it("stays there too when the subtask went on with another Agent", () => {
      const handed = step("motion", { agents: [{ ...on("a")[0], released_at: at(3) }, ...on("b")] });
      expect(file([goal(), handed])).toMatchObject({ rows: ["goal"], under: ["agent:mac/a"] });
    });

    it("is what keeps its goal in progress when nothing else there moves", () => {
      const waits = goal({ view: view("waiting", { next_actor: "external", gate: { label: "CI" } }) });
      const { rows, m } = file([waits, closed(), step("ci", { view: view("waiting", { next_actor: "external", gate: { label: "CI" } }) })]);
      expect([rows, ids(m.waiting)]).toEqual([["goal"], []]);
      expect([taskLook(m.tasks.get("goal")!, true).state, taskLook(m.tasks.get("goal")!, true).word]).toEqual(["live", t("cockpit.zone_active")]);
    });

    it("stands by itself once no goal is open over it, in no list of tasks, and says that its task is over", () => {
      const over = { ...done, view: view("done") };
      for (const todos of [[goal(over), closed()], [closed({ part_of: undefined })], [closed({ part_of: "not-listed" })]]) {
        const { rows, alone, under, m } = file(todos, works({ activity: "running tests" }));
        expect([rows, alone, under]).toEqual([[], ["agent:mac/a"], []]);
        expect(m.agents[0].line).toBe(t("cockpit.agent_goes_on"));
      }
    });

    it("goes with the task it had last, as the rail beside it does", () => {
      const later = todo("later", { agents: on("a"), ...done, done_at: at(1) });
      expect(file([goal(), step("run"), closed(), later])).toMatchObject({ rows: ["goal"], alone: ["agent:mac/a"], under: [] });
      expect(file([goal(), step("run"), closed({ done_at: at(1) }), { ...later, done_at: at(3) }])).toMatchObject({ rows: ["goal"], alone: [], under: ["agent:mac/a"] });
    });
  });

  it("files a task that waits for another with what waits, one whose prerequisite is over for good with what is under way, and prefers the current projection", () => {
    const wait = todo("wait", { view: view("waiting", { reason: "queued", next_actor: "main", waiting_on: [
      { id: "gone", title: "Earlier release", parent: "Collector", ended: true },
    ] }), prerequisite_blockers: ["obsolete"] });
    const legacy = todo("legacy", { prerequisite_blockers: [wait.id], view: view("todo") });
    const external = todo("outside", { view: view("waiting", { next_actor: "external", gate: { label: "A reply" } }) });
    const m = mission([wait, legacy, external]);
    expect(ids(m.active)).toEqual([wait.id]);
    expect(m.tasks.get(wait.id)).toMatchObject({ failed: true, waiting: [{ id: "gone", ended: true }] });
    expect(m.tasks.get(legacy.id)?.waiting).toEqual([{ id: wait.id, title: wait.title, ended: false }]);
    expect(ids(m.waiting).sort()).toEqual([legacy.id, external.id].sort());
  });
});

describe("topics, subtasks with subtasks of their own", () => {
  const done = { done_at: at(3), view: view("done") };
  const asks = (id: string): OwnerAction => ({ kind: "decision", id: `d-${id}`, revision: "round", decision: {
    id: `d-${id}`, source: "example", dedupe_key: id, state: "pending", resume_policy: "auto", todo_id: id, state_hash: "round", created_at: at(2), updated_at: at(2), card: { title: "Choose a date", actions: [] },
  } });
  const part = (id: string, parent: string, extra: Partial<Todo> = {}) => todo(id, { part_of: parent, created_at: at(50), ...extra });
  // a goal of two topics and a subtask of its own, listed leaves first and the goal last
  const swarm = (patch: Record<string, Partial<Todo>> = {}) => [
    ["vc1", "polish", done], ["vc2", "polish", {}], ["vc3", "polish", {}], ["vc4", "polish", { view: view("todo", { reason: "queued" }) }],
    ["pr1", "inbox", {}], ["pr2", "inbox", { view: view("waiting", { gate: { label: "CI" } }) }],
    ["polish", "goal", {}], ["inbox", "goal", {}], ["solo", "goal", {}],
  ].map(([id, parent, extra]) => part(id as string, parent as string, { ...(extra as Partial<Todo>), ...patch[id as string] })).concat(todo("goal", { created_at: at(90), ...patch.goal }));

  it.each(["leaves first", "goal first"])("are counted by their own parts, in any order of the list: %s", (order) => {
    const list = order === "goal first" ? swarm().reverse() : swarm();
    const m = mission(list, [], [asks("vc3")]);
    expect(ids(m.active)).toEqual(["goal"]);
    expect(m.tasks.get("polish")!.group).toMatchObject({ needs: 1, running: 1, waiting: 1, done: 1, total: 4, asks: true });
    expect(m.tasks.get("goal")!.group).toMatchObject({ needs: 1, running: 3, waiting: 2, done: 1, total: 7, asks: true });
    expect(m.tasks.get("goal")!.group!.children.map((child) => child.id).sort()).toEqual(["inbox", "polish", "solo"]);
    expect([m.tasks.get("goal")!, m.tasks.get("polish")!].map((row) => taskLook(row, true).state)).toEqual(["needs", "needs"]);
    const goal = m.tasks.get("goal")!;
    expect(partsOf(goal, m.tasks, true)).toEqual({ done: 1, live: 3, needs: 1, failed: 0, waits: 2 });
    expect(taskAnchorIds(goal, m.tasks).sort()).toEqual(["goal", "inbox", "polish", "pr1", "pr2", "solo", "vc1", "vc2", "vc3", "vc4"]);
    expect([askOf("goal", m.needs, m.tasks), askOf("polish", m.needs, m.tasks), askOf("inbox", m.needs, m.tasks)]).toEqual([m.needs[0].key, m.needs[0].key, undefined]);
    expect(m.needs[0].parent?.id).toBe("polish");
  });

  it("say that the owner is needed for a question of their own, which no part counts", () => {
    const m = mission(swarm(), [], [asks("inbox")]);
    const goal = m.tasks.get("goal")!;
    expect(goal.group).toMatchObject({ needs: 0, total: 7, asks: true });
    expect([taskLook(goal, true).state, askOf("goal", m.needs, m.tasks)]).toEqual(["needs", m.needs[0].key]);
  });

  it("count all of theirs as done once they are closed, and none once they are called off", () => {
    const closed = mission(swarm({ polish: done })).tasks.get("goal")!;
    expect(closed.group).toMatchObject({ done: 4, running: 2, waiting: 1, total: 7 });
    expect(partsOf(closed, mission(swarm({ polish: done })).tasks, true)).toMatchObject({ done: 4, live: 2, waits: 1 });
    const off = mission(swarm({ polish: { ...done, cancelled_at: at(3) } })).tasks.get("goal")!;
    expect(off.group).toMatchObject({ done: 0, total: 3 });
  });

  it("keep an Agent that goes on after its part was closed, or the goal does where the topic closed too", () => {
    const work = session("a", 0, { title: "Motion" });
    const under = (patch: Record<string, Partial<Todo>>) => {
      const m = mission(swarm(patch), [work], [], { agents: [work] });
      return [ids(m.tasks.get("polish")!.group!.agents), ids(m.tasks.get("goal")!.group!.agents), ids(m.agents)];
    };
    expect(under({ vc1: { agents: on("a") } })).toEqual([["agent:mac/a"], [], []]);
    expect(under({ vc1: { agents: on("a") }, polish: done })).toEqual([[], ["agent:mac/a"], []]);
  });
});

describe("settled finished-task memoization", () => {
  it("reuses derived rows for tasks finished before today across session updates while still recomputing live work", () => {
    const oldDone = at(60 * 48);
    const list: Todo[] = [
      todo("live", { agents: on("a") }),
      todo("old-solo", { done_at: oldDone, view: view("done") }),
      todo("old-goal", { done_at: oldDone, view: view("done") }),
      todo("old-step", { part_of: "old-goal", done_at: oldDone, view: view("done") }),
      todo("today-done", { done_at: at(10), view: view("done") }),
    ];
    const m1 = missionOf({ loaded: true, todos: list, needsYou: { actions: [], entries: ENTRIES }, lookup: makeSessionLookup([session("a", 5)]), interactions: [], now: NOW });
    const m2 = missionOf({ loaded: true, todos: list, needsYou: { actions: [], entries: ENTRIES }, lookup: makeSessionLookup([session("a", 1)]), interactions: [], now: NOW + 1000 });
    expect(m2.tasks.get("old-solo")).toBe(m1.tasks.get("old-solo"));
    expect(m2.tasks.get("old-goal")).toBe(m1.tasks.get("old-goal"));
    expect(m2.tasks.get("old-goal")?.group?.done).toBe(1);
    expect(m2.tasks.get("live")?.movedAt).toBeGreaterThan(m1.tasks.get("live")!.movedAt);
    expect(ids(m2.done)).toEqual(["today-done"]);
    // Crossing midnight drops yesterday's "today-done" out of m.done.
    const nextDay = missionOf({ loaded: true, todos: list, needsYou: { actions: [], entries: ENTRIES }, lookup: makeSessionLookup([session("a", 1)]), interactions: [], now: NOW + 24 * 3600_000 });
    expect(ids(nextDay.done)).toEqual([]);
  });

  it("preserves group roll-up when a settled-done goal enters asking via an external decision", () => {
    const oldDone = at(60 * 48);
    const list: Todo[] = [
      todo("old-goal", { done_at: oldDone, view: view("done") }),
      todo("old-step", { part_of: "old-goal", done_at: oldDone, view: view("done") }),
    ];
    const decision: OwnerAction = {
      kind: "decision", id: "dec-old-goal", revision: "r1",
      decision: { id: "dec-old-goal", source: "example", dedupe_key: "k", state: "pending", resume_policy: "auto", todo_id: "old-goal", state_hash: "r1", created_at: at(1), updated_at: at(1), card: { title: "Reopen?", actions: [] } },
    };
    const m = missionOf({ loaded: true, todos: list, needsYou: { actions: [decision], entries: ENTRIES }, lookup: makeSessionLookup([]), interactions: [], now: NOW });
    expect(m.tasks.get("old-goal")?.asking).toBe(true);
    expect(m.tasks.get("old-goal")?.group).toMatchObject({ done: 1, total: 1 });
  });
});
