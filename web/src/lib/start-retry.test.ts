import { describe, expect, it } from "vitest";
import type { TaskPlan } from "./feed";
import { planTaskOf } from "./start-retry";
import type { Todo } from "./todos";

describe("a failed start's next steps", () => {

  it("finds the plan that took over an existing to-do", () => {
    const task = { title: "t", prompt: "p", machine: "box", cwd: "/w", todo_id: "t1", error: "x" };
    // a to-do a plan took over through todo_id has no plan id: the plan that holds it is found all the same
    const todo: Todo = { id: "t1", title: "t", created_at: "2026-11-04T10:00:00Z", updated_at: "2026-11-04T10:00:00Z", origin: "c1", agents: [] };
    const plans: Record<string, TaskPlan> = { p1: { id: "p1", conversation: "c1", state: "started", tasks: [task] } };
    expect(planTaskOf(todo, plans)).toBe(task);
    expect(planTaskOf(todo, { p1: { ...plans.p1, state: "dismissed" } })).toBeUndefined();
  });
});
