// One task as a page of the right column: its mark and its name, who is on it, a goal's parts as the same rows as the list it was
// opened from, what it must meet, what it hangs on and delivered, and at its foot a box that always talks to Main (TaskComposer.tsx).
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { useTeamNames } from "../../lib/agent-title";
import { credentialOwner, subscribeCredentialOwner } from "../../lib/api";
import { setWhole, useCockpit } from "../../lib/cockpit";
import { useScopedTodos } from "../../lib/current-assistant";
import { openTask } from "../../lib/handoff";
import { useShownManager } from "../../lib/manager-choice";
import { clock } from "../../lib/format";
import { closedUndone, compareTodosByCreation, todoClosedAt, type Todo } from "../../lib/todos";
import { askOf, rowAlone, taskLook, type MissionRow } from "../../lib/mission";
import { refreshTodos, useStore } from "../../lib/store";
import { waitingOn } from "../../lib/task-dependencies";
import { partsOf } from "../../lib/baton";
import { goalCheck } from "../../lib/goal-check";
import { calledIn, everyone, isChecked, sameWait, taskTeam } from "../../lib/task-tree";
import { taskWait } from "../../lib/task-wait-info";
import { isPersonalTodo } from "../../lib/todo-actions";
import { useTodoLookup, useTodoMinute } from "../../lib/todo-owner-needs";
import { todoRelations } from "../../lib/todo-relations";
import { supervisionRole } from "../../lib/todo-supervisor";
import { Button, cx, Loading } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { EmptyHead, PageHead } from "../../ui/PageHead";
import { ScrollFade } from "../../ui/ScrollFade";
import { TaskWaitInfo } from "../assistant/TaskWaitInfo";
import { useShownOffline } from "../ManagerParts";
import { PartBoundary } from "../PartBoundary";
import { TodoDetail, TodoDetailPending } from "../todos/TodoDetail";
import { GateCard } from "../todos/TodoGate";
import { useTodoDetail } from "../todos/use-todo-detail";
import { Glide } from "./Glide";
import { AgentLiveStrip, useAgentLiveSummary } from "./AgentLiveStrip";
import { useLookOf, useMission, useRailClock } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { ReminderActions } from "./Reminders";
import { revealNeed } from "./reveal-need";
import { PartsStrip, partWords } from "./BatonLine";
import { Mark, MoreRow } from "./Row";
import { TaskComposer } from "./TaskComposer";
import { AgentRow, closedEnd, TaskLinks, TaskRow } from "./TaskRow";
import { TaskTeam } from "./TaskTeam";

/** The task `id`, called `title` where it was opened. `agent`: whose conversation has the middle of the page. */
export function TaskPage({ id, title, agent }: { id: string; title: string; agent?: AgentRef }) {
  const listed = useStore((s) => s.todos.find((x) => x.id === id));
  const manager = useShownManager();
  // one named by another can be missing from a list that holds only a part: it is read the way its details are
  const named = useMemo<Todo | undefined>(() => title ? { id, title, manager, light: true, created_at: "", updated_at: "" } : undefined, [id, title, manager]);
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const detail = useTodoDetail(listed ?? named, owner);
  const offline = useShownOffline();
  const error = useStore((s) => s.todosError);
  const known = useStore((s) => s.todosLoaded && s.todosSupported && !s.todosError) && !offline;
  const todo = listed ?? detail.todo;
  if (todo) return <Flow todo={todo} detail={detail} owner={owner} agent={agent} />;
  return <>
    <EmptyHead />
    <div className="min-h-0 flex-1 overflow-y-auto px-4.5 pt-4">
      {named && !offline ? <TodoDetailPending error={detail.error} onRetry={detail.retry} />
        : known || offline ? <p className="text-meta text-ink-2">{offline ? offline.title : t("assistant-taskpanel.gone")}</p>
        : error ? <ErrorNotice message={error} actions={<Button size="sm" onClick={() => void refreshTodos()}>{t("app.retry")}</Button>} /> : <Loading />}
    </div>
  </>;
}

function Flow({ todo, detail, owner, agent }: { todo: Todo; detail: ReturnType<typeof useTodoDetail>; owner: string; agent?: AgentRef }) {
  const { needs, online, tasks } = useMission();
  const todos = useScopedTodos(), lookup = useTodoLookup();
  const now = useRailClock(), minute = useTodoMinute();
  const mission = tasks.get(todo.id), row = mission ?? rowAlone(todo, lookup, minute);
  const { group } = row, place = row.place!, { state, word } = taskLook(row, online);
  const own = needs.filter((need) => need.todo?.id === todo.id), asks = own.length > 0, ask = askOf(todo.id, needs);
  // that it did not start, or broke off, is said beside its name
  const asked = own.filter(({ action }) => action.kind !== "task_action" || action.action.kind === "question");
  // a reminder's own actions stand over it, due or not; one with subtasks is a task (projection/view.go personalReminder)
  const reminds = !todo.done_at && !group && isPersonalTodo(todo);
  // a wait its subtask has stands on that subtask
  const gated = (group || place.nudge || place.tier === "waits") && place.gate && !group?.children.some((child) => sameWait(place, tasks.get(child.id)?.place));
  const waiting = place.zone === "done" ? [] : (group ? undefined : mission?.waiting) ?? waitingOn(todo);
  const team = taskTeam(todo, todos, { asking: asks, live: state === "live" || state === "handed" && Boolean(row.goesOn), lookup }), role = useMemo(() => supervisionRole(todo, todos), [todo, todos]);
  const names = useTeamNames(everyone(team), todo.title), named = calledIn(team, names);
  const log = detail.todo?.supervision_log, goal = group ? goalCheck(todo, todos) : undefined;
  const checked = isChecked(todo, team, { goal: Boolean(group), asks: asked.length > 0, concluded: Boolean(log?.verdict), parts: goal?.count });
  // what it waits for is said by its supervisor's line, unless somebody was asked, or another task is to bring it
  const wait = taskWait(todo, now), told = todo.supervision?.state === "parked" && (!detail.todo || log?.verdict?.kind === "waiting") && !wait?.contact && !wait?.handoff;
  const related = useMemo(() => {
    const cluster = todoRelations(todos).get(todo.id);
    return cluster && [...cluster].sort(compareTodosByCreation);
  }, [todos, todo.id]);
  // the bar takes the title over once that has scrolled away
  const title = useRef<HTMLHeadingElement>(null);
  const [gone, setGone] = useState(false);
  // its code can come after the turn: until then its place has had the keyboard
  useEffect(() => { if (document.activeElement?.matches("[data-column-page]")) title.current?.focus({ preventScroll: true }); }, []);
  // what is wrong is said in words, which lead to the question; what the page has below is not said here too, as a question that is the
  // first line of the task somebody checks
  const failed = state === "failed" || row.failed && row.asking, wrong = failed || state === "needs" && !(asked.length && checked);
  const parts = group && !todo.done_at ? partsOf(row, tasks, online) : undefined;
  // what it waits for, and until when, is said below by whoever waits
  const end = state === "waits" || state === "away" ? word : state === "done" ? clock(todoClosedAt(todo)) : state === "undone" && closedEnd(row);
  const hasLiveStrip = Boolean(useAgentLiveSummary(agent));

  return <>
    <PageHead><span aria-hidden className={cx("min-w-0 flex-1 truncate text-meta font-semibold text-ink transition-opacity duration-(--dur-state)", !gone && "basis-0! opacity-0")}>{todo.title}</span></PageHead>
    {/* what scrolls away under the box fades out before it, and a row that takes the keyboard stops short of that */}
    <div className="relative min-h-0 flex-1 [--spacing-fade:calc(var(--spacing)*3)]">
    <div data-task-scroll className="h-full scroll-p-ring scroll-pb-fade-end overflow-x-clip overflow-y-auto overscroll-contain scrollbar-none"
      onScroll={(e) => setGone(Boolean(title.current && title.current.getBoundingClientRect().bottom < e.currentTarget.getBoundingClientRect().top))}>
      <Glide order={hasLiveStrip ? "strip" : "main"} className="relative">
      <AgentLiveStrip agent={agent} />
      <div data-flip="task-heading" data-task-heading className="flex items-start gap-2.5 px-4.5 pt-3.5 pb-3.5">
        <span className="mt-0.5 shrink-0"><Mark calm state={failed ? "failed" : state} /></span>
        <div className="min-w-0 flex-1">
          <h2 ref={title} tabIndex={-1} className="text-[16px] leading-[23px] font-semibold text-ink outline-none [overflow-wrap:anywhere]">{todo.title}</h2>
          {parts && <p data-task-parts-line className="mt-0.5 flex flex-wrap items-center gap-x-3 text-label leading-5 text-ink-3 tabular-nums [word-break:keep-all]"><PartsStrip counts={parts} said />{partWords(parts)}</p>}
        </div>
        {(wrong || end) && <span data-task-end className="mt-0.75 flex max-w-[45%] shrink-0 gap-2 text-label text-ink-3 tabular-nums">
          {wrong && <button type="button" data-ask disabled={!ask} title={ask && t("decisions.review")} onClick={() => ask && revealNeed(ask)}
            className={cx("touch-hit min-w-0 truncate rounded-chip font-medium enabled:hover:underline", failed ? "text-red" : "text-attention")}>{failed ? row.label : word}</button>}
          {end && <span className="min-w-0 truncate">{end}</span>}
        </span>}
      </div>
      <div data-flip="task-team">
      <TaskTeam todo={todo} task={row} team={team} names={names} named={named} checked={checked} goal={goal} asks={asked} log={log} reading={!detail.todo && !detail.error} place={place} now={now} online={online}
        lookup={lookup} agent={agent} root={role?.kind === "worker" ? role.root : undefined} />
      </div>
      {group && <Parts row={row} rows={tasks} now={now} agent={agent} />}
      <div data-flip="task-body" data-task-body className="flex min-w-0 flex-col gap-5 px-4.5 pt-3 pb-6">
        {(reminds || gated && !told) && <div className="flex flex-col gap-3" data-task-evidence>
          {reminds && <ReminderActions todo={todo} />}
          {gated && !told && (wait ? <TaskWaitInfo todo={todo} /> : <GateCard place={place} />)}
        </div>}
        {!detail.todo ? <TodoDetailPending error={detail.error} onRetry={detail.retry} /> : (
          <PartBoundary resetKey={todo.id}>
            <TodoDetail todo={detail.todo} answered={asks} completeAbove={reminds} grouped={Boolean(group)} named={named}
              owner={owner} lookup={lookup} open={place.zone !== "done"} todos={todos} related={related} onOpenTodo={openTask}>
              {waiting.length > 0 && <TaskLinks waiting={waiting} />}
            </TodoDetail>
          </PartBoundary>
        )}
      </div>
      </Glide>
    </div>
    <ScrollFade surface="canvas" className="z-1" />
    </div>
    <TaskComposer todo={todo} />
  </>;
}

/** The parts of a goal: what asks for the owner first, then what is under way, both on a ground of their own, then what waits. What is
 *  over is one line at the end, which opens downwards. An Agent that goes on after its part was closed stands among those at work. */
function Parts({ row, rows, now, agent }: { row: MissionRow; rows: ReadonlyMap<string, MissionRow>; now: number; agent?: AgentRef }) {
  const lookOf = useLookOf();
  const { children, agents, done } = row.group!, parts = children.flatMap((child) => rows.get(child.id) ?? []);
  const rank = (part: MissionRow) => { const { state } = lookOf(part); return state === "needs" || state === "failed" ? 0 : state === "live" || state === "handed" ? 1 : 2; };
  const over = parts.filter((part) => part.place?.zone === "done").sort((a, b) => Number(closedUndone(a.todo!)) - Number(closedUndone(b.todo!)));
  const under = parts.filter((part) => part.place?.zone !== "done").map((part, i) => ({ part, i, at: rank(part) })).sort((a, b) => a.at - b.at || a.i - b.i);
  const open = useCockpit().whole.includes(row.id) || !under.length;
  const line = (part: MissionRow) => <li key={part.id} data-flip={part.id}><TaskRow row={part} now={now} agent={agent} /></li>;
  const waits = under.findIndex(({ at }) => at === 2), begun = waits < 0 ? under.length : waits;
  return (
    <Glide order={[...under.map(({ part }) => part.id), ...agents.map(({ id }) => id), ...over.map(({ id }) => id), open].join("|")} className="relative px-2">
      {begun + agents.length > 0 && <ul data-task-parts className="ck-ground mb-1">
        {under.slice(0, begun).map(({ part }) => line(part))}
        {agents.map(({ id, title, session, line: says }) => <li key={id} data-flip={id}><AgentRow {...session!} name={title} step={says} agent={agent} /></li>)}
      </ul>}
      {begun < under.length && <ul data-task-parts>{under.slice(begun).map(({ part }) => line(part))}</ul>}
      {over.length > 0 && <>
        {under.length > 0 && <MoreRow id="over" open={open} onClick={() => setWhole(row.id, !open)} label={done ? t("cockpit.subtasks_done", { count: done }) : t("cockpit.subtasks_over", { count: over.length })} />}
        {open && <ul data-task-over>{over.map(line)}</ul>}
      </>}
    </Glide>
  );
}
