// The card an Agent the conversation handed work to is drawn as (#5096): cindy's SessionHandoffCard in Persona's tokens.
// One card per Agent a dispatch started or a task took over, in the chat where it happened; a click opens that Agent's
// own page (lib/handoff.ts), never a panel. Before its Agent is up the card stands for the task: starting, or why it
// did not start, in plain words (lib/start-failure.ts; the task's Needs you row has Retry and Remove). It is the task's
// only card in the chat (#8237): a turn the model service cut off shows on it too, in place, with why.
import { startFailure, startInFlight, type PlanTask, type TaskPlan } from "../../lib/feed";
import { startFailureCardLine } from "../../lib/start-failure";
import { planTaskOf } from "../../lib/start-retry";
import { interruption, prerequisiteLine, todoLaunchState, TODO_STATUS_INFO, type Todo, type TodoAgent } from "../../lib/todos";
import { useAgentTitle } from "../../lib/agent-title";
import { ago, sessionIdPrefix, stateOf } from "../../lib/format";
import { launchLabel, stateName } from "../../lib/state-labels";
import { useStore, type State } from "../../lib/store";
import { PHONE, useMedia } from "../../lib/viewport";
import type { Session, TodoLaunchState } from "../../lib/types";
import { SessionMark } from "../../ui/AgentMark";
import { cx, Spinner, useNow } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { StatusMark } from "../../ui/StatusMark";
import { StreamCardGroup } from "../../ui/StreamCard";
import { t } from "../../i18n";

/** How the Agent came to the task (a plan task's or a `task` feed item's `wake`): started for it (New), running already
 *  when the task took it over (Already active), or closed and resumed by the hand-off's message (Resumed). */
export type HandoffWake = "created" | "active" | "resumed";

import { WorkHandoffCard } from "./WorkHandoffCard";

/** A plan task's or `task` feed item's wake; anything else (none, an older hub) is New. */
export function feedWake(wake: string | undefined): HandoffWake {
  return wake === "active" || wake === "resumed" ? wake : "created";
}

/** Why a task's Agent did not start, from the hub's words on the to-do, its plan or the Agent's row. */
export function whyNotStarted(todo: Todo, plans: Record<string, TaskPlan>): string | undefined {
  return startFailure(todo, plans) ?? todo.agents?.find((a) => a.start_error)?.start_error;
}

export function handoffAgents(agents: TodoAgent[]): TodoAgent[] {
  const started = agents.filter((agent) => !agent.start_error && !agent.dismissed_at);
  const current = started.filter((agent) => !agent.released_at);
  return current.length ? current : started;
}

/** What one card stands for; flat, so a list of them built by a store selector compares field by field. */
export interface Handoff {
  /** Unique among the cards of one feed line. */
  key: string;
  /** The task's title: the card's until its Agent's session has one. */
  title: string;
  wake: HandoffWake;
  preview?: string;
  /** The Agent's computer and session; none while the task has no Agent yet. */
  mid?: string;
  sid?: string;
  /** What the to-do calls its Agent, before the session list has it. */
  agentTitle?: string;
  /** The to-do the task is, once there is one. */
  todo?: string;
  /** Why the task did not start (no Agent), as the hub said it; the card says it in plain words. */
  failure?: string;
  /** The coded refusal of that start (its plan task's `error_code`), read before the words. */
  failureCode?: string;
  launch?: TodoLaunchState;
  waitDetail?: string;
  /** Why it takes a new Agent although somebody knows the subject. */
  why?: string;
  /** The task has no Agent and never will: closed before one started, or removed since (no `todo`). */
  ended?: boolean;
}

/** Shows the agents that belong to the identified task and its launch state. */
export function taskHandoffs(todo: Todo | undefined, planned: { key: string; title: string; preview?: string; error?: string; todoId?: string; targets?: PlanTask["started_agents"]; superseded?: boolean; task?: PlanTask } | undefined, wake: HandoffWake, plans: Record<string, TaskPlan>, loaded = true, todos: readonly Todo[] = []): Handoff[] {
  const observedLaunch = todo && todoLaunchState(todo);
  const why = planned?.task?.new_agent;
  // a task made of a running Agent, or resumed: its Agent may be linked before the line; one a plan started never is
  const agents = todo?.agents ?? [];
  const shown = handoffAgents(observedLaunch ? agents.filter((agent) => agent.source !== "leader") : agents);
  if (planned?.targets?.length) {
    return planned.targets.map((target) => {
      const agent = agents.find((row) => row.machine_id === target.machine_id && row.session_id === target.session_id);
      return { key: `${target.machine_id}/${target.session_id}`, title: todo?.title ?? planned.title, wake,
        mid: target.machine_id, sid: target.session_id, agentTitle: agent?.title, todo: todo?.id ?? planned.todoId,
        preview: planned.preview ?? todo?.notes, why };
    });
  }
  if (todo && planned?.targets === undefined && shown.length > 0 && !planned?.superseded) {
    return shown.map((a) => ({ key: `${a.machine_id}/${a.session_id}`, title: todo.title, wake, mid: a.machine_id, sid: a.session_id, agentTitle: a.title, todo: todo.id, preview: planned?.preview ?? todo.notes, why }));
  }
  const failure = ((todo ? whyNotStarted(todo, plans) : undefined) ?? planned?.error)?.trim();
  const failureCode = failure ? ((todo ? planTaskOf(todo, plans) : undefined) ?? planned?.task)?.error_code : undefined;
  const ended = !failure && (todo ? Boolean(todo.done_at) : Boolean(planned?.todoId) && loaded);
  const queue = planned?.task?.queue;
  const blockers = todo?.prerequisite_blockers ?? queue?.blockers ?? (!todo ? planned?.task?.after : undefined);
  const launch = observedLaunch ??
    (blockers?.length ? "waiting_prerequisites" : queue && !queue.claimed ? "queued"
      : !todo || startInFlight(todo, plans) || planned?.targets?.length === 0 ? "starting" : undefined);
  return [{ key: todo ? `todo:${todo.id}` : (planned?.key ?? "task"), title: todo?.title ?? planned?.title ?? "", wake, todo: todo?.id, preview: planned?.preview ?? todo?.notes, failure: failure || undefined, failureCode, ended: ended || undefined, launch, waitDetail: launch === "waiting_prerequisites" ? prerequisiteLine(blockers, todos) : undefined, why }];
}

/** The session prefix and last four characters, for the card's tooltip. */
export function shortSessionId(id: string): string {
  const head = sessionIdPrefix(id);
  return id.length <= head.length + 5 ? id : `${head}…${id.slice(-4)}`;
}

/** The Agent's session as the store has it now. */
function sessionIn(s: State, mid: string, sid: string): Session | undefined {
  return (s.sessions[mid] ?? []).find((x) => x.session_id === sid) ?? s.sessionSummaries.find((x) => x.machine_id === mid && x.session_id === sid);
}

/** "last active 3 minutes ago", from the Agent's latest step or update; undefined without either. `compact`: a phone's
 *  narrow card, where the time alone follows the history mark ("3 min. ago"). */
export function lastActive(session: Pick<Session, "activity_at" | "updated_at"> | undefined, now = Date.now(), compact = false): string | undefined {
  const at = session?.activity_at || session?.updated_at;
  const ts = at ? Date.parse(at) : NaN;
  if (!Number.isFinite(ts)) return undefined;
  if (compact) return ago(at, now, "short") || undefined;
  if (now - ts < 45_000) return t("assistant-tasks.handoff_active_now");
  const when = ago(at, now);
  return when ? t("assistant-tasks.handoff_last_active", { when }) : undefined;
}

function HandoffCard({ handoff }: { handoff: Handoff }) {
  const { mid, sid, todo, failure, wake } = handoff;
  const agent = mid && sid ? { mid, sid } : undefined;
  const session = useStore((s) => (agent ? sessionIn(s, agent.mid, agent.sid) : undefined));
  const closed = useStore((s) => Boolean(todo && s.todos.find((x) => x.id === todo)?.done_at));
  useNow(60_000, Boolean(agent)); // "last active" moves on by the minute
  const title = useAgentTitle(mid, sid ?? "") || handoff.agentTitle?.trim() || handoff.title || t("assistant-tasks.task_fallback");
  const interactive = Boolean(agent || todo);
  const state = session ? stateOf(session) : undefined;
  // a turn the model service cut off, while the task is open: the card says so with why (the row in Needs you continues it)
  const cut = !closed ? interruption(session) : undefined;
  const phone = useMedia(PHONE);
  const active = !phone ? lastActive(session, Date.now(), phone) : undefined;
  const statusNode = agent ? (
    <span className="inline-flex min-w-0 items-center gap-1.5 text-label leading-4 text-ink-2">
      {active && !cut && <span className="max-w-28 truncate text-ink-3">{active}</span>}
      {active && !cut && state && <span aria-hidden className="shrink-0 text-ink-3">·</span>}
      {cut ? (
        <span data-handoff-interrupted className="inline-flex max-w-44 min-w-0 items-center gap-1 text-label text-red">
          <Icon name="info" size={12} className="shrink-0" />
          <span className="truncate">{`${TODO_STATUS_INFO.interrupted.label} · ${cut.reason}`}</span>
        </span>
      ) : state ? (
        <span data-handoff-state={state} className={cx("inline-flex shrink-0 items-center gap-1 text-label leading-4", state === "needs_you" ? "text-attention" : "text-ink-2")}>
          <StatusMark state={state} size="sm" label={false} />
          <span>{stateName(state)}</span>
        </span>
      ) : !active ? (
        <span className="truncate text-label leading-4 text-ink-3">{t("assistant-tasks.handoff_not_active")}</span>
      ) : null}
    </span>
  ) : failure ? null : handoff.ended ? (
    <span className="truncate text-label leading-4 text-ink-3">{todo ? t("assistant-tasks.handoff_closed") : t("assistant-tasks.handoff_gone")}</span>
  ) : handoff.launch === "starting" ? (
    <span className="inline-flex items-center gap-1.5 truncate text-label leading-4 text-ink-3">
      <Spinner size={12} className="text-status-working" />
      <span>{t("assistant-tasks.starting_agent")}</span>
    </span>
  ) : handoff.launch ? (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-label leading-4 text-ink-2">
      <Icon name="clock" size={12} className="shrink-0" />
      <span>{launchLabel(handoff.launch)}</span>
    </span>
  ) : <span className="text-label text-ink-2">{stateName("not_started")}</span>;

  const detailNode = !agent && failure ? (
    <span data-handoff-failure className="min-w-0 break-words text-label leading-4 text-red">
      {startFailureCardLine(failure, interactive, handoff.failureCode)}
    </span>
  ) : handoff.waitDetail && !handoff.ended ? (
    <span data-handoff-prerequisite className="min-w-0 text-label leading-4 text-ink-2 [overflow-wrap:anywhere]">{handoff.waitDetail}</span>
  ) : handoff.why ? (
    <span data-handoff-why className="min-w-0 text-label leading-4 text-ink-3 [overflow-wrap:anywhere]">{t("assistant-tasks.new_agent_why", { why: handoff.why })}</span>
  ) : undefined;

  const size = 15;
  const lead = session ? <SessionMark s={session} size={size} decorative />
    : <Icon name="todo" size={size} />;
  const data = { "data-handoff-card": agent ? `${agent.mid}/${agent.sid}` : todo ? `todo:${todo}` : handoff.key,
    "data-handoff-launch": !agent && !failure && !handoff.ended ? handoff.launch : undefined };
  const launchLabelText = !agent && handoff.launch && !failure && !handoff.ended ? launchLabel(handoff.launch) : undefined;
  const launchDescription = launchLabelText ? [title, launchLabelText, handoff.waitDetail].filter(Boolean).join(" · ") : undefined;
  const tooltip = agent ? `${title} · ${shortSessionId(agent.sid)}` : launchDescription ?? title;
  return <WorkHandoffCard agent={agent} todo={todo} wake={wake} lead={lead} title={title} status={statusNode}
    preview={handoff.preview} detail={detailNode} tooltip={tooltip} ariaLabel={launchDescription} data={data} />;
}

/** The cards of one feed line, stacked in a compact group: one per Agent, no heading over them. */
export function HandoffCards({ handoffs }: { handoffs: Handoff[] }) {
  if (handoffs.length === 0) return null;
  return (
    <StreamCardGroup data={{ "data-handoff-cards": handoffs.length }}>
      {handoffs.map((h) => <HandoffCard key={h.key} handoff={h} />)}
    </StreamCardGroup>
  );
}
