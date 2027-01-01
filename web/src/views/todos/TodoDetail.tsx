import { Fragment, lazy, Suspense, useContext, useMemo, type ReactNode } from "react";
import { t } from "../../i18n";
import { briefCriteria } from "../../lib/brief";
import { isMainSession } from "../../lib/conversation-role";
import { hanLang } from "../../lib/fonts";
import { clock } from "../../lib/format";
import { jumpToDispatchMessage } from "../../lib/handoff";
import { defaultManager } from "../../lib/manager-choice";
import { useStore } from "../../lib/store";
import { checkStanding, reviewState } from "../../lib/supervision";
import { proofPaths } from "../../lib/proof";
import { criterionRows } from "../../lib/todo-acceptance";
import { cancellationReason } from "../../lib/todo-details";
import { ownerAgent } from "../../lib/todo-members";
import { todoPresentation } from "../../lib/todo-presentation";
import { subtasksOf, supervisionRole } from "../../lib/todo-supervisor";
import { heldDelivery, isAutoDone, isCancelled, isClosed, openAsk, responsibleOf, stalledLine, type SessionLookup, type Todo } from "../../lib/todos";
import { Button, cx, Loading } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { StateGlyph } from "../../ui/icons/StateGlyph";
import { PageBar } from "../../ui/PageHead";
import { ProofStrip } from "../cockpit/ProofStrip";
import { TodoRepositoryBindings } from "./TaskRepositoryBindingsEditor";
import { TodoActionPanel } from "../TodoActionPanel";
import { TodoAskPanel } from "../TodoAsk";
import { TaskConditionsPanel } from "../TaskConditionsPanel";
import { prLink } from "../../lib/pr-link";
import { RelatedTodoCards } from "./RelatedTodoCards";
import { BriefCriteria, ReviewChecklist } from "./ReviewChecklist";
import { TodoDecisions, useTodoDecisions } from "./TodoDecisions";
import { DeliveryFact } from "./DeliveryFact";
import { PartBoundary } from "../PartBoundary";
import { DetailFold, DetailSection, handedOut, hasNotes, TodoNotes } from "./TodoDetailSections";
import { CloseoutLink, SupervisorLink, type TaskSupervisor } from "./TaskSupervisor";
import { SupervisionLog } from "./SupervisionLog";

const TaskExecutionPause = lazy(() => import("../assistant/ExecutionPause").then((m) => ({ default: m.TaskExecutionPause })));

/** The task itself, as the page around it (views/cockpit/TaskBrief.tsx) leaves it to say: that one names it, its state, who is on it
 *  and has the way to its questions. What it hangs on comes first (`children`), then what it must meet,
 *  which stands open unless the task has parts, and what it delivered. Of finished work what there is to see comes first, and what it had to
 *  meet is a line. Behind a line each follow the record of its supervision and the rest that was written down, at the end of which stands
 *  the order as it was given.
 *  Its lazy parts keep a failure to themselves (PartBoundary), as every section does. */
export function TodoDetail({ todo, supervisor, answered, owner, lookup, open, onOpenTodo, todos, related, grouped, named, holderSaid, children }: {
  todo: Todo;
  supervisor?: TaskSupervisor;
  /** Its question stands above, with the way to answer it. */
  answered?: boolean;
  owner: string;
  lookup: SessionLookup;
  open: boolean;
  onOpenTodo: (id: string) => void;
  todos: readonly Todo[];
  related?: readonly Todo[];
  /** Optional legacy prop kept for caller compatibility. */
  completeAbove?: boolean;
  /** Its subtasks are listed above. */
  grouped?: boolean;
  /** What an Agent of the task is called where a verdict was handed to it. */
  named: Parameters<typeof SupervisionLog>[0]["named"];
  /** Whom it is with is said above, so the facts do not name them again. */
  holderSaid?: boolean;
  children?: ReactNode;
}) {
  const { status, stepProgress, stepTail } = todoPresentation(todo, lookup);
  // open, as its row reads, with why its Agent did not start (#3713); a card above says it already
  const failedStart = open && !answered && Boolean(todo.start_error);
  const responsible = holderSaid ? undefined : responsibleOf(todo);
  // The to-do's own PR, parsed once here (the repository section's fallback for a hub without the store).
  const legacyPR = prLink(todo.pr_url);
  // stalled (Pillar 4): why (a reason this page does not know adds nothing)
  const stall = answered ? undefined : stalledLine(todo, status);

  const criteria = todo.brief ? briefCriteria(todo.brief) : [];
  const judged = criteria.length > 0 || criterionRows(todo).length > 0;
  const standing = checkStanding(todo.supervision), log = todo.supervision_log;
  const checked = standing && [t("todos.criteria_checked", { count: standing.count }), standing.claimed && t("todos.criteria_claimed", { count: standing.claimed })].filter(Boolean).join(" · ");
  const spaces = todo.spaces ?? [];
  const cancelledReason = isCancelled(todo) ? cancellationReason(todo) : undefined;
  const role = useMemo(() => supervisionRole(todo, todos), [todo, todos]);
  const bar = useContext(PageBar);
  const back = bar?.phone?.task ?? bar?.backTask;
  const root = role?.kind === "worker" && role.root?.id !== back ? role.root : undefined;
  const parent = todo.part_of && todo.part_of !== back && todo.part_of !== root?.id && todos.find((p) => p.id === todo.part_of);
  const subtasks = useMemo(() => grouped ? [] : subtasksOf(todo, todos, role), [todo, todos, role, grouped]);
  // what Main gave out has its place there, which the line at the foot leads to
  const fromMain = useStore((s) => Boolean(todo.origin && isMainSession(s.assistant, todo.origin))), given = fromMain ? ownerAgent(todo) : undefined;
  const created = t("todos.created_at", { time: clock(todo.created_at) });
  // the record waits behind one line while there is work to look at
  const folds = judged || (todo.agents ?? []).some((agent) => !agent.dismissed_at);
  const decisions = useTodoDecisions(todo), order = handedOut(todo);
  const record = <div key={todo.id} className="flex flex-col gap-5">
    {subtasks.length > 0 && <DetailSection title={t("todos.subtasks_heading")} testId="todo-subtasks"
      aside={<span className="text-label text-ink-3 tabular-nums">{t("todos.related_progress", { done: subtasks.filter(isClosed).length, total: subtasks.length })}</span>}>
      <RelatedTodoCards peers={subtasks} onSelect={onOpenTodo} />
    </DetailSection>}
    {parent && <button type="button" lang={hanLang(parent.title)} data-open-todo={parent.id} onClick={() => onOpenTodo(parent.id)}
      className="min-h-8 pointer-coarse:min-h-11 text-left text-meta text-accent-ink [overflow-wrap:anywhere]">{t("cockpit.back_to_task", { title: parent.title })}</button>}
    {root && <button type="button" lang={hanLang(root.title)} data-open-todo={root.id} onClick={() => onOpenTodo(root.id)}
      className="min-h-8 pointer-coarse:min-h-11 text-left text-meta text-accent-ink [overflow-wrap:anywhere]">{t("todos.supervised_by", { title: root.title })}</button>}
    {hasNotes(todo) && !order && (
      <DetailSection title={t("todos.detail_notes")} testId="todo-section-notes">
        <TodoNotes todo={todo} owner={owner} />
      </DetailSection>
    )}
    <TodoDecisions {...decisions} />
    {related && (
      <DetailSection title={t("todos.related_heading")} testId="todo-section-related">
        <RelatedTodoCards peers={related} selectedId={todo.id} onSelect={onOpenTodo} />
      </DetailSection>
    )}
    <p className="flex min-w-0 items-center gap-2 text-label text-ink-3">
      {responsible && <span data-testid="todo-detail-responsible" data-kind={responsible.kind} title={t("todos.responsible_label", { name: responsible.name })} className="inline-flex min-w-0 items-center gap-1">
        <Icon name={responsible.kind === "person" ? "person" : "terminal"} size={12} className="shrink-0" />
        <span className="truncate">{responsible.name}</span><span aria-hidden>·</span>
      </span>}
      {given ? <button type="button" title={t("agentmenus.jump_to_dispatch")} onClick={() => jumpToDispatchMessage({ ...given, todo })} className="touch-hit shrink-0 rounded-chip text-accent-ink hover:underline">{created}</button>
        : <span className="shrink-0">{created}</span>}
    </p>
    {hasNotes(todo) && order && <DetailFold of={todo.id} title={t("todos.detail_order")} testId="todo-order"><TodoNotes todo={todo} owner={owner} /></DetailFold>}
  </div>;

  // the pictures and documents it was checked on are what there is to see of finished work, and of work that waits for the owner
  const awaits = !todo.done_at && Boolean(answered || openAsk(todo) || reviewState(todo) === "pending_review" || todo.view?.next_actor === "owner");
  const proven = Boolean(todo.done_at || awaits) && proofPaths(todo).length > 0;
  const judgedBy = <Fragment key="criteria">{judged && <DetailFold of={todo.id} starts={!grouped && !todo.done_at} title={t("todos.detail_criteria")} aside={checked} testId="todo-section-criteria">
    {todo.supervision ? <ReviewChecklist todo={todo} /> : <BriefCriteria criteria={criteria} />}
  </DetailFold>}</Fragment>;
  // with its files gone and nothing else to say, the delivery section has only its name: it is left out
  const delivery = <div key="delivery" className="contents [&>section:not(:has(>:nth-child(2),h3+*))]:hidden">
    <TodoRepositoryBindings manager={todo.manager ?? defaultManager()} owner={owner} todoId={todo.id}
      legacyPRs={legacyPR ? [legacyPR] : []} version={todo.updated_at}
      aside={todo.done_at && (heldDelivery(todo) ? <DeliveryFact todo={todo} className="text-label" /> : todo.delivery?.state === "live" && !isCancelled(todo) &&
        <span data-testid="todo-live" className="flex items-center gap-1 text-label text-ink-2"><StateGlyph state="done" size={13} className="text-green" />{t("cockpit.shipped")}</span>)}>
      {(proven || spaces.length > 0) && <>
        {proven && <ProofStrip todo={todo} />}
        {spaces.length > 0 && <ul data-testid="todo-spaces" className="mt-2 flex flex-wrap gap-1.5">
          {spaces.map((sp) => (
            <li key={JSON.stringify([sp.machine_id, sp.space])} className="max-w-full rounded-chip bg-field px-2 py-1 text-label text-ink-2 [overflow-wrap:anywhere]">
              {sp.space}
            </li>
          ))}
        </ul>}
      </>}
    </TodoRepositoryBindings>
  </div>;

  return (
    <div className="flex min-w-0 flex-col gap-5" data-testid="todo-detail">
      <div className="flex flex-col gap-2 empty:hidden">
        {!answered && <PartBoundary><TodoActionPanel key={todo.id} todo={todo} /></PartBoundary>}
        {!answered && <TodoAskPanel todo={todo} />}
        {/* steps the page has no rows of: how far they are is said here alone */}
        {!grouped && stepProgress && <p className="text-meta text-ink-2" data-testid="todo-detail-steps">{stepProgress}</p>}
        {stepTail && <p className="text-meta text-ink-2" data-testid="todo-detail-steps-next">{stepTail}</p>}
        {cancelledReason && (
          <p className="text-meta leading-[1.6] text-ink-2" data-testid="todo-detail-cancelled-reason">
            {t("todos.cancelled_reason", { reason: cancelledReason })}
          </p>
        )}
        {stall?.reason && (
          <p className="text-meta leading-[1.6] text-ink-2" data-testid="todo-detail-stalled">
            <span className={cx("font-medium", stall.failed && "text-red")}>{stall.lead}</span> · {stall.reason}
          </p>
        )}
        {failedStart && (
          <p className={cx("text-meta leading-[1.6]", status === "failed" ? "text-red" : "text-ink-2")} data-testid="todo-detail-start-failed">
            {t("todos.start_failed", { error: todo.start_error ?? "" })}
          </p>
        )}
        {isAutoDone(todo) && (
          <p className="whitespace-pre-line text-label text-ink-3">
            {todo.done_reason ? t("todos.auto_done_reason", { reason: todo.done_reason }) : t("todos.auto_done")}
          </p>
        )}
        {todo.supervision?.execution_pauses?.length ? <PartBoundary><Suspense fallback={null}><TaskExecutionPause todo={todo} /></Suspense></PartBoundary> : null}
        <TaskConditionsPanel conditions={todo.conditions} sessionName={(id) => { const agent = todo.agents?.find(({ session_id }) => session_id === id); return agent && named(agent); }} />
      </div>

      {children}

      {todo.done_at || awaits ? [delivery, judgedBy] : [judgedBy, delivery]}

      {(supervisor?.shared || !!log?.log.length) && <DetailFold of={todo.id} title={t(supervisor?.shared ? "todos.detail_log" : "todos.supervision_history")}
        aside={supervisor?.shared ? supervisor.next : undefined} testId="todo-supervision-log">
        {supervisor?.shared && !supervisor.canOpen && <span className="text-meta">{supervisor.name}</span>}
        {supervisor?.shared && supervisor.canOpen && <SupervisorLink supervisor={supervisor} className="flex min-h-8 pointer-coarse:min-h-11 items-center text-left text-meta text-accent-ink [overflow-wrap:anywhere]">
          {t("todos.supervisor_chat", { name: supervisor.name })}<Icon name="chevronRight" size={14} className="ml-1 shrink-0" />
        </SupervisorLink>}
        {supervisor?.shared && <CloseoutLink supervisor={supervisor} />}
        {log && <SupervisionLog todo={todo} log={log} named={named} supervisor={supervisor} />}
      </DetailFold>}
      {folds ? <DetailFold of={todo.id} title={t("todos.detail_record")} testId="todo-record">{record}</DetailFold> : record}
    </div>
  );
}

/** While a to-do's detail is read, or after the read failed: a spinner, or the failure with Retry. Never empty. */
export function TodoDetailPending({ error, onRetry }: { error?: string; onRetry: () => void }) {
  return (
    <div className="flex w-full flex-col" data-testid="todo-detail-pending">
      {error ? (
        <Notice tone="danger" role="alert" className="mt-4" message={t("todos.detail_load_failed")} description={error}
          actions={<Button size="sm" onClick={onRetry}>{t("todos.retry")}</Button>} />
      ) : (
        <div className="mt-4"><Loading /></div>
      )}
    </div>
  );
}
