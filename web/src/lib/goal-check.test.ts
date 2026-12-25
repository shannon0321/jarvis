import { expect, it } from "vitest";
import samples from "../../../spec/fixtures/wire/todos.json";
import { goalCheck } from "./goal-check";
import type { Todo } from "./todos";

// The hub's own rows (spec/fixtures/wire): a request whose supervisor Agent was chosen, one part kept by Main.
it("reads from the hub's rows who checks a goal's parts, how many, and the latest verdict on one", () => {
  const rows = (samples.find(({ name }) => name === "todo_supervisor_choice")!.input as unknown as { todos: Todo[] }).todos;
  const [goal, ...parts] = rows, check = goalCheck(goal, rows)!;
  expect([goal.supervisor_choice, parts.map((part) => part.supervisor_choice ?? "")]).toEqual(["agent", ["", "", "main"]]);
  expect([check.lead?.session_id, check.count, check.latest?.title, check.latest?.review.verdict]).toEqual(["example-supervisor", 2, "Example page", "ready_for_main_closeout"]);
  // without the Agent on it, the parts an Agent supervises are nobody's to count here, and the one Main keeps is Main's
  expect(goalCheck({ ...goal, agents: [] }, rows)).toMatchObject({ lead: undefined, count: 1 });
  expect(goalCheck({ ...goal, done_at: "2026-11-10T08:00:00Z" }, rows)).toBeUndefined();
});

it("reads a goal's topics by their parts, and names the goal's supervisor Agent on a topic it checks", () => {
  const at = "2026-11-10T08:00:00Z", lead = { machine_id: "box", session_id: "lead", linked_at: at, source: "leader" };
  const part = (id: string, parent: string, patch: Partial<Todo> = {}): Todo => ({ id, title: id, part_of: parent, created_at: at, updated_at: at, ...patch });
  const by = (supervisor: string, patch: object = {}) => ({ supervision: { supervisor, state: "", round: 0, ...patch } }) as Partial<Todo>;
  const goal = { id: "goal", title: "Release", agents: [lead], created_at: at, updated_at: at } as Todo;
  const list = [goal, part("polish", "goal", by("box/lead")), part("vc1", "polish", by("box/lead")),
    part("vc2", "polish", by("box/lead", { reviews: [{ at: "2026-11-10T09:00:00Z", verdict: "rework" }] })), part("vc3", "polish", by("main"))];
  // the topic holds parts, so it is not one of them
  expect(goalCheck(goal, list)).toMatchObject({ lead: { session_id: "lead" }, count: 2, latest: { title: "vc2" } });
  expect(goalCheck(list[1], list)).toMatchObject({ lead: { session_id: "lead" }, count: 2 });
  // a topic whose parts Main keeps is Main's, whoever supervises the goal over it
  const kept = list.map((todo) => todo.part_of === "polish" ? { ...todo, ...by("main") } : todo);
  expect(goalCheck(kept[1], kept)).toMatchObject({ lead: undefined, count: 3 });
});
