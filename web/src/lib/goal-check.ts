// Who checks a goal's subtasks, for its page's first line and the end of its row. Its own file: the list is on the first screen.
import { agentKey } from "./agent-role";
import { latestReview, type TaskReview } from "./supervision";
import { timeMs } from "./times";
import { ancestorsOf, descendantsOf } from "./todo-parts";
import { parseSupervisorRef, supervisingConversation, supervisorOf } from "./todo-supervisor";
import { isCancelled, type Todo, type TodoAgent } from "./todos";
import type { AssistantInfo, TodoConversationRef } from "./types";

/** Who checks an open goal's parts now, its supervisor Agent (`lead`) or else Main, how many of the open ones, and the latest verdict
 *  any of them has had. A topic among the parts is read by its own, and one without a supervisor Agent of its own has the goal's
 *  where that one checks them. Nothing for a goal that is over, or whose parts nobody checks and none was concluded of. */
export interface GoalCheck { lead?: TodoAgent; conversation?: TodoConversationRef; count: number; latest?: { todoId: string; title: string; review: TaskReview } }

export function goalCheck(todo: Todo, todos: readonly Todo[], assistant: AssistantInfo | null = null): GoalCheck | undefined {
  if (todo.done_at) return undefined;
  const under = descendantsOf(todo.id, todos).filter((part) => !isCancelled(part));
  const topics = new Set(under.map((part) => part.part_of));
  const lead = supervisorOf(todo) ?? ancestorsOf(todo, todos).filter((goal) => !goal.done_at).map(supervisorOf)
    .find((agent) => agent && under.some((part) => part.supervision?.supervisor === agentKey(agent)));
  const ref = lead && agentKey(lead);
  let count = 0, latest: GoalCheck["latest"];
  const conversations = new Map<string, TodoConversationRef | undefined>();
  for (const part of under) {
    const by = part.supervision?.supervisor, review = latestReview(part.supervision);
    if (!part.done_at && by && !topics.has(part.id) && (ref ? by === ref : !parseSupervisorRef(by))) {
      count++;
      if (!ref && !conversations.has(by)) conversations.set(by, supervisingConversation(part, assistant));
    }
    if (review && timeMs(review.at) > timeMs(latest?.review.at)) latest = { todoId: part.id, title: part.title, review };
  }
  return count || latest ? { lead, count, latest, conversation: conversations.size === 1 ? conversations.values().next().value : undefined } : undefined;
}
