// One task as a page of the right column: its mark and its name, what it waits for, who is on it, a goal's parts as the same rows
// as the list it was opened from, what it must meet and delivered, and at its foot a box that always talks to Main (TaskComposer.tsx).
import { useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { useTeamNames } from "../../lib/agent-title";
import { credentialOwner, enc, subscribeCredentialOwner } from "../../lib/api";
import { useScopedTodos } from "../../lib/current-assistant";
import { openTask } from "../../lib/handoff";
import { managerHeaderFor, useShownManager } from "../../lib/manager-choice";
import { TODOS_RECENT_FEATURE } from "../../lib/rows/wire";
import { clock } from "../../lib/format";
import { flashLit } from "../../lib/lit";
import { useTaskPeer } from "../../lib/room-task";
import { compareTodosByCreation, todoClosedAt, type Todo } from "../../lib/todos";
import { askOf, rowAlone, taskLook, type Mission } from "../../lib/mission";
import { refreshTodos, useStore } from "../../lib/store";
import { partsOf } from "../../lib/baton";
import { calledIn, everyone, sameWait, taskTeam } from "../../lib/task-tree";
import { taskResult, useTaskSeen } from "../../lib/task-seen";
import { timeMs } from "../../lib/times";
import { taskWait } from "../../lib/task-wait-info";
import { isPersonalTodo } from "../../lib/todo-actions";
import { useTodoLookup, useTodoMinute } from "../../lib/todo-owner-needs";
import { todoRelations } from "../../lib/todo-relations";
import { useTaskSupervisor } from "../todos/TaskSupervisor";
import { TaskQuestion } from "./TreeRows";
import { waitChainOf } from "../../lib/wait-chain";
import { Button, cx, Loading } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { EmptyHead, PageHead } from "../../ui/PageHead";
import { ScrollFade } from "../../ui/ScrollFade";
import { TaskWaitInfo } from "../assistant/TaskWaitInfo";
import { useShownOffline } from "../ManagerParts";
import { PartBoundary } from "../PartBoundary";
import { TaskOrigin } from "../people/TaskPeer";
import { TodoDetail, TodoDetailPending } from "../todos/TodoDetail";
import { GateCard } from "../todos/TodoGate";
import { useTodoDetail } from "../todos/use-todo-detail";
import { useMission, useRailClock } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { ReminderActions } from "./Reminders";
import { revealNeed } from "./reveal-need";
import { PartsStrip, partWords } from "./BatonLine";
import { Mark } from "./Row";
import { TaskComposer } from "./TaskComposer";
import { closedEnd } from "./TaskRow";
import { UnifiedGoalTree, UnifiedSingleTree } from "./UnifiedTree";
import { WaitChain } from "./WaitChain";

/** The task `id`, called `title` where it was opened. `agent`: whose conversation has the middle of the page. */
export function TaskPage({ id, title, agent }: { id: string; title: string; agent?: AgentRef }) {
  const listed = useStore((s) => s.todos.find((x) => x.id === id));
  const todosRecent = useStore((s) => s.features.includes(TODOS_RECENT_FEATURE));
  const manager = useShownManager();
  // one named by another, or omitted from a windowed recent list, is read by id from the hub
  const named = useMemo<Todo | undefined>(
    () => (title || todosRecent) ? { id, title, manager: managerHeaderFor(`/todos/${enc(id)}`) ?? manager, light: true, created_at: "", updated_at: "" } : undefined,
    [id, title, todosRecent, manager],
  );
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
      {named && !offline && !detail.notFound ? <TodoDetailPending error={detail.error} onRetry={detail.retry} />
        : known || offline || detail.notFound ? <p className="text-meta text-ink-2">{offline ? offline.title : t("assistant-taskpanel.gone")}</p>
        : error ? <ErrorNotice message={error} actions={<Button size="sm" onClick={() => void refreshTodos()}>{t("app.retry")}</Button>} /> : <Loading />}
    </div>
  </>;
}

/** A goal's first part that failed, as its tree lists them (UnifiedTree.tsx), is shown: a shut topic opens, and the subtask that
 *  failed in it is brought into sight, lit, and takes the keyboard. */
function showFailed(tree: Element, broke: (id: string) => boolean, tasks: Mission["tasks"]) {
  // a topic stands by its own button, which opens it; a subtask by its row
  const stops = () => [...tree.querySelectorAll<HTMLElement>("[data-branch-head^='grp:'], [data-rail-task]")];
  const idOf = (el: HTMLElement) => el.dataset.railTask ?? el.dataset.branchHead!.slice("grp:".length);
  let at = stops().find((el) => broke(idOf(el)));
  if (at?.dataset.branchHead) {
    const head = at, topic = idOf(head);
    if (head.getAttribute("aria-expanded") === "false") flushSync(() => head.click());
    at = stops().find((el) => !el.dataset.branchHead && tasks.get(idOf(el))?.todo?.part_of === topic && broke(idOf(el))) ?? head;
  }
  if (!at) return;
  at.scrollIntoView?.({ block: "nearest" });
  at.focus({ preventScroll: true });
  flashLit(idOf(at), 1200);
}

function Flow({ todo, detail, owner, agent }: { todo: Todo; detail: ReturnType<typeof useTodoDetail>; owner: string; agent?: AgentRef }) {
  const { needs, online, tasks } = useMission();
  const todos = useScopedTodos(), lookup = useTodoLookup();
  const now = useRailClock(), minute = useTodoMinute();
  const mission = tasks.get(todo.id), row = mission ?? rowAlone(todo, lookup, minute);
  const { group } = row, place = row.place!, { state, word } = taskLook(row, online);
  const own = needs.filter((need) => need.todo?.id === todo.id), asks = own.length > 0, ask = askOf(todo.id, needs, tasks);
  const peer = useTaskPeer(todo);
  // that it did not start, or broke off, is said beside its name
  const asked = own.filter(({ action }) => action.kind !== "task_action" || action.action.kind === "question");
  // a reminder's own actions stand over it, due or not; one with subtasks is a task (projection/view.go personalReminder)
  const reminds = !todo.done_at && !group && isPersonalTodo(todo);
  // a wait its subtask has stands on that subtask
  const gated = (group || place.nudge || place.tier === "waits") && place.gate && !group?.children.some((child) => sameWait(place, tasks.get(child.id)?.place));
  // what it waits for from upstream stands under its name (WaitChain.tsx), and no other line of the page says it again
  const machines = useStore((s) => s.machines);
  const chain = waitChainOf(todo, row, tasks, lookup, machines, needs, online), waits = chain.waitingOn.length;
  const log = detail.todo?.done_at === todo.done_at ? detail.todo?.supervision_log : undefined;
  const task = log ? { ...todo, supervision_log: log } : todo;
  const team = taskTeam(task, todos, { asking: asks, live: state === "live" || state === "handed" && Boolean(row.goesOn), lookup });
  const names = useTeamNames(everyone(team), todo.title), named = calledIn(team, names);
  const wait = gated && taskWait(todo, now);
  const waitUntil = wait ? (wait.overdue ? undefined : wait.until) : gated ? timeMs(place.gate?.until) : undefined;
  const supervisor = useTaskSupervisor(task, todos, !!group, team, now, waitUntil);
  const checked = !!(supervisor.agent || supervisor.conversation || todo.supervision?.supervisor);
  const checkMark = supervisor.shared && !asks && !team.rows.some((r) => r.at === "works") ? supervisor.checkMark : undefined;
  const related = useMemo(() => {
    const cluster = todoRelations(todos).get(todo.id);
    return cluster && [...cluster].sort(compareTodosByCreation);
  }, [todos, todo.id]);
  // the bar takes the title over once that has scrolled away
  const title = useRef<HTMLHeadingElement>(null);
  const titleLang = hanLang(todo.title);
  const [gone, setGone] = useState(false);
  useTaskSeen(state === "done" ? taskResult(todo) : undefined, title);
  // its code can come after the turn: until then its place has had the keyboard
  useEffect(() => { if (document.activeElement?.matches("[data-column-page]")) title.current?.focus({ preventScroll: true }); }, []);
  // what is wrong is said in words, which lead to the question; what the page has below is not said here too, as a question that is the
  // first line of the task somebody checks
  const hasTreeRoot = Boolean(group || checked || team.rows.length || team.ended.length);
  const failed = state === "failed" || row.failed && row.asking, wrong = failed || state === "needs" && !(asked.length && hasTreeRoot);
  const parts = group && !todo.done_at ? partsOf(row, tasks, online) : undefined;
  // a goal that failed by its parts says how many did, never the word of its own state, which is still at work
  const broken = failed && !todo.start_error ? parts?.failed : 0;
  const broke = (id: string) => {
    const part = tasks.get(id);
    return Boolean(part && (part.group ? partsOf(part, tasks, online).failed : taskLook(part, online).state === "failed"));
  };
  // what it waits for, and until when, is said below by whoever waits; under the band, that it waits goes without saying
  const end = state === "waits" && waits ? "" : state === "waits" || state === "away" ? word : state === "done" ? clock(todoClosedAt(todo)) : state === "undone" && closedEnd(row);

  const body = (
    <div data-task-body className="flex min-w-0 flex-col gap-5 px-2.5 pt-3 pb-6">
      {reminds && <div data-task-evidence><ReminderActions todo={todo} /></div>}
      {!detail.todo ? <TodoDetailPending error={detail.error} onRetry={detail.retry} /> : (
        <PartBoundary resetKey={todo.id}>
          <TodoDetail todo={detail.todo} supervisor={supervisor} answered={asks} completeAbove={reminds} grouped={Boolean(group)} named={named} holderSaid={Boolean(peer?.asks && !todo.done_at)}
            owner={owner} lookup={lookup} open={place.zone !== "done"} todos={todos} related={related} onOpenTodo={openTask} />
        </PartBoundary>
      )}
    </div>
  );

  const header = (controls?: ReactNode, branch?: boolean, holds?: string) => (
    <div data-flip="task-heading" data-holds={holds} data-branch={branch || undefined} className="ut-u">
      <div data-task-heading className="flex items-start gap-2.5 px-4.5 pt-3.5 pb-3.5">
        <span data-trunk-anchor="" className="mt-0.5 shrink-0"><Mark state={failed ? "failed" : checkMark ?? state} /></span>
        <div className="min-w-0 flex-1">
          <h2 ref={title} lang={titleLang} tabIndex={-1} className="text-[16px] leading-[23px] font-semibold text-ink outline-none [overflow-wrap:anywhere]">{todo.title}</h2>
          {supervisor.shared && supervisor.status && !asks && <p data-task-check className="mt-1 text-meta text-ink-2 [overflow-wrap:anywhere]">
            {supervisor.checkMark === "live" ? t("todos.checking_by", { name: supervisor.name }) : supervisor.status}
          </p>}
          {peer && <TaskOrigin peer={peer} done={Boolean(todo.done_at)} />}
          {parts && <p data-task-parts-line className="mt-0.5 flex flex-wrap items-center gap-x-3 text-label leading-5 text-ink-3 tabular-nums [word-break:keep-all]"><PartsStrip counts={parts} said />{partWords(parts)}</p>}
        </div>
        {controls}
        {(wrong || end) && <span data-task-end className="mt-0.75 flex max-w-[45%] shrink-0 gap-2 text-label text-ink-3 tabular-nums">
          {wrong && <button type="button" data-ask disabled={!ask && !broken} title={ask && t("decisions.review")}
            onClick={(e) => ask ? revealNeed(ask) : showFailed(e.currentTarget.closest("[data-task-scroll]")!, broke, tasks)}
            className={cx("touch-hit min-w-0 truncate rounded-chip font-medium enabled:hover:underline", failed ? "text-red" : "text-attention")}>{broken ? t("cockpit.parts_failed", { count: broken }) : failed ? row.label : word}</button>}
          {end && <span className="min-w-0 truncate">{end}</span>}
        </span>}
      </div>
      <div className={branch ? "flow-root pl-8" : undefined}>
        <WaitChain chain={chain} now={now} />
        {gated && <div data-task-evidence className="mx-4.5 mb-3">{wait ? <TaskWaitInfo todo={todo} /> : <GateCard place={place} now={now} />}</div>}
        {asked.length > 0 && hasTreeRoot && <div className="mx-4.5 mb-2"><TaskQuestion asks={asked} named={named} /></div>}
      </div>
    </div>
  );
  const headerKey = `wait:${waits}:${asked[0]?.key ?? ""}`;

  return <>
    <PageHead><span lang={titleLang} aria-hidden className={cx("min-w-0 flex-1 truncate text-meta font-semibold text-ink transition-opacity duration-(--dur-state)", !gone && "basis-0! opacity-0")}>{todo.title}</span></PageHead>
    {/* what scrolls away under the box fades out before it, and a row that takes the keyboard stops short of that */}
    <div className="relative min-h-0 flex-1 [--spacing-fade:calc(var(--spacing)*3)]">
    <div data-task-scroll className="h-full scroll-p-ring scroll-pb-fade-end overflow-x-clip overflow-y-auto overscroll-contain scrollbar-none"
      onScroll={(e) => setGone(Boolean(title.current && title.current.getBoundingClientRect().bottom < e.currentTarget.getBoundingClientRect().top))}>
      {group ? (
        <UnifiedGoalTree todo={todo} row={row} rows={tasks} team={team} supervisor={supervisor} now={now} lookup={lookup} agent={agent} header={header()} headerKey={headerKey} footer={body} />
      ) : (
        <UnifiedSingleTree todo={todo} task={row} team={team} supervisor={supervisor} checked={checked} now={now} online={online}
          lookup={lookup} agent={agent} header={header} headerKey={headerKey} footer={body} waits={chain.waitingOn} />
      )}
    </div>
    <ScrollFade surface="canvas" className="z-1" />
    </div>
    <TaskComposer todo={todo} />
  </>;
}
