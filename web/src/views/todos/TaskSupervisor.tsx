import type { ReactNode } from "react";
import { t } from "../../i18n";
import { agentKey } from "../../lib/agent-role";
import { useAgentTitle } from "../../lib/agent-title";
import { useAssistantName } from "../../lib/assistant-identity";
import { assignedChecker, sameChecker, type Checker, type GoalCheck } from "../../lib/goal-check";
import { openAgentBeside, showMain } from "../../lib/handoff";
import { href, onLinkClick } from "../../lib/router";
import { useStore } from "../../lib/store";
import type { TaskTeam } from "../../lib/task-tree";
import { timeMs } from "../../lib/times";
import { handedIn, sideConversationRoute } from "../../lib/todo-supervisor";
import type { Todo } from "../../lib/todos";
import { usageLimitClock } from "../../lib/usage-limit";
import { dots } from "../../lib/waits";

export function useCheckerName({ agent, conversation }: Checker) {
  const main = useAssistantName();
  const title = useAgentTitle(agent?.machine_id, agent?.session_id ?? "");
  if (agent) return title || agent.title || t("todos.verdict_by_agent");
  return conversation?.is_main ? main : conversation?.title || t("todos.verdict_by_persona");
}

/** The same assignment drives the tree, live status and the link inside the disclosure. */
export function useTaskSupervisor(todo: Todo, todos: readonly Todo[], group: boolean, goal: GoalCheck | undefined, team: TaskTeam, now: number) {
  const assistant = useStore((s) => s.assistant);
  const assigned = assignedChecker(todo, assistant, goal);
  const parent = !group && todo.part_of && todos.find((p) => p.id === todo.part_of && p.id !== todo.id);
  const shared = !!parent && sameChecker(assigned, assignedChecker(parent, assistant));
  const sup = todo.supervision, verdict = todo.supervision_log?.verdict;
  const agent = todo.done_at && !shared ? team.checks?.agent ?? assigned.agent : assigned.agent;
  const conversation = todo.done_at && !shared ? verdict?.by.conversation ?? assigned.conversation : assigned.conversation;
  const name = useCheckerName({ agent, conversation });
  const checking = !todo.done_at && (team.checks?.at === "works" || !!sup?.run_started_at);
  const next = !todo.done_at && sup?.next_check_at && timeMs(sup.next_check_at) > now
    ? t("todos.next_check", { time: usageLimitClock(sup.next_check_at, now) }) : undefined;
  const closing = sup?.state === "ready_for_main_closeout";
  const status = todo.done_at ? verdict?.by.kind === "hub" ? t("todos.verdict_by_hub")
    : verdict?.final && verdict.kind === "verified" ? t("todos.verdict_accepted") : t("todos.verdict_closed")
    : closing ? t(conversation?.is_main ? "todos.verdict_closeout" : "todos.verdict_closeout_ready")
    : checking ? t("todos.verdict_now") : handedIn(todo) ? t("todos.verdict_handed_in") : undefined;
  const scope = goal?.count ? t("todos.verdict_parts", { count: goal.count })
    : todo.part_of ? t("todos.supervises_subtask") : t("cockpit.role_supervisor");
  const meta = dots(status || scope, next);
  return { agent, conversation, name, shared, checking, next, status, meta, closing };
}

export type TaskSupervisor = ReturnType<typeof useTaskSupervisor>;

export function SupervisorLink({ supervisor, children, className, current, title }: {
  supervisor: TaskSupervisor; children: ReactNode; className: string; current?: boolean; title?: string;
}) {
  const { agent, conversation } = supervisor;
  const to = !agent && sideConversationRoute(conversation);
  const onOpen = agent ? () => openAgentBeside(agent.machine_id, agent.session_id) : conversation?.is_main ? showMain : undefined;
  const attrs = {
    className, title, "aria-current": current || undefined,
    "data-supervisor": agent ? agentKey(agent) : conversation?.is_main ? "main" : conversation?.conversation_id ?? "",
    "data-rail-stop": to || onOpen ? "" : undefined,
  };
  if (to) return <a {...attrs} href={href(to)} onClick={(e) => onLinkClick(e, to)}>{children}</a>;
  if (onOpen) return <button type="button" {...attrs} onClick={onOpen}>{children}</button>;
  return <div {...attrs}>{children}</div>;
}
