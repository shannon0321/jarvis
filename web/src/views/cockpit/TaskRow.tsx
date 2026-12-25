// A task as one row of the right column, the same wherever it is listed: among all of them, or as a part of its goal.
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { clock, shortDuration } from "../../lib/format";
import { ownTitle } from "../../lib/agent-title";
import { batonOf, partsOf } from "../../lib/baton";
import { useScopedTodos } from "../../lib/current-assistant";
import { openAgentBeside, openTask } from "../../lib/handoff";
import { closedWord, mainHasIt, taskAnchorIds, waitsOutside, type MissionRow, type TaskState } from "../../lib/mission";
import { prLink } from "../../lib/pr-link";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import { dependencyName } from "../../lib/task-dependencies";
import { timeMs } from "../../lib/times";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { TodoDependency } from "../../lib/todo-view-wire";
import { closedUndone, heldDelivery, todoClosedAt } from "../../lib/todos";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { BatonLine, PartsStrip, partWords } from "./BatonLine";
import { useMission, useMissionPart, useStateOf } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { revealNeed } from "./reveal-need";
import { Mark, Row } from "./Row";

/** What a name is told apart by: the number it was given among others, else all of it. */
const shortName = (name: string) => /[①-⑳]|#\d+/.exec(name)?.[0] ?? name;

/** What the end of a task's row says where its mark leaves something to say: who else holds it, what it waits for, how long nothing
 *  moved, how it closed. One that is at work, or asks, says nothing there. */
export function endOf(row: MissionRow, state: TaskState, now: number): string {
  const { todo, place, waiting } = row, join = (...words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");
  if (state === "live" || state === "needs" || state === "failed") return "";
  if (state === "done" || state === "undone") return join(closedUndone(todo!) || heldDelivery(todo!) ? closedWord(row) : prLink(todo!.pr_url)?.text, clock(todoClosedAt(todo!)));
  if (waitsOutside(row) && !row.running) {
    const left = timeMs(place?.gate?.until) - now, since = place?.since ?? 0;
    return join(place?.gate?.actor?.trim() || place?.gate?.label?.trim() || t("todos.gate_waiting"),
      place?.nudge ? t("cockpit.nudge") : left > 0 ? t("cockpit.time_left", { duration: shortDuration(left) }) : since > 0 && shortDuration(now - since));
  }
  if (waiting?.length) return [t("cockpit.waits_for"), ...waiting.map((link) => shortName(dependencyName(link)))].join(" ");
  if (row.away || todo?.view?.reason === "usage_limit") return row.line;
  if (todo && mainHasIt(todo)) return t("cockpit.with_main");
  return row.movedAt > 0 ? shortDuration(now - row.movedAt) : "";
}

/** `mark`: in place of its own. `end`: before its own. */
export function TaskRow({ row, now, agent, mark, end }: { row: MissionRow; now: number; agent?: AgentRef; mark?: ReactNode; end?: string }) {
  const { needs, tasks, online } = useMission(), todos = useScopedTodos();
  const state = useStateOf()(row), baton = batonOf(row, state, todos), parts = row.group && state !== "undone" && state !== "done" ? partsOf(row, tasks, online) : undefined;
  // its own question, else a part's
  const need = needs.find(({ todo }) => todo?.id === row.id) ?? needs.find(({ todo }) => todo?.part_of === row.id);
  const says = [end, parts?.live ? t("cockpit.parts_live", { count: parts.live }) : !baton && endOf(row, state, now)].filter(Boolean).join(" · ");
  return (
    <Row task={row.id} title={row.title} ids={taskAnchorIds(row)} current={isOn(row, agent)} faint={state === "done" || state === "undone"} warn={row.place?.nudge && state === "quiet"}
      mark={mark ?? <Mark calm state={row.failed && row.asking ? "failed" : state} />} onOpen={() => openTask(row.id, row.title)} onAsk={need ? () => revealNeed(need.key) : undefined}
      end={says} tip={parts && partWords(parts)} lit={parts ? parts.live > 0 : baton?.has === "works" || baton?.has === "checks"}
      branch={parts ? <PartsStrip counts={parts} /> : baton && <BatonLine row={row} baton={baton} need={need} now={now} />} />
  );
}

/** An Agent at work that no open task has: somebody, by its maker's logo and the mark of one at work, as in the left column. `name`: what it
 *  is called there. */
export function AgentRow({ mid, sid, name, step, agent }: { mid: string; sid: string; name: string; step?: string; agent?: AgentRef }) {
  const current = agent?.mid === mid && agent.sid === sid, session = useTodoLookup()(mid, sid), online = useMissionPart((mission) => mission.online);
  const away = useStore((s) => s.machines.find((m) => m.id === mid)?.online === false);
  // the conversation in the middle shows itself whether it moves
  return <Row agent={`${mid}/${sid}`} title={ownTitle(name)} more={step} current={current} onOpen={() => openAgentBeside(mid, sid)}
    mark={<span className="ck-mark-cell">{session ? <SessionMark s={session} size={14} decorative /> : <AgentMark size={14} decorative />}</span>}
    lead={<span role="img" aria-label={stateName(away ? "offline" : "working")} className="ck-how"><Mark inline state={away ? "quiet" : "live"} calm={current || !online} /></span>} />;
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
