import { t } from "../i18n";
import { foldedState } from "./child-sessions";
import { sessionCard } from "./folded-rows";
import { sessionTitle } from "./format";
import { parkedLine } from "./supervision";
import { stepsWords } from "./todo-steps";
import { interruption, mostUrgentAgent, orphanedLine, stalledLine, todoLaunchState, todoLook, todoStatus, type SessionLookup, type Todo, type TodoStatus } from "./todos";
import type { Interaction } from "./types";
import { usageLimitLabel } from "./usage-limit";

/** A task's state by itself, in words, with its steps. */
export function todoPresentation(todo: Todo, lookup: SessionLookup) {
  const status = todoStatus(todo, lookup);
  const launch = status === "not_started" ? todoLaunchState(todo) : undefined;
  const steps = launch ? undefined : stepsWords(todo, status);
  return { status, launch, label: steps?.label ?? todoLook(todo, status).label, stepProgress: steps?.after, stepTail: steps?.tail };
}

/** That state, and in a line (`said`) what there is to say of it: that nothing moves it any more (`stalled`, Pillar 4) or
 *  nobody works on it (#3618), that its supervisor passed it on, that its Agent asks something or what it does, until when it is
 *  put off. Never a piece of what an Agent said, reported or asks: that is in its conversation, and a question on its card. */
export function taskLine(todo: Todo, lookup: SessionLookup, interactions: Interaction[]): { status: TodoStatus; label: string; stalled: boolean; said: string } {
  const { status, label } = todoPresentation(todo, lookup);
  const stall = stalledLine(todo, status);
  const lost = stall ?? (status !== "needs_you" ? orphanedLine(todo) : undefined);
  const escalation = !todo.done_at && status !== "needs_you" ? todo.supervision?.escalation : undefined;
  const said = lost ? join(lost.lead, lost.reason) : escalation ? t("todos.escalation_lead")
    : agentLine(todo, status, lookup, interactions) || !todo.done_at && parkedLine(todo) || "";
  return { status, label, stalled: Boolean(stall), said };
}

const join = (lead: string, text: string) => [lead, text].filter(Boolean).join(/[：:]\s*$/.test(lead) ? "" : " · ");

/** That its most pressing Agent asks something, else the step it is at, or why its turn broke off. */
function agentLine(todo: Todo, status: TodoStatus, lookup: SessionLookup, interactions: Interaction[]): string {
  const urgent = mostUrgentAgent(todo, lookup);
  if (todo.done_at || !urgent?.session) return "";
  const { agent, session } = urgent;
  const limit = status === "usage_limit" ? usageLimitLabel(session) : undefined;
  if (limit) return limit;
  // its own card, else one of its child sessions' (#5120: their cards wait on its page)
  const kind = urgent.status === "needs_you" ? sessionCard(interactions, agent.machine_id, agent.session_id)?.kind : undefined;
  if (kind) return t("todos.urgent_line", { name: sessionTitle(session), kicker: t(kind === "permission" ? "todos.kicker_permission" : kind === "screen" ? "todos.kicker_screen" : kind === "elicitation" ? "todos.kicker_elicitation" : "todos.kicker_question") });
  return foldedState(session) === "working" && session.activity?.trim() || interruption(session)?.reason || "";
}
