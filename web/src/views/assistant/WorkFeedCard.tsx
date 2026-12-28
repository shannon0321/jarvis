import { useFeed, type TaskPlan } from "../../lib/feed";
import type { WorkOperation } from "../../lib/work-operation";
import { useStoreRows } from "./use-store-rows";
import type { Todo } from "../../lib/todos";
import { feedWake, HandoffCards, taskHandoffs } from "./Handoff";

/** A started plan's tasks in the conversation (#3700, #5096): a hand-off card for each Agent they started (one per task
 *  while its Agent is starting, or says why it did not start), in plan order. */
function PlanHandoffs({ plan }: { plan: TaskPlan }) {
  const plans = useFeed((s) => s.plans);
  const handoffs = useStoreRows((s) =>
    plan.tasks.flatMap((task, i) => {
      const id = planTaskTodo(plan, i, s.todos);
      // a later plan that continued the to-do holds it now; this plan's todo_id was cleared then (tasks_start.go)
      const superseded = Boolean(id && !task.todo_id && Object.values(plans).some((p) => p.id !== plan.id && p.tasks.some((x) => x.todo_id === id)));
      return taskHandoffs(id ? s.todos.find((x) => x.id === id) : undefined, { key: `${plan.id}/${i}`, title: task.title, preview: task.prompt, error: task.error, todoId: id, targets: task.started_agents, superseded, task }, feedWake(task.wake), plans, s.todosLoaded, s.todos);
    }),
  );
  return <HandoffCards handoffs={handoffs} />;
}

/** The to-do plan task i ran on: its todo_id, or, once a later plan continued that to-do and cleared it (#11854), the
 *  one it continued or reused, else the one only this task can have made (the to-do keeps the plan it came from). A
 *  task that failed to start keeps none: its card says why. */
function planTaskTodo(plan: TaskPlan, i: number, todos: Todo[]): string | undefined {
  const task = plan.tasks[i];
  if (!task) return undefined;
  if (task.todo_id) return task.todo_id;
  if (task.error || plan.state !== "started") return undefined;
  if (task.reuse_todo) return task.reuse_todo;
  const bare = plan.tasks.filter((x) => !x.todo_id && !x.error && !x.reuse_todo);
  const held = new Set(plan.tasks.map((x) => x.todo_id || x.reuse_todo).filter(Boolean));
  const made = todos.filter((x) => x.plan_id === plan.id && !held.has(x.id));
  return bare.length === 1 && made.length === 1 ? made[0]!.id : undefined;
}

/** A task the conversation dispatched on its own (an Agent it started), or one made of an Agent already running
 *  (`body.wake` "active": agent_send with a task): its Agents' hand-off cards. */
function TaskHandoffs({ operation }: { operation: Extract<WorkOperation, { card: "handoff" }> }) {
  const plans = useFeed((s) => s.plans);
  const { id, todoId, preview } = operation;
  const wake = feedWake(operation.wake);
  const handoffs = useStoreRows((s) => todoId ? taskHandoffs(s.todos.find((x) => x.id === todoId),
    { key: id, title: "", todoId, preview, targets: operation.targets }, wake, plans, s.todosLoaded, s.todos) : []);
  return <HandoffCards handoffs={handoffs} />;
}

export function WorkFeedCard({ operation }: { operation: Extract<WorkOperation, { card: "handoff" }> }) {
  const { plan } = operation;
  if (!plan) return <TaskHandoffs operation={operation} />;
  return <div data-plan-id={plan.id}>{plan.state === "started" ? <PlanHandoffs plan={plan} />
    : <HandoffCards handoffs={plan.tasks.map((task, i) => ({
      key: `${plan.id}/${i}`, title: task.title, preview: task.prompt, wake: "created", ended: true,
    }))} />}</div>;
}
