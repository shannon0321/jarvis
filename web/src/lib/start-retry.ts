import { type PlanTask, type TaskPlan } from "./feed";
import type { Todo } from "./todos";

/** The plan task a to-do runs as: its plan's (`plan_id`), else the plan that took it over through todo_id (a to-do
 *  such a plan runs keeps no `plan_id`, #8770); undefined while no plan the page has holds it. A failed start's carries
 *  why (`error_code`, `error_args`) and the launchers it may start with instead (`retry_with`). */
export function planTaskOf(todo: Todo, plans: Record<string, TaskPlan>): PlanTask | undefined {
  const own = todo.plan_id ? plans[todo.plan_id]?.tasks.find((t) => t.todo_id === todo.id) : undefined;
  if (own) return own;
  for (const p of Object.values(plans)) {
    if (p.state === "dismissed") continue;
    const task = p.tasks.find((t) => t.todo_id === todo.id);
    if (task) return task;
  }
  return undefined;
}
