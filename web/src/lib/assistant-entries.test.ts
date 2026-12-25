import { describe, expect, it } from "vitest";
import fixture from "../../../spec/fixtures/entries/cases.json";
import views from "../../../spec/fixtures/todo-view/todo_view.json";
import { assistantEntries } from "./assistant-entries";
import type { TodoSummary } from "./todo-view-wire";
import type { Todo } from "./todos";
import type { Interaction, Session } from "./types";
import { todoView } from "../test-support/todo-view";

// Go reads the same cases for actor projection. The web takes two lists from them: what waits for the owner, and the
// Agents at work that no task has. Where every other task stands is the mission's (lib/mission.ts).
describe("what waits for the owner, and the Agents of no task (spec/fixtures/entries)", () => {
  // tied to neither of its tasks, an Agent asks under the older one: the web does not read a plan's order
  const OLDER: Record<string, string[]> = { shared_agent_untied_asks_under_its_first_plan_task: ["task:t-alpha"] };
  for (const c of fixture.cases.filter(({ input }) => input.conversation === input.main)) {
    it(c.name, () => {
      const input = c.input as unknown as { now: string; todos: Todo[]; sessions: Session[]; interactions: Interaction[] };
      const got = assistantEntries({ ...input, now: Date.parse(input.now) });
      // older fixture rows still file message drafts, reviews and waits outside with the owner
      const { needs_you, running, web_review = [], web_parked = [] } = c.expected as { needs_you: string[]; running: string[]; web_review?: string[]; web_parked?: string[] };
      const asks = needs_you.filter((key) => !web_review.includes(key) && !web_parked.includes(key) && !key.startsWith("message:"));
      const agents = got.agents.map((s) => `agent:${s.machine_id}/${s.session_id}`);
      expect(got.needsYou.map((item) => item.key)).toEqual(OLDER[c.name] ?? asks);
      expect(agents).toEqual(running.filter((key) => key.startsWith("agent:")));
      // no Agent of an open task stands on its own as well
      const taskAgents = new Set(input.todos.filter((todo) => !todo.done_at)
        .flatMap((todo) => (todo.agents ?? []).filter((a) => !a.released_at).map((a) => `agent:${a.machine_id}/${a.session_id}`)));
      expect([...agents, ...got.needsYou.map((item) => item.key)].filter((key) => taskAgents.has(key))).toEqual([]);
    });
  }
});

describe("a subtask that did not start, or was cut off", () => {
  // the manager's own row for the parent: its subtask leads it, with the words and the ask of the subtask
  const { input, expected } = views.cases.find(({ name }) => name === "retry_is_safe")! as unknown as { input: { now: string; todo: Todo; steps: Todo[] }; expected: { view: TodoSummary } };
  it.each(["failed_start", "interrupted"] as const)("is asked about once, on the subtask: %s", (reason) => {
    const parent = { ...input.todo, view: { ...expected.view, reason } }, [step] = input.steps;
    const todos = [parent, { ...step, view: todoView(reason, { since: expected.view.since, asks: [{ id: "todo:retry@1", kind: "retry" }] as never }) }];
    expect(assistantEntries({ todos, sessions: [], interactions: [], now: Date.parse(input.now) }).needsYou.map(({ key }) => key)).toEqual([`task:${step.id}`]);
  });
});

describe("a parked external event linked to an existing owner prompt (#10527)", () => {
  const at = "2026-11-10T08:00:00Z";
  const interactionID = "ix_read_only_permission";
  const prompt: Interaction = {
    id: interactionID, machine_id: "box", session_id: "s1", kind: "question", created_at: at,
    questions: [{ question: "Allow read-only access to the connector?", options: [{ label: "Allow read-only" }, { label: "Later", action: "defer" }] }],
    delegate: { what: "Read-only connector preflight", deadline: "2026-11-10T14:00:00Z" },
  } as Interaction;
  const idle: Session = { machine_id: "box", session_id: "s1", title: "Connector worker", state: "idle", status: "idle", updated_at: at } as Session;
  const asked = todoView("agent_asks", { asks: [{ id: "run:box/s1", kind: "question", home: "run", interaction: interactionID }] });
  const waits = todoView("someone_else", { gate: { summary: "The owner's read-only decision", until: "2026-11-14T09:00:00Z" } });
  const todo = (id: string | undefined, released = true, view = id === interactionID ? asked : waits): Todo => ({
    view, id: "todo_1", title: "Check the connector", origin: "main", created_at: at, updated_at: at,
    agents: [{ machine_id: "box", session_id: "s1", linked_at: at, ...(released ? { released_at: "2026-11-10T08:30:00Z" } : {}) }],
    supervision: {
      supervisor: "main", state: "parked",
      parked: {
        reason: "The connector preflight needs the owner's read-only decision", until: "2026-11-14T09:00:00Z", waiting_on: "external_event", count: 1,
        evidence: { kind: "external_event", target: "Read-only connector preflight", url: "https://example.test/connector/permissions/4", wake: "The owner answers the existing prompt", ...(id ? { interaction_id: id } : {}) },
      },
    },
  } as unknown as Todo);
  const now = Date.parse("2026-11-10T09:00:00Z");
  const entries = (td: Todo, interactions: Interaction[]) => assistantEntries({ todos: [td], sessions: [idle], interactions, now });

  it("shows the exact pending prompt once after its worker is released, without duplicating an active worker's card", () => {
    const got = entries(todo(interactionID), [prompt]);
    expect(got.needsYou).toHaveLength(1);
    expect(got.needsYou[0]).toMatchObject({ kind: "task", key: "task:todo_1", asks: [prompt] });
    // The existing active-agent path and the explicit link must not put the same prompt on two rows or twice on one row.
    const active = entries(todo(interactionID, false), [prompt]);
    expect(active.needsYou).toHaveLength(1);
    expect(active.needsYou[0]).toMatchObject({ kind: "task", key: "task:todo_1", asks: [prompt] });
  });

  it("keeps one home when a released linked task shares its worker with a tied active task", () => {
    const linked = todo(interactionID, true, waits); // the manager gives the card to the task its session is tied to
    const other = { ...todo(undefined, false, asked), id: "todo_2", title: "Other task" };
    const tied = { ...idle, state: "needs_you", todo: { id: "todo_2", title: "Other task" } } as Session;
    const got = assistantEntries({ todos: [linked, other], sessions: [tied], interactions: [prompt], now });
    expect(got.needsYou).toHaveLength(1);
    expect(got.needsYou[0]).toMatchObject({ kind: "task", key: "task:todo_2", asks: [prompt] });
  });

  it("asks nothing for an active worker whose linked interaction resolved while its session is stale", () => {
    const stale = { ...idle, state: "needs_you", status: "blocked", work: { phase: "blocked", interaction_id: interactionID } } as Session;
    const input = { todos: [todo(interactionID, false, waits)], sessions: [stale], interactions: [] as Interaction[], now };
    expect(assistantEntries(input).needsYou).toEqual([]);

    // A different current card is still real owner input, not the resolved one.
    const newer = { ...prompt, id: "ix_new" };
    const next = assistantEntries({ ...input, sessions: [{ ...stale, work: { phase: "blocked", interaction_id: "ix_new" } }], interactions: [newer] });
    expect(next.needsYou).toHaveLength(1);
    expect(next.needsYou[0]).toMatchObject({ kind: "task", key: "task:todo_1", asks: [newer] });
  });

  it.each([
    ["no interaction is linked", undefined, [prompt]],
    ["the referenced interaction is unknown", "ix_not_pending", []],
    ["the referenced interaction is resolved", interactionID, []],
    ["the pending interaction belongs to another worker", interactionID, [{ ...prompt, session_id: "another-worker" }]],
  ])("asks nothing for the external wait when %s", (_name, id, interactions) => {
    expect(entries(todo(id, true, waits), interactions).needsYou).toEqual([]);
  });
});

describe("a reviewed task with an interrupted Agent", () => {
  const at = "2026-11-10T08:00:00.123456789Z";
  const todo: Todo = {
    id: "task", title: "Example rollout", origin: "main", created_at: at, updated_at: at,
    agents: [{ machine_id: "box", session_id: "worker", linked_at: at }],
    supervision: { supervisor: "main", state: "pending_review", reviews: [{ at, verdict: "needs_user", note: "Choose the rollout route." }] },
    view: todoView("interrupted", { next_actor: "main", phase: "working", section: "working" }),
  };
  const session: Session = { machine_id: "box", session_id: "worker", title: "Example Agent", cwd: "/example", state: "idle", status: "idle", updated_at: at, turn_error: "Synthetic transient error", turn_error_kind: "transient" };
  const input = { todos: [todo], sessions: [session], interactions: [] };

  it("never offers a runtime interruption for the owner to answer", () => {
    expect(assistantEntries({ ...input, todos: [{ ...todo, supervision: undefined }] }).needsYou).toEqual([]);
    expect(assistantEntries(input).needsYou).toEqual([]);
  });

  it("does not turn a stored escalation card into an owner action", () => {
    const historical = { ...todo,
      ask: { outcome: "decide", asked_at: at, verdict: "Old review" } as Todo["ask"] };
    expect(assistantEntries({ ...input, todos: [historical], sessions: [] }).needsYou).toEqual([]);
  });

  it("offers a blocked Agent only after its actionable question loads", () => {
    const blocked: Session = { ...session, state: "needs_you" };
    expect(assistantEntries({ ...input, sessions: [blocked] }).needsYou).toEqual([]);
    const interaction = { id: "question", machine_id: "box", session_id: "worker", kind: "question", created_at: at, questions: [{ question: "Which target?" }] } as Interaction;
    const got = assistantEntries({ ...input, interactions: [interaction] });
    expect(got.needsYou.map((r) => r.key)).toEqual(["task:task"]);
    expect(got.needsYou[0]).toMatchObject({ asks: [interaction] });
  });
});

// One home per request (AGENTS/design/DESIGN_SYSTEM.md 4.8): an Agent that several to-dos list asks under one of them, so
// one approval is one Needs you row and is counted once, not once for every to-do that lists the Agent.
describe("an Agent several to-dos list", () => {
  const at = "2026-11-10T08:00:00Z";
  const agent = { machine_id: "box", session_id: "tests", linked_at: at };
  const asks = todoView("agent_asks", { asks: [{ id: "run:box/tests", kind: "tool", home: "run", interaction: "perm" }] });
  const todo = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: id, origin: "main", created_at: at, updated_at: at, agents: [agent], view: asks, ...patch }) as Todo;
  const asking: Session = { machine_id: "box", session_id: "tests", title: "Network tests", cwd: "/w", state: "needs_you", status: "blocked", updated_at: at } as Session;
  const approval = { id: "perm", machine_id: "box", session_id: "tests", kind: "permission", tool_name: "Bash", created_at: at } as Interaction;
  const run = (todos: Todo[], session = asking) => assistantEntries({ todos, sessions: [session], interactions: [approval], now: Date.parse(at) });

  it("asks under the to-do the hub ties its session to; the others ask nothing", () => {
    const got = run([todo("cache"), todo("release"), todo("tests")], { ...asking, todo: { id: "release", title: "release" } });
    expect(got.needsYou.map((i) => i.key)).toEqual(["task:release"]);
  });

  it("asks under the first to-do that lists it when the hub ties it to none of them", () => {
    expect(run([todo("cache"), todo("tests")]).needsYou.map((i) => i.key)).toEqual(["task:cache"]);
  });

  it("asks nothing for a separate task with a legacy summary", () => {
    const decide = todo("todo_od_tests", { ask: { asked_at: at, outcome: "decide", verdict: "needs_user", question: "Which framework?" } });
    const got = run([todo("release"), decide], { ...asking, todo: { id: "release", title: "release" } });
    expect(got.needsYou.map((i) => i.key)).toEqual(["task:release"]);
  });
});
