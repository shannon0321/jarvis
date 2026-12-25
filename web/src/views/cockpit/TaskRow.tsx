// A task as one row of the right column, the same wherever it is listed: among all of them, or as a part of its goal.
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { ownTitle } from "../../lib/agent-title";
import { agentKey } from "../../lib/agent-role";
import { runsOn } from "../../lib/agent-runs";
import { batonOf, partsOf } from "../../lib/baton";
import { useScopedTodos } from "../../lib/current-assistant";
import { goalCheck } from "../../lib/goal-check";
import { openAgentBeside, openTask } from "../../lib/handoff";
import { closedWord, taskAnchorIds, type MissionRow, type TaskLook } from "../../lib/mission";
import { prLink } from "../../lib/pr-link";
import { useModelLists } from "../../lib/session-models";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import { dependencyName } from "../../lib/task-dependencies";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { TodoDependency } from "../../lib/todo-view-wire";
import { closedUndone, heldDelivery, todoClosedAt } from "../../lib/todos";
import { waitLine } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { Icon } from "../../ui/icons";
import { BatonLine, PartsStrip, partWords } from "./BatonLine";
import { useLookOf, useMission, useMissionPart } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { revealNeed } from "./reveal-need";
import { Mark, Row } from "./Row";

/** What the end of a task's row says where its mark leaves something to say: what it waits for, or how it closed. */
function endOf(row: MissionRow, { state, why }: TaskLook, now: number): string {
  if (state === "done" || state === "undone") return closedEnd(row);
  return state !== "waits" && state !== "away" ? "" : row.place?.nudge ? waitLine(row.wait, now, t("cockpit.nudge")) : why;
}

/** How it closed, where that is not simply done, and when. */
export const closedEnd = (row: MissionRow) =>
  [closedUndone(row.todo!) || heldDelivery(row.todo!) ? closedWord(row) : prLink(row.todo!.pr_url)?.text, clock(todoClosedAt(row.todo!))].filter(Boolean).join(" · ");

/** `mark`: in place of its own. `end`: before its own. */
export function TaskRow({ row, now, agent, mark, end }: { row: MissionRow; now: number; agent?: AgentRef; mark?: ReactNode; end?: string }) {
  const { needs, tasks, online } = useMission(), todos = useScopedTodos();
  const look = useLookOf()(row), { state } = look, baton = batonOf(row, state, todos), parts = row.group && state !== "undone" && state !== "done" ? partsOf(row, tasks, online) : undefined;
  // its own question, else a part's
  const need = needs.find(({ todo }) => todo?.id === row.id) ?? needs.find(({ todo }) => todo?.part_of === row.id);
  const says = [end, parts?.live ? t("cockpit.parts_live", { count: parts.live }) : !baton && endOf(row, look, now)].filter(Boolean).join(" · ");
  return (
    <Row task={row.id} title={row.title} ids={taskAnchorIds(row)} current={isOn(row, agent)} faint={state === "done" || state === "undone"} warn={row.place?.nudge && state === "waits"}
      mark={mark ?? <Mark calm state={row.failed && row.asking ? "failed" : state} />} onOpen={() => openTask(row.id, row.title)} onAsk={need ? () => revealNeed(need.key) : undefined}
      end={says} tip={parts && partWords(parts)} lit={parts ? parts.live > 0 : baton?.has === "works" || baton?.has === "checks"}
      branch={parts ? <><PartsStrip counts={parts} /><GoalChecker todo={row.todo} todos={todos} /></> : baton && <BatonLine row={row} why={look.why} baton={baton} need={need} now={now} />} />
  );
}

/** Who checks a goal's parts, pale at the end of its row as at the end of a part's (BatonLine.tsx). */
function GoalChecker({ todo, todos }: { todo: MissionRow["todo"]; todos: ReturnType<typeof useScopedTodos> }) {
  const lookup = useTodoLookup(), check = todo && goalCheck(todo, todos);
  if (!check?.count) return null;
  const { lead } = check, session = lead && lookup(lead.machine_id, lead.session_id);
  return (
    <span role="img" aria-label={t(lead ? "todos.verdict_by_agent" : "todos.verdict_by_main")} data-goal-checks={lead ? agentKey(lead) : "main"} className="ck-checks">
      {!lead ? <Icon name="main" size={14} /> : session ? <SessionMark s={session} size={14} decorative /> : <AgentMark agent={lead.agent} size={14} decorative />}
    </span>
  );
}

/** An Agent at work that no open task has: somebody, by its maker's logo and the mark of one at work, as in the left column. `name`: what it
 *  is called there. */
export function AgentRow({ mid, sid, name, step, agent }: { mid: string; sid: string; name: string; step?: string; agent?: AgentRef }) {
  const current = agent?.mid === mid && agent.sid === sid, session = useTodoLookup()(mid, sid), online = useMissionPart((mission) => mission.online);
  const machine = useStore((s) => s.machines.find((m) => m.id === mid)), away = machine?.online === false;
  useModelLists();
  const own = session ? runsOn({ cwd: session.cwd }, session, machine?.name ?? "") : [];
  const runs = own.slice(1).filter(Boolean).join(" · ") || own[0] || "";
  // the conversation in the middle shows itself whether it moves
  return <Row agent={`${mid}/${sid}`} title={ownTitle(name)} more={step || runs || undefined} current={current} onOpen={() => openAgentBeside(mid, sid)}
    mark={<span className="ck-mark-cell">{session ? <SessionMark s={session} size={14} decorative /> : <AgentMark size={14} decorative />}</span>}
    lead={<span role="img" aria-label={stateName(away ? "offline" : "working")} className="ck-how"><Mark inline state={away ? "away" : "live"} calm={current || !online} /></span>} />;
}

/** What a task waits on before it can start, in one line: each leads there. One that was called off holds it for good. */
export function TaskLinks({ waiting }: { waiting: readonly TodoDependency[] }) {
  return (
    <p data-task-waits className="flex flex-wrap gap-x-2 text-meta text-ink-3">
      {t("cockpit.waits_for")}
      {waiting.map((link) => link.ended ? <span key={link.id} className="text-red [overflow-wrap:anywhere]">{t("cockpit.prerequisite_ended", { title: dependencyName(link) })}</span>
        : <button key={link.id} type="button" data-task-link={link.id} onClick={() => openTask(link.id, link.title)}
          className="touch-hit min-w-0 rounded-chip text-left text-ink underline decoration-line-strong underline-offset-4 [overflow-wrap:anywhere] hover:decoration-current">{dependencyName(link)}</button>)}
    </p>
  );
}
