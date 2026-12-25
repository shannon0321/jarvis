// Who checks a goal's subtasks, for its page's first line and the end of its row. Its own file: the list is on the first screen.
import { agentKey } from "./agent-role";
import { latestReview, type TaskReview } from "./supervision";
import { timeMs } from "./times";
import { parseSupervisorRef, supervisorOf } from "./todo-supervisor";
import { isCancelled, type Todo, type TodoAgent } from "./todos";

/** Who checks an open goal's parts now, its supervisor Agent (`lead`) or else Main, how many of the open ones, and the latest verdict
 *  any of them has had. Nothing for a goal that is over, or whose parts nobody checks and none was concluded of. */
export interface GoalCheck { lead?: TodoAgent; count: number; latest?: { todoId: string; title: string; review: TaskReview } }

export function goalCheck(todo: Todo, todos: readonly Todo[]): GoalCheck | undefined {
  if (todo.done_at) return undefined;
  const lead = supervisorOf(todo), ref = lead && agentKey(lead);
  let count = 0, latest: GoalCheck["latest"];
  for (const part of todos) {
    if (part.part_of !== todo.id || isCancelled(part)) continue;
    const by = part.supervision?.supervisor, review = latestReview(part.supervision);
    if (!part.done_at && by && (ref ? by === ref : !parseSupervisorRef(by))) count++;
    if (review && timeMs(review.at) > timeMs(latest?.review.at)) latest = { todoId: part.id, title: part.title, review };
  }
  return count || latest ? { lead, count, latest } : undefined;
}
