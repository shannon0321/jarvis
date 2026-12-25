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
