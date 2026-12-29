import { isHeldLevel, ownerAtOnce } from "./attention";
import type { AnsweredCard } from "./store-interactions";
import { openAsk, type SessionLookup, type Todo } from "./todos";
import type { A2APairingRequest, ExternalDecision, Interaction, RoomPrompt, Session } from "./types";
import type { InteractiveTerminalWait } from "./interactive-terminals";
import { interactionCanAnswer } from "./format";
import { isPersonalTodo, personalReminderDue } from "./todo-actions";

export type TaskOwnerAction =
  | { kind: "personal"; id: string; revision: string }
  | { kind: "question" | "recovery"; id: string; revision: string };

export type OwnerAction =
  | { kind: "room_question"; id: string; revision: string; room: string; prompt: RoomPrompt }
  | { kind: "interaction"; id: string; revision: string; interaction: Interaction }
  | { kind: "decision"; id: string; revision: string; decision: ExternalDecision }
  | { kind: "task_action"; id: string; revision: string; todo: Todo; action: TaskOwnerAction }
  | { kind: "pairing"; id: string; revision: string; pairing: A2APairingRequest }
  | { kind: "terminal_input"; id: string; revision: string; terminal: InteractiveTerminalWait };

export function taskOwnerAction(todo: Todo, now: number): TaskOwnerAction | undefined {
  const attention = todo.view?.attention;
  const view = todo.view;
  if (view?.next_actor !== "owner" || attention?.reason_code === "read_only") return;
  // a parent says for its subtask that it stopped, or did not start; the question is the subtask's own
  if (view.section === "needs_you" && view.since && !view.line?.args?.step &&
      (view.reason === "interrupted" || view.reason === "failed_start" && view.asks?.some((ask) => ask.kind === "retry"))) {
    return { kind: "recovery", id: view.reason, revision: view.since };
  }
  if (todo.done_at || attention?.state !== "actionable" || !attention.revision || !attention.primary_action_id) return;
  const actions = todo.view?.actions ?? [];
  if (!actions.some((action) => action.id === attention.primary_action_id)) return;
  const complete = actions.find((action) => action.id && action.kind === "complete_plain_todo");
  if (complete && isPersonalTodo(todo) && personalReminderDue(todo, now)) return { kind: "personal", id: complete.id, revision: attention.revision };
  const answer = actions.find((action) => action.id === attention.primary_action_id && action.kind === "answer_question");
  const ask = openAsk(todo);
  if (ask && answer?.ask_id && answer.round && todo.view?.asks?.some((ask) => ask.id === answer.ask_id &&
      ask.home === "todo" && ask.round === answer.round && !ask.interaction && (ask.options?.length || answer.form_ref === "ask.questions")) &&
      (answer.form_ref === "ask.questions" ? ask.questions?.length : ask.options?.length)) {
    // its version is when it was asked: a to-do that changes for another reason asks nothing new
    return { kind: "question", id: answer.id, revision: answer.round };
  }
}

function canActOnInteraction(ix: Interaction, session: Session | undefined): boolean {
  if (ix.kind === "plan" || ix.interactive_terminal_id) return false;
  return ix.connection !== undefined || !session || interactionCanAnswer(ix, session);
}

const workerRunsCache = new WeakMap<readonly Todo[], { active: ReadonlyMap<string, number>; closed: ReadonlyMap<string, number> }>();
const workerKey = (manager: string | undefined, mid: string, sid: string) => JSON.stringify([manager ?? "", mid, sid]);

function workerRuns(todos: readonly Todo[]) {
  let cached = workerRunsCache.get(todos);
  if (!cached) {
    const active = new Map<string, number>();
    const closed = new Map<string, number>();
    for (const todo of todos) for (const agent of todo.agents ?? []) {
      if (agent.dismissed_at) continue;
      const worker = workerKey(todo.manager, agent.machine_id, agent.session_id);
      if (todo.done_at) {
        closed.set(worker, Math.max(closed.get(worker) ?? 0, Date.parse(todo.done_at)));
      } else if (!agent.released_at) {
        active.set(worker, Math.max(active.get(worker) ?? 0, Date.parse(agent.linked_at) || 0));
      }
    }
    cached = { active, closed };
    workerRunsCache.set(todos, cached);
  }
  return cached;
}

/** A retained card from a closed worker belongs to that run until a later open binding takes ownership. */
function activeOwnerInteractions(interactions: readonly Interaction[], todos: readonly Todo[], now: number): Interaction[] {
  if (!interactions.length) return [];
  const { active, closed } = workerRuns(todos);
  const seen = new Set<string>();
  return interactions.filter((ix) => {
    const created = Date.parse(ix.created_at ?? "");
    // A script's request is on no session: it has a page of its own (card-focus.ts requestRoute).
    if (!ix.id || !ix.machine_id || typeof ix.session_id !== "string" || !Number.isFinite(created) ||
        ix.supervisor_pending || ix.expires_at && !(Date.parse(ix.expires_at) > now) ||
        ix.kind === "question" && !ix.questions?.some((question) => question.question.trim()) ||
        ix.kind === "elicitation" && !ix.elicitation) return false;
    const worker = workerKey(ix.manager, ix.machine_id, ix.session_id);
    const ended = closed.get(worker);
    if (ended !== undefined && created <= ended && !(active.has(worker) && active.get(worker)! <= created && active.get(worker)! >= ended)) return false;
    if (seen.has(ix.id)) return false;
    seen.add(ix.id);
    return true;
  });
}

export interface OwnerCardContext {
  todos: readonly Todo[];
  lookup: SessionLookup;
  answered?: Record<string, AnsweredCard>;
  /** The hub grades its pushes: a held level waits without asking. */
  pushGrading?: boolean;
  now?: number;
}

/** The cards that wait for the owner now. The one rule behind the badge, every "Needs you" count, the chat's "N more need
 *  you" and voice: a card one of them shows as waiting is waiting in all of them. */
export function ownerInteractions(interactions: readonly Interaction[], context: OwnerCardContext): Interaction[] {
  const { todos, lookup, answered = {}, pushGrading, now = Date.now() } = context;
  return activeOwnerInteractions(interactions, todos, now).filter((ix) => {
    const session = lookup(ix.machine_id, ix.session_id);
    // The manager sends the row without `quiet` while an owner's card waits; one from before that, or a row read earlier,
    // still says it.
    return answered[ix.id]?.ix.created_at !== ix.created_at && !session?.hidden_by_directory &&
      (!pushGrading || !isHeldLevel(ix.push_level)) &&
      (!session?.quiet || ownerAtOnce(ix)) && canActOnInteraction(ix, session);
  });
}
