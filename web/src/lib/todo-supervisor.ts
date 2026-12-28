// A to-do's supervisor and assigned workers, shared by the conversation status card and the to-do page.
//
// The hub's shape: the root to-do has an agent row with `source: "leader"`, its supervisor. Each worker is a to-do of its
// own whose agent row has `source: "worker"` and `via` the root's id, and whose ledger (`supervision.supervisor`) names
// the supervisor as "<machine>/<session>". The supervisor's verdicts on a worker are that worker's reviews; once it has
// checked everything, the root waits for the main conversation's review (`pending_review` since `pending_since`), whose
// verdicts are the root's own reviews.
import { t } from "../i18n";
import { mainConversation } from "./conversation-role";
import type { Route } from "./router";
import { acceptanceStands, controlWaitLabel, latestReview, reviewState } from "./supervision";
import { memberAgents } from "./todo-members";
import { ancestorsOf } from "./todo-parts";
import type { TodoActor } from "./todo-view-wire";
import { isCancelled, type Todo, type TodoAgent } from "./todos";
import type { AssistantInfo, Interaction, Session, TodoConversationRef } from "./types";

const ref = (a: Pick<TodoAgent, "machine_id" | "session_id">) => `${a.machine_id}/${a.session_id}`;
const ms = (iso: string | null | undefined) => {
  const v = iso ? Date.parse(iso) : NaN;
  return Number.isFinite(v) ? v : undefined;
};
/** Still on its to-do: neither released nor dismissed. */
const onIt = (a: TodoAgent) => !a.released_at && !a.dismissed_at;

/** The current assignment, with an exact Main match for managers that sent only the ledger reference. */
export function supervisingConversation(todo: Pick<Todo, "supervision" | "view">, assistant: AssistantInfo | null): TodoConversationRef | undefined {
  const main = mainConversation(assistant);
  return todo.view?.supervising_conversation ??
    (main && main.sid === todo.supervision?.supervisor ? { conversation_id: main.sid, is_main: true } : undefined);
}

export function supervisionBy(conversation: TodoConversationRef | undefined): string {
  if (conversation?.is_main) return t("todos.verdict_by_main");
  return conversation?.title ? t("todos.supervised_by", { title: conversation.title }) : t("todos.verdict_by_persona");
}

/** A Persona chat with a known address, distinct from the Main page. */
export function sideConversationRoute(conversation: TodoConversationRef | undefined): Extract<Route, { name: "session" }> | undefined {
  if (conversation?.is_main === false && conversation.machine_id) {
    return { name: "session", mid: conversation.machine_id, sid: conversation.conversation_id };
  }
}

/** Who is at work now on what a Worker session did. Undefined while nobody is: how its supervision stands is the task's to say. */
export function workerSupervision(
  session: Session, todos: readonly Todo[], interactions: readonly Interaction[], main?: string,
): { todo: Todo; state: "processing" | "main" | "owner" } | undefined {
  if (!session.todo || session.archived) return undefined;
  const todo = todos.find((item) => item.id === session.todo?.id);
  const sup = todo?.supervision;
  if (!todo || !sup?.supervisor || todo.done_at || isCancelled(todo)) return undefined;
  const member = todo.agents?.find((a) => ref(a) === ref(session) && onIt(a) && a.source !== "review");
  if (!member) return undefined;
  const root = rootOf(todo, todos), over = ancestorsOf(todo, todos);
  if (main && [todo, root, ...over].some((item) => item?.view?.asks?.some((ask) =>
    interactions.some((ix) => ix.id === ask.interaction && ix.session_id === main && !ix.supervisor_pending && !ix.delegating)))) {
    return { todo, state: "owner" };
  }
  const own = interactions.filter((ix) => ref(ix) === ref(session));
  // An approval, a plan or a terminal dialog is the owner's to answer on its card here: no supervision line may say that
  // someone else has it, or that there is nothing to do.
  if (own.some((ix) => ["permission", "plan", "screen"].includes(ix.kind) && !ix.supervisor_pending)) return undefined;
  if (sup.state === "ready_for_main_closeout" || sup.escalation || todo.view?.reason === "persona_working") return { todo, state: "main" };
  if (member.source === "leader" || ref(session) === sup.supervisor) return undefined;
  const supervisorPending = own.some((ix) => ix.supervisor_pending && ix.kind === "question"); // the one kind it can answer
  // whoever leads what it is part of: the goal it works for, and a topic or goal over it with a supervisor Agent of its own
  const leading = [root, ...over.filter((item) => item.id !== root?.id && supervisorOf(item))];
  if (main && (
    sup.supervisor === main && supervisorPending ||
    leading.some((item) => item && !item.done_at && (item.view?.reason === "persona_working" ||
      item.supervision?.escalation && (item.supervision.above || item.origin) === main))
  )) return { todo, state: "main" };
  if (!parseSupervisorRef(sup.supervisor)) return undefined;
  if (sup.run_started_at || supervisorPending) return { todo, state: "processing" };
  const review = reviewState(todo);
  if (controlWaitLabel(todo) || review === "parked" || sup.next_check_at) return undefined;
  const lastHandled = Math.max(ms(sup.runs?.at(-1)?.at) ?? 0, ms(sup.reviews?.at(-1)?.at) ?? 0);
  const report = sup.progress;
  const reportedAt = report && report.kind !== "progress" ? ms(report.at) : undefined;
  const pendingAt = review === "pending_review" ? ms(sup.pending_since) : undefined;
  const stoppedAt = session.state === "idle" || session.state === "unread" || session.turn_error ? ms(session.state_since) : undefined;
  const since = Math.max(reportedAt ?? 0, pendingAt ?? 0, stoppedAt ?? 0);
  return session.state !== "working" && since > Math.max(lastHandled, ms(member.linked_at) ?? 0) ? { todo, state: "processing" } : undefined;
}

/** Parse a `<machine>/<session>` supervisor reference into its parts; undefined for conversation IDs such as `"main"`. */
export function parseSupervisorRef(value: string | undefined): { machine_id: string; session_id: string } | undefined {
  if (!value) return undefined;
  const slash = value.indexOf("/");
  if (slash <= 0 || slash >= value.length - 1) return undefined;
  return { machine_id: value.slice(0, slash), session_id: value.slice(slash + 1) };
}

/** The to-do's supervisor: its leader row still on it, the latest linked when there are several. */
export function supervisorOf(todo: Pick<Todo, "agents">): TodoAgent | undefined {
  let best: TodoAgent | undefined;
  for (const a of todo.agents ?? []) if (a.source === "leader" && onIt(a) && (!best || (ms(a.linked_at) ?? 0) >= (ms(best.linked_at) ?? 0))) best = a;
  return best;
}

/** The to-do's active supervisor Agent, else the most recently linked former supervisor Agent. */
export function latestSupervisorOf(todo: Pick<Todo, "agents">): TodoAgent | undefined {
  const active = supervisorOf(todo);
  if (active) return active;
  let best: TodoAgent | undefined;
  for (const a of todo.agents ?? []) if (a.source === "leader" && (!best || (ms(a.linked_at) ?? 0) >= (ms(best.linked_at) ?? 0))) best = a;
  return best;
}

/** The final verdict names its author. A list row carries only the latest review, and old reviews lack a reviewer. */
export function acceptanceActor(todo: Todo): TodoActor | undefined {
  if (!acceptanceStands(todo)) return undefined;
  const verdict = todo.supervision_log?.verdict;
  if (verdict?.final) return verdict.by;
  const review = latestReview(todo.supervision);
  if (review?.by === "hub" || review?.by === "judge") return { kind: "hub" };
  const run = parseSupervisorRef(review?.reviewer ?? todo.supervision?.supervisor);
  return run ? { kind: "run", run } : { kind: "persona" };
}

/** A supervisor who accepted a piece keeps the link even after a handover. A Main or Hub verdict leaves its supervisor in place. */
export function supervisionAgentOf(todo: Todo, todos: readonly Todo[]): TodoAgent | undefined {
  const run = acceptanceActor(todo)?.run ?? parseSupervisorRef(todo.supervision?.supervisor);
  if (!run) return todo.supervision?.supervisor ? undefined : latestSupervisorOf(todo);
  const match = (a: TodoAgent) => ref(a) === ref(run);
  return todo.agents?.find(match) ?? rootOf(todo, todos)?.agents?.find(match)
    ?? { ...run, linked_at: todo.created_at, source: "leader" };
}

/** The worker to-dos of a supervised root, oldest first: a worker row names the root (`via`), or the ledger names one of
 *  its supervisors, current or earlier. The root itself never is one, nor is another task the same supervisor was put on. */
export function workersOf(root: Todo, todos: readonly Todo[]): Todo[] {
  const leaders = new Set((root.agents ?? []).filter((a) => a.source === "leader").map(ref));
  return todos
    .filter((w) => w.id !== root.id && ((w.agents ?? []).some((a) => a.source === "worker" && a.via === root.id) ||
      !(w.agents ?? []).some((a) => a.source === "leader") && leaders.has(w.supervision?.supervisor ?? "")))
    .sort((a, b) => (ms(a.created_at) ?? 0) - (ms(b.created_at) ?? 0) || a.id.localeCompare(b.id));
}

/** A to-do's sub-tasks, oldest first: its steps (the to-dos whose `part_of` names it) and, when it is a supervised root,
 *  its workers, each once. A parent whose work runs on these shows them, and their Agents, on its page. */
export function subtasksOf(todo: Todo, todos: readonly Todo[], role: SupervisionRole | undefined): Todo[] {
  const byId = new Map<string, Todo>();
  const steps = todos.filter((t) => t.part_of === todo.id && t.id !== todo.id);
  for (const t of [...steps, ...(role?.kind === "root" ? role.workers : [])]) if (!byId.has(t.id)) byId.set(t.id, t);
  return [...byId.values()].sort((a, b) => (ms(a.created_at) ?? 0) - (ms(b.created_at) ?? 0) || a.id.localeCompare(b.id));
}

/** The root a worker works for: the to-do its worker row names, else the one whose supervisor its ledger names. A row
 *  may name a topic, whose supervisor Agent is on the goal over it: then that goal is the root. */
export function rootOf(todo: Todo, todos: readonly Todo[]): Todo | undefined {
  const via = (todo.agents ?? []).find((a) => a.source === "worker" && a.via && a.via !== todo.id)?.via;
  const named = via ? todos.find((x) => x.id === via) : undefined;
  const supervisor = todo.supervision?.supervisor;
  if (named) {
    const chain = [named, ...ancestorsOf(named, todos)];
    const leads = (x: Todo, by?: string) => (x.agents ?? []).some((a) => a.source === "leader" && (!by || ref(a) === by));
    return (supervisor ? chain.find((x) => leads(x, supervisor)) : undefined) ?? chain.find((x) => leads(x)) ?? named;
  }
  return supervisor ? todos.find((x) => x.id !== todo.id && (x.agents ?? []).some((a) => a.source === "leader" && ref(a) === supervisor)) : undefined;
}

/**
 * How a to-do takes part in supervision: `root`, a supervisor ran or runs it (a leader row, on it now or before), with
 * its workers; `worker`, a supervisor handed it out (a worker row, or a root in the list names it), with that root when
 * the list has it; undefined for every other to-do.
 */
export type SupervisionRole = { kind: "root"; workers: Todo[] } | { kind: "worker"; root?: Todo };

export function supervisionRole(todo: Todo, todos: readonly Todo[]): SupervisionRole | undefined {
  if ((todo.agents ?? []).some((a) => a.source === "leader")) return { kind: "root", workers: workersOf(todo, todos) };
  const root = rootOf(todo, todos);
  if (root || (todo.agents ?? []).some((a) => a.source === "worker")) return { kind: "worker", root };
  return undefined;
}

/** One of the two Agents on a supervised task and what it does now. */
export interface TurnPart { agent: TodoAgent; does: string }

/** What the Agent on an open task does while it has it: the round it was sent back in, or simply the work. */
export const workerDoes = ({ supervision: sup }: Pick<Todo, "supervision">) =>
  sup?.state === "rework" ? t("cockpit.turn_rework", { round: sup.round || 1 }) : t("cockpit.turn_working");

/** Whose move it is on an open task that one Agent works on and another supervises: who acts, then who waits for it. A task
 *  handed on in pieces names who leads it and who watches over them: the rest stand on their own rows. Undefined for any
 *  other task, where the one Agent is named already, and for one put off: its wait says what it is for. `asking`: a question
 *  of the task waits for the owner (lib/mission.ts). */
export function turnTaking(todo: Todo, todos: readonly Todo[], asking: boolean): TurnPart[] | undefined {
  const sup = todo.supervision;
  const agent = memberAgents(todo).find((a) => onIt(a) && a.source !== "review");
  if (todo.done_at || reviewState(todo) === "parked") return undefined;
  if (todos.some((x) => x.part_of === todo.id)) {
    const watcher = supervisorOf(todo);
    const over = [...agent ? [{ agent, does: t("cockpit.turn_leads") }] : [], ...watcher ? [{ agent: watcher, does: t("cockpit.turn_watches") }] : []];
    return over.length ? over : undefined;
  }
  const supervisor = sup && supervisionAgentOf(todo, todos);
  if (!agent || !supervisor || ref(agent) === ref(supervisor)) return undefined;
  const works = (does: string): TurnPart => ({ agent, does });
  const checks = (does: string): TurnPart => ({ agent: supervisor, does });
  if (asking) return [works(t("cockpit.turn_awaits_owner")), checks(t("cockpit.turn_awaits_work"))];
  if (sup.state === "ready_for_main_closeout") return [checks(t("cockpit.turn_checked")), works(t("cockpit.turn_handed_in"))];
  // the round counts what was sent back: what is being checked is the next one
  if (handedIn(todo)) return [checks(t("cockpit.turn_checking", { round: (sup.round ?? 0) + 1 })), works(t("cockpit.turn_awaits_result"))];
  return [works(workerDoes(todo)), checks(t(sup.state === "rework" ? "cockpit.turn_sent_back" : "cockpit.turn_awaits_work"))];
}

/** Its work is in and nobody has accepted it: the hub says so, or its Agent stopped with a report that it is done. */
export const handedIn = (todo: Todo) => !todo.done_at &&
  (reviewState(todo) === "pending_review" || todo.supervision?.control_phase === "ready_for_review" || todo.view?.section !== "working" && reportedDone(todo));

/** Its Agent's latest report says done and no review has answered it yet. */
function reportedDone(w: Todo): boolean {
  const p = w.supervision?.progress;
  if (p?.kind !== "done") return false;
  const last = w.supervision?.reviews?.at(-1);
  return !last || !p.at || Date.parse(last.at) < Date.parse(p.at);
}
