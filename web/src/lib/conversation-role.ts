// What a conversation is, decided here and nowhere else. A route, a panel or a cached first page only names a
// conversation (machine and session); it never says what kind it opened. Main is the one the hub names, before its
// answer the one this browser cached. Everything else is read off the session's own row.
import { mainConversationMachine, readFeedCache } from "./feed-cache";
import { chosenManager } from "./manager-choice";
import type { State } from "./store-state";
import { isSupervisorChatSession } from "./todo-members";
import type { AssistantInfo, Session } from "./types";

/**
 * `main`: Persona's main conversation. `assistant`: another Persona conversation (a former Main). `supervisor`: a
 * to-do's supervisor Agent. `agent`: any other Agent. While the page loads, `persona`: a Persona conversation, with no
 * word yet on which one is Main, and `unresolved`: nothing is known of it. Neither draws what only one kind has.
 */
export type ConversationRole = "main" | "assistant" | "supervisor" | "agent" | "persona" | "unresolved";

/** Persona's main conversation and the computer it runs on (absent while no answer names one). */
export function mainConversation(assistant: AssistantInfo | null): { mid?: string; sid: string } | undefined {
  if (assistant) return assistant.main ? { mid: mainConversationMachine(assistant), sid: assistant.main } : undefined;
  const page = readFeedCache();
  return page && (page.manager ?? "") === (chosenManager() ?? "") ? { mid: page.machineID, sid: page.sessionID } : undefined;
}

/** Whether session `sid` is Main. A view asks here instead of comparing ids (web/scripts/dependency-graph.mjs checks it). */
export const isMainSession = (assistant: AssistantInfo | null, sid: string | undefined) =>
  sid !== undefined && mainConversation(assistant)?.sid === sid;

export function conversationRole(state: Pick<State, "assistant" | "todos">, mid: string, sid: string,
  row: Pick<Session, "assistant" | "todo_role"> | null | undefined): ConversationRole {
  const main = mainConversation(state.assistant);
  if (main?.sid === sid && (main.mid ?? mid) === mid) return "main";
  if (row?.assistant) return state.assistant ? "assistant" : "persona";
  if (isSupervisorChatSession(row, state.todos, mid, sid)) return "supervisor";
  return row || state.assistant ? "agent" : "unresolved";
}

/** An Agent's own chat, with an Agent's controls: not a Persona conversation. */
export const isAgentRole = (role: ConversationRole) => role !== "main" && role !== "assistant" && role !== "persona";
