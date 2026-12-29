// Who has a task that has begun, and what a goal's parts are at. The words and the drawing are views/cockpit/BatonLine.tsx.
import { describe, expect, it } from "vitest";
import { todoView } from "../test-support/todo-view";
import { batonOf, partsOf, type Baton } from "./baton";
import { rowAlone, taskLook, type MissionRow } from "./mission";
import type { Todo, TodoAgent } from "./todos";
import type { Session } from "./types";

const NOW = Date.parse("2026-12-25T04:00:00Z"), at = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
const agent = (id: string, patch: Partial<TodoAgent> = {}) => ({ machine_id: "box", session_id: id, linked_at: at(100), ...patch }) as TodoAgent;
const work = agent("work"), lead = agent("lead", { source: "leader" });
const task = (patch: Partial<Todo> = {}): Todo => ({ id: "t", title: "Export", created_at: at(200), updated_at: at(1), view: todoView("agent_running"), agents: [work], ...patch }) as Todo;
const sup = (patch: object) => ({ supervision: { supervisor: "main", ...patch } }) as Partial<Todo>;
const lookup = (_: string, id: string) => ({ session_id: id, machine_id: "box", state: "working", updated_at: at(3) }) as Session;
const read = (todo: Todo, patch: Partial<MissionRow> = {}): [Baton | undefined, string] => {
  const row = { ...rowAlone(todo, lookup, NOW), ...patch }, { state } = taskLook(row, true);
  return [batonOf(row, [todo]), state];
};
const who = (side: Baton["works"] | "main") => side === "main" ? side : side?.session_id;

describe("the baton", () => {
  it.each<[string, Todo, Partial<MissionRow>, [Baton["has"], string | undefined, string | undefined, boolean, string]]>([
    ["is the worker's while it builds, whoever checks it waiting", task(sup({ state: "" })), {}, ["works", "work", "main", true, "live"]],
    ["is the worker's alone where nobody checks", task(), {}, ["works", "work", undefined, true, "live"]],
    ["comes back with what was sent back", task({ agents: [work, lead], ...sup({ supervisor: "box/lead", state: "rework", round: 1 }) }), {}, ["works", "work", "lead", true, "live"]],
    ["is Main's once the work is in, and Main is not at it yet", task({ view: todoView("finished_unseen"), ...sup({ state: "pending_review", pending_since: at(2) }) }), {}, ["checks", "work", "main", false, "handed"]],
    ["is Main's, who is at it", task({ view: todoView("finished_unseen"), ...sup({ state: "pending_review", pending_since: at(2), run_started_at: at(1) }) }), {}, ["checks", "work", "main", true, "handed"]],
    ["is its supervisor Agent's while that checks", task({ view: todoView("finished_unseen", { next_actor: "supervisor" }), agents: [work, lead], ...sup({ supervisor: "box/lead", state: "pending_review", run_started_at: at(1) }) }), {}, ["checks", "work", "lead", true, "handed"]],
    ["is Main's to close what an Agent has checked", task({ view: todoView("finished_unseen"), agents: [work, lead], ...sup({ supervisor: "box/lead", state: "ready_for_main_closeout" }) }), {}, ["checks", "work", "main", false, "handed"]],
    ["is Main's where it sees to a start that failed", task({ agents: [], start_error: "No launcher", view: todoView("persona_working", { next_actor: "main" }) }), {}, ["checks", undefined, "main", false, "handed"]],
    ["is the owner's while they are asked", task({ view: todoView("agent_asks"), ...sup({ state: "" }) }), { asking: true }, ["owner", "work", "main", false, "needs"]],
    ["is somebody's outside", task({ view: todoView("parked", { next_actor: "external", gate: { label: "Approval" } }) }), {}, ["outside", "work", undefined, false, "waits"]],
    ["is nobody's while a timer holds it", task({ view: todoView("timer") }), {}, ["nobody", "work", undefined, false, "waits"]],
  ])("%s", (_, todo, patch, want) => {
    const [baton, state] = read(todo, patch);
    expect([baton?.has, who(baton?.works), who(baton?.checks), baton?.turns, state]).toEqual(want);
  });

  it.each([
    ["supervisor", "checks", "lead"],
    ["main", "checks", "main"],
    ["owner", "owner", "lead"],
    ["external", "outside", "lead"],
  ] as const)("follows the pushed %s move while the worker row still looks live", (next_actor, has, checker) => {
    const [baton] = read(task({ agents: [work, lead], ...sup({ supervisor: "box/lead" }), view: todoView("finished_unseen", { next_actor }) }));
    expect([baton?.has, who(baton?.checks)]).toEqual([has, checker]);
  });

  it("has been theirs since the work was handed in, and since it was checked for whoever closes it", () => {
    expect(read(task({ view: todoView("finished_unseen"), ...sup({ state: "pending_review", pending_since: at(2) }) }))[0]!.since).toBe(Date.parse(at(2)));
    expect(read(task({ view: todoView("finished_unseen"), ...sup({ state: "ready_for_main_closeout", reviews: [{ at: at(5), verdict: "ready_for_main_closeout" }] }) }))[0]!.since).toBe(Date.parse(at(5)));
  });

  it("is on no line of a task that has not begun, is over, has parts, or rests with nobody on it", () => {
    const parts = { children: [], agents: [], total: 1, needs: 0, running: 1, waiting: 0, done: 0, asks: false };
    expect([read(task({ agents: [], view: todoView("rest"), launch_state: "queued" })), read(task({ done_at: at(1), view: todoView("completed") })), read(task(), { group: parts }), read(task({ agents: [], view: todoView("rest") }))].map(([baton]) => baton))
      .toEqual([undefined, undefined, undefined, undefined]);
  });
});

it("counts each part of a goal once, by whoever has it, and none that was called off", () => {
  const parts: [string, Partial<Todo>, Partial<MissionRow>?][] = [
    ["over", { done_at: at(9), view: todoView("completed") }], ["called off", { done_at: at(9), cancelled_at: at(9), view: todoView("canceled") }], ["at work", {}], ["being checked", sup({ state: "pending_review" })],
    ["asks", {}, { asking: true }], ["cannot go on", {}, { failed: true }], ["waits", { view: todoView("parked", { next_actor: "external", gate: { label: "CI" } }) }], ["not begun", { agents: [], launch_state: "queued", view: todoView("rest") }]];
  const todos = parts.map(([id, patch]) => task({ id, ...patch }));
  const tasks = new Map(todos.map((todo, i) => [todo.id, { ...rowAlone(todo, lookup, NOW), ...parts[i][2] }]));
  const goal = { ...rowAlone(task({ id: "goal" }), lookup, NOW), group: { children: todos, agents: [], total: 7, needs: 1, running: 2, waiting: 3, done: 1, asks: true } } as MissionRow;
  expect(partsOf(goal, tasks, true)).toEqual({ done: 1, live: 2, needs: 1, failed: 1, waits: 2 });
});
