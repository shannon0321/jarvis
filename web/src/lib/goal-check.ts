// One current assignment for the goal's root, its branches and a worker opened directly.
import { agentKey } from "./agent-role";
import { ancestorsOf, descendantsOf } from "./todo-parts";
import { parseSupervisorRef, supervisingConversation, supervisorOf } from "./todo-supervisor";
import type { TodoRunRef } from "./todo-view-wire";
import { isCancelled, type Todo, type TodoAgent } from "./todos";
import type { AssistantInfo, TodoConversationRef } from "./types";

export interface Checker { agent?: TodoRunRef & Pick<TodoAgent, "agent" | "cwd">; conversation?: TodoConversationRef }
export interface GoalCheck extends Checker { count: number }

/** During closeout the conversation is the acceptance target. The assigned agent still checks the work. */
export function assignedChecker(todo: Todo, assistant: AssistantInfo | null): Checker {
  return {
    agent: supervisorOf(todo) ?? parseSupervisorRef(todo.supervision?.supervisor),
    conversation: supervisingConversation(todo, assistant),
  };
}

export function sameChecker(a: Checker, b: Checker): boolean {
  if (a.agent || b.agent) return !!a.agent && !!b.agent && agentKey(a.agent) === agentKey(b.agent);
  return !!a.conversation?.conversation_id && a.conversation.conversation_id === b.conversation?.conversation_id;
}

/** A grouping task without an assignment can share its goal's agent or its open parts' conversation. */
export function goalCheck(todo: Todo, todos: readonly Todo[], assistant: AssistantInfo | null = null): GoalCheck | undefined {
  if (todo.done_at) return undefined;
  const under = descendantsOf(todo.id, todos).filter((part) => !isCancelled(part));
  const topics = new Set(under.map((part) => part.part_of));
  const open = under.filter((part) => !part.done_at && !topics.has(part.id)).map((part) => assignedChecker(part, assistant));
  const checker = assignedChecker(todo, assistant);
  if (!checker.agent && !checker.conversation && !todo.supervision?.supervisor) {
    checker.agent = ancestorsOf(todo, todos).filter((goal) => !goal.done_at).map(supervisorOf)
      .find((agent) => agent && open.some((part) => sameChecker({ agent }, part)));
    if (!checker.agent) {
      const chats = open.filter((c) => !c.agent && c.conversation);
      if (chats.length && chats.every((c) => sameChecker(chats[0], c))) checker.conversation = chats[0].conversation;
    }
  }
  const count = open.filter((part) => sameChecker(checker, part)).length;
  return { ...checker, count };
}
