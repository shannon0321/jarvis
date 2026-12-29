// The checker of a goal and the open subtasks assigned to that checker.
import { agentKey } from "./agent-role";
import { ancestorsOf, descendantsOf } from "./todo-parts";
import { parseSupervisorRef, supervisingConversation, supervisorOf } from "./todo-supervisor";
import type { TodoRunRef } from "./todo-view-wire";
import { isCancelled, type Todo, type TodoAgent } from "./todos";
import type { AssistantInfo, TodoConversationRef } from "./types";

export interface GoalCheck { lead?: TodoAgent; conversation?: TodoConversationRef; count: number }

export function goalCheck(todo: Todo, todos: readonly Todo[], assistant: AssistantInfo | null = null): GoalCheck | undefined {
  if (todo.done_at) return undefined;
  const under = descendantsOf(todo.id, todos).filter((part) => !isCancelled(part));
  const topics = new Set(under.map((part) => part.part_of));
  const lead = supervisorOf(todo) ?? ancestorsOf(todo, todos).filter((goal) => !goal.done_at).map(supervisorOf)
    .find((agent) => agent && under.some((part) => part.supervision?.supervisor === agentKey(agent)));
  const ref = lead && agentKey(lead);
  const open = under.filter((part) => !part.done_at && !topics.has(part.id) && part.supervision?.supervisor);
  if (lead) return { lead, count: open.filter((part) => part.supervision?.supervisor === ref).length };

  const chats = open.filter((part) => !parseSupervisorRef(part.supervision?.supervisor));
  const first = chats[0];
  const conversation = supervisingConversation(todo, assistant) ?? (first && chats.every((part) =>
    part.supervision!.supervisor === first.supervision!.supervisor) ? supervisingConversation(first, assistant) : undefined);
  const count = conversation ? chats.filter((part) => part.supervision!.supervisor === conversation.conversation_id).length : chats.length;
  return count ? { lead, conversation, count } : undefined;
}

export interface Checker { agent?: TodoRunRef & Pick<TodoAgent, "agent" | "cwd">; conversation?: TodoConversationRef }

/** Current assignment only. An acceptance can belong to a different session after a handoff. */
export function assignedChecker(todo: Todo, assistant: AssistantInfo | null, goal?: GoalCheck): Checker {
  const agent = goal?.lead ?? supervisorOf(todo);
  const conversation = supervisingConversation(todo, assistant) ?? goal?.conversation;
  return { agent: agent ?? (!conversation ? parseSupervisorRef(todo.supervision?.supervisor) : undefined), conversation };
}

export function sameChecker(a: Checker, b: Checker): boolean {
  if (a.agent || b.agent) return !!a.agent && !!b.agent && agentKey(a.agent) === agentKey(b.agent);
  return !!a.conversation?.conversation_id && a.conversation.conversation_id === b.conversation?.conversation_id;
}
