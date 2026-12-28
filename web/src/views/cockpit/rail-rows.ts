// What a line of the rail says and where it leads, the same wherever the line is drawn: in the rail, or in the strip it
// folds to.
import { t } from "../../i18n";
import { shortDuration } from "../../lib/format";
import { openAgent, openTask } from "../../lib/handoff";
import { navigate } from "../../lib/router";
import { foldedState } from "../../lib/child-sessions";
import { useScopedTodos } from "../../lib/current-assistant";
import { agentKey, agentLabel } from "../../lib/agent-role";
import { machineWithHub } from "../../lib/mesh";
import type { Mission, MissionNeed, MissionRow } from "../../lib/mission";
import { MAX_PART_DEPTH } from "../../lib/todo-parts";
import { useStore } from "../../lib/store";
import { timeMs } from "../../lib/times";
import { isSupervisorAgent, ownerAgent } from "../../lib/todo-members";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import { turnTaking, workerDoes } from "../../lib/todo-supervisor";
import { todoClosedAt } from "../../lib/todos";
import type { AgentRef } from "./rail-context";

/** Whether the row is the work of the Agent whose conversation has the middle of the page. Open work it handed on is not. */
export const isOn = (row: MissionRow, agent?: AgentRef) => Boolean(agent && (row.session ? row.session.mid === agent.mid && row.session.sid === agent.sid
  : row.todo?.agents?.some((a) => a.machine_id === agent.mid && a.session_id === agent.sid && !a.dismissed_at && (row.todo?.done_at || !a.released_at))));

/** Who is at work on a row, by what it is to it, and what it does now: its Agent's `step`, or whose turn it is at the check. */
export interface AtWork { mid: string; sid: string; role: string; step?: string; does: string; checks: boolean }

export function useAtWork(): (row: MissionRow) => AtWork {
  const todos = useScopedTodos();
  const lookup = useTodoLookup();
  const machines = useStore((s) => s.machines);
  return (row) => {
    const turn = row.todo && turnTaking(row.todo, todos, Boolean(row.asking))?.[0];
    const agent = turn?.agent ?? (row.todo && ownerAgent(row.todo));
    const mid = agent?.machine_id ?? row.session?.mid ?? "", sid = agent?.session_id ?? row.session?.sid ?? row.id;
    const checks = Boolean(agent && (isSupervisorAgent(agent) || agentKey(agent) === row.todo?.supervision?.supervisor)), does = turn?.does ?? workerDoes(row.todo ?? {});
    const session = agent && isSupervisorAgent(agent) ? undefined : lookup(mid, sid);
    const step = checks ? does : session && foldedState(session) === "working" ? session.activity?.trim() : undefined;
    return { mid, sid, role: agent ? agentLabel(agent, machineWithHub(mid, machines)) : row.title, step: step || undefined, does, checks };
  };
}

/** The work in progress, each piece by itself: a parent's work is its subtasks', a topic's among them its own, and what an Agent
 *  still does after one of them; and the Agents that no task has. */
export const piecesOf = ({ active, agents, tasks }: Pick<Mission, "active" | "agents" | "tasks">) => {
  const pieces = (row: MissionRow, depth: number): MissionRow[] => row.group && depth <= MAX_PART_DEPTH
    ? [...row.group.children.flatMap((child) => { const part = tasks.get(child.id); return part ? pieces(part, depth + 1) : []; }), ...row.group.agents]
    : [row];
  return [...active.flatMap((row) => pieces(row, 0)), ...agents];
};

export function tookWord({ todo }: MissionRow): string {
  const took = todo ? todoClosedAt(todo) - timeMs(todo.created_at) : 0;
  return took > 60_000 ? t("cockpit.took", { duration: shortDuration(took) }) : "";
}

/** Opens what a question is about: its task, else the Agent that asks; undefined when it is about neither. */
export function openNeedSubject({ todo, session, chat }: MissionNeed): (() => void) | undefined {
  if (chat) return () => navigate({ name: "chat", id: chat });
  if (todo) return () => openTask(todo.id);
  if (session) return () => openAgent(session.mid, session.sid);
}

