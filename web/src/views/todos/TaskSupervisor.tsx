import type { ReactNode } from "react";
import { t } from "../../i18n";
import { agentKey } from "../../lib/agent-role";
import { useAgentTitle } from "../../lib/agent-title";
import { useAssistantName } from "../../lib/assistant-identity";
import { assignedChecker, goalCheck, sameChecker, type Checker } from "../../lib/goal-check";
import { jumpToSupervisionMessage, openAgentBeside } from "../../lib/handoff";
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
  return conversation?.is_main ? main : conversation?.title || t("cockpit.role_supervisor");
}

/** The same assignment drives the tree, live status and the link inside the disclosure. */
export function useTaskSupervisor(todo: Todo, todos: readonly Todo[], group: boolean, team: TaskTeam, now: number, waitUntil?: number) {
  const assistant = useStore((s) => s.assistant);
  const goal = group ? goalCheck(todo, todos, assistant) : undefined;
  const assigned = goal ?? assignedChecker(todo, assistant);
  const parent = !group && todo.part_of && todos.find((p) => p.id === todo.part_of && p.id !== todo.id);
  const above = parent && (goalCheck(parent, todos, assistant) ?? assignedChecker(parent, assistant));
  const shared = !!above && sameChecker(assigned, above);
  const sup = todo.supervision, verdict = todo.supervision_log?.verdict;
  const { agent, conversation } = todo.done_at && !assigned.agent && !assigned.conversation
    ? { agent: team.checks?.agent, conversation: verdict?.by.conversation } : assigned;
  const name = useCheckerName({ agent, conversation });
  const machineId = agent?.machine_id ?? conversation?.machine_id;
  const away = useStore((s) => s.conn !== "online" || s.machines.some((m) => m.id === machineId && m.online === false));
  const checking = !todo.done_at && (team.checks?.at === "works" || !!sup?.run_started_at);
  const checkMark: "live" | "away" | undefined = checking ? away ? "away" : "live" : undefined;
  const at = timeMs(sup?.next_check_at);
  const next = !todo.done_at && sup?.next_check_at && at > now && at !== waitUntil
    ? t("todos.next_check", { time: usageLimitClock(sup.next_check_at, now) }) : undefined;
  const closing = sup?.state === "ready_for_main_closeout";
  const status = todo.done_at ? verdict?.by.kind === "hub" ? t("todos.verdict_by_hub")
    : verdict?.final && verdict.kind === "verified" ? t("todos.verdict_accepted") : t("todos.verdict_closed")
    : closing ? t(conversation?.is_main ? "todos.verdict_closeout" : "todos.verdict_closeout_ready")
    : checkMark === "live" ? t("todos.verdict_now") : handedIn(todo) ? t("todos.verdict_handed_in") : undefined;
  const scope = goal?.count ? t("todos.verdict_parts", { count: goal.count })
    : todo.part_of ? t("todos.supervises_subtask") : t("cockpit.role_supervisor");
  const meta = dots(status || (name !== scope && scope), next);
  const openMain = conversation?.is_main ? () => jumpToSupervisionMessage(todo) : undefined;
  const canOpen = !!(agent || openMain || sideConversationRoute(conversation));
  return { agent, conversation, name, shared, checkMark, next, status, meta, closing, canOpen, openMain };
}

export type TaskSupervisor = ReturnType<typeof useTaskSupervisor>;

export function SupervisorLink({ supervisor, children, className, current, title }: {
  supervisor: TaskSupervisor; children: ReactNode; className: string; current?: boolean; title?: string;
}) {
  const { agent, conversation, openMain } = supervisor;
  const to = !agent && sideConversationRoute(conversation);
  const onOpen = agent ? () => openAgentBeside(agent.machine_id, agent.session_id) : openMain;
  const attrs = {
    className, title, "aria-current": current || undefined,
    "data-supervisor": agent ? agentKey(agent) : conversation?.is_main ? "main" : conversation?.conversation_id ?? "",
    "data-rail-stop": to || onOpen ? "" : undefined,
  };
  if (to) return <a {...attrs} href={href(to)} onClick={(e) => onLinkClick(e, to)}>{children}</a>;
  if (onOpen) return <button type="button" {...attrs} onClick={onOpen}>{children}</button>;
  return <div {...attrs}>{children}</div>;
}

/** The closing chat is distinct from the assigned supervisor. */
export function CloseoutLink({ supervisor }: { supervisor: TaskSupervisor }) {
  const { closing, agent, conversation } = supervisor;
  const to = closing && agent && sideConversationRoute(conversation);
  return to && conversation?.title ? <a href={href(to)} onClick={(e) => onLinkClick(e, to)}
    className="text-link flex min-h-8 pointer-coarse:min-h-11 basis-full items-center text-label [overflow-wrap:anywhere]">
    {t("todos.verdict_closeout_conversation", { title: conversation.title })}
  </a> : null;
}
