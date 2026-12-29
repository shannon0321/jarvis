// A task as one row of the right column, the same wherever it is listed: among all of them, or as a part of its goal.
import { useContext, type ReactNode } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { agentKey } from "../../lib/agent-role";
import { batonOf, partsOf } from "../../lib/baton";
import { useScopedTodos } from "../../lib/current-assistant";
import { goalCheck } from "../../lib/goal-check";
import { openTask } from "../../lib/handoff";
import { closedWord, needAt, taskAnchorIds, type MissionRow, type TaskLook } from "../../lib/mission";
import { prLink } from "../../lib/pr-link";
import { TasksOf, useTaskPeer } from "../../lib/room-task";
import { useStore } from "../../lib/store";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import { supervisionBy } from "../../lib/todo-supervisor";
import { closedUndone, heldDelivery, todoClosedAt } from "../../lib/todos";
import { waitChainOf } from "../../lib/wait-chain";
import { lasted, waitLine } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { Icon } from "../../ui/icons";
import { lazyOverlay } from "../../ui/LazyOverlay";
import { BatonLine, PartsStrip, partWords, WaitBranch } from "./BatonLine";
import { useLookOf, useMission } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { revealNeed } from "./reveal-need";
import { Mark, Row } from "./Row";

// of a task from a shared chat (views/people/TaskMarks.tsx)
const PeerBadge = lazyOverlay(() => import("../people/TaskMarks").then((m) => m.PeerBadge));
const PeerLine = lazyOverlay(() => import("../people/TaskMarks").then((m) => m.PeerLine));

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
  const { needs, tasks, online } = useMission(), todos = useScopedTodos(), lookup = useTodoLookup(), machines = useStore((s) => s.machines);
  const look = useLookOf()(row), { state } = look, baton = batonOf(row, state, todos), parts = row.group && state !== "undone" && state !== "done" ? partsOf(row, tasks, online) : undefined;
  // its own question, else a part's, or a topic's part's
  const need = needAt(row.id, needs, tasks);
  // of a shared chat (lib/room-task.ts): while it is open, whom it is for, or whose answer it waits for on the other side
  const peer = useTaskPeer(row.todo), own = useContext(TasksOf), open = state !== "done" && state !== "undone";
  const there = peer?.asks && open && !row.asking && !row.failed && baton?.has !== "works" ? peer : undefined;
  const forThem = peer && !peer.asks && open && peer.room !== own ? peer : undefined;
  const chain = !there && !parts && row.todo && (state === "waits" || state === "failed") ? waitChainOf(row.todo, row, tasks, lookup, machines, needs, online) : undefined;
  const leads = chain?.waitingOn.length && (state === "waits" || row.failed && !need && chain.waitingOn[0].kind === "task" && chain.waitingOn[0].broken) ? chain.waitingOn : undefined;
  const waited = leads && state === "waits" ? (row.place?.nudge ? t("cockpit.nudge") : lasted(chain!.since, now)) : "";
  const says = [end, parts?.live ? t("cockpit.parts_live", { count: parts.live }) : leads ? waited : !baton && !there && endOf(row, look, now)].filter(Boolean).join(" · ");
  // a goal says in red how many of its parts failed, at the very end: the rest gives way where the line is short
  const broke = parts?.failed ? <span className="shrink-0 text-red">{t("cockpit.parts_failed", { count: parts.failed })}</span> : null;
  return (
    <Row task={row.id} title={row.title} ids={taskAnchorIds(row, tasks)} current={isOn(row, agent)} faint={state === "done" || state === "undone"} warn={row.place?.nudge && state === "waits"}
      mark={mark ?? <Mark calm state={row.failed && row.asking ? "failed" : state} />} onOpen={() => openTask(row.id, row.title)} onAsk={need ? () => revealNeed(need.key) : undefined}
      end={broke ? <span className="flex gap-1">{says && <><span className="truncate">{says}</span>·</>}{broke}</span> : says} roomy={Boolean(broke)}
      tip={parts && partWords(parts)}
      badge={forThem && <PeerBadge peer={forThem} />}
      branch={there ? <PeerLine peer={there} since={row.wait?.since ?? row.todo?.created_at} now={now} />
        : parts ? <><PartsStrip counts={parts} /><GoalChecker todo={row.todo} todos={todos} /></>
        : leads ? <WaitBranch waits={leads} baton={baton?.has ?? "outside"} />
          : baton && <BatonLine row={row} why={look.why} baton={baton} need={need} now={now} waits={[]} />} />
  );
}

/** Who checks a goal's parts, pale at the end of its row as at the end of a part's (BatonLine.tsx). */
function GoalChecker({ todo, todos }: { todo: MissionRow["todo"]; todos: ReturnType<typeof useScopedTodos> }) {
  const lookup = useTodoLookup();
  const assistant = useStore((s) => s.assistant);
  const check = todo && goalCheck(todo, todos, assistant);
  if (!check?.count) return null;
  const { agent: lead, conversation } = check, session = lead && lookup(lead.machine_id, lead.session_id);
  return (
    <span role="img" aria-label={lead ? t("todos.verdict_by_agent") : supervisionBy(conversation)} data-goal-checks={lead ? agentKey(lead) : conversation?.is_main ? "main" : conversation?.conversation_id ?? ""} className="ck-checks">
      {!lead ? <Icon name="main" size={14} /> : session ? <SessionMark s={session} size={14} decorative /> : <AgentMark agent={lead.agent} size={14} decorative />}
    </span>
  );
}
