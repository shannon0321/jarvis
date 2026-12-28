import { taskOwnerAction, type TaskOwnerAction } from "./owner-actions";
import { byTime } from "./times";
import { dockAgents, makeSessionLookup, withInteractionLookup, type SessionLookup, type Todo } from "./todos";
import { homeKey } from "./folded-rows";
import type { Interaction, Session } from "./types";

/**
 * What waits for the owner, each request in one place, and the Agents at work that belong to no task. A task is one row
 * whatever its Agents: they are not listed on their own. Where every other task stands is the mission's (lib/mission.ts).
 */
type InteractionList = [Interaction, ...Interaction[]];

export type OwnerActionRow =
  | { kind: "task"; key: string; todo: Todo; asks: InteractionList }
  | { kind: "agent"; key: string; session: Session; asks: InteractionList }
  | { kind: "task_action"; key: string; todo: Todo; asks: []; action: TaskOwnerAction };

export interface AssistantEntries {
  needsYou: OwnerActionRow[];
  /** At work, opened by hand: no task has them. */
  agents: Session[];
}

export interface AssistantEntriesInput {
  todos: readonly Todo[];
  /** Tasks whose pending decision cards are already displayed in the tray. */
  decisionTodos?: ReadonlySet<string>;
  /** Every session, as the lists show them (answered cards applied). */
  sessions: Session[];
  /** Pending cards. */
  interactions: Interaction[];
  /** Looks up a task's agents; defaults to `sessions`. */
  lookup?: SessionLookup;
  now?: number;
}

const sessionKey = (mid: string, sid: string) => `${mid}/${sid}`;

const actionableTodosCache = new WeakMap<readonly Todo[], readonly Todo[]>();

function actionableTodos(todos: readonly Todo[]): readonly Todo[] {
  let cached = actionableTodosCache.get(todos);
  if (!cached) {
    cached = todos
      .filter((todo) => !todo.done_at || todo.view?.next_actor === "owner")
      .sort((a, b) => byTime(a.created_at, b.created_at) || a.id.localeCompare(b.id));
    actionableTodosCache.set(todos, cached);
  }
  return cached;
}

export function assistantEntries(input: AssistantEntriesInput): AssistantEntries {
  const { sessions, interactions, now = Date.now() } = input;
  const lookup = withInteractionLookup(input.lookup ?? makeSessionLookup(sessions), interactions);
  const todos = actionableTodos(input.todos);
  const asksOf = new Map<string, Interaction[]>();
  for (const ix of [...interactions].sort((a, b) => byTime(a.created_at, b.created_at) || a.id.localeCompare(b.id))) {
    if (ix.supervisor_pending) continue;
    // a child session's card is asked under its parent (#5120): the parent's task or Agent row holds it
    const k = homeKey(ix);
    asksOf.set(k, [...(asksOf.get(k) ?? []), ix]);
  }

  const asking: OwnerActionRow[] = [];
  const deciding: OwnerActionRow[] = [];
  const folded = new Set<string>();
  const placedAsks = new Set<string>();
  const activeAgents = (todo: Todo) => (todo.done_at ? [] : (todo.agents ?? []).filter((a) => !a.released_at));
  // One home per request (AGENTS/design/DESIGN_SYSTEM.md 4.8): an Agent several of these tasks list asks under one of them,
  // the task the hub ties its session to (`todo`), else the first that lists it. The others neither repeat its cards nor
  // wait on the user for them; they are in progress.
  const listing = new Map<string, string[]>();
  for (const todo of todos) for (const a of activeAgents(todo)) {
    const k = sessionKey(a.machine_id, a.session_id);
    const ids = listing.get(k) ?? [];
    if (!ids.includes(todo.id)) listing.set(k, [...ids, todo.id]);
  }
  const homeOf = (mid: string, sid: string): string | undefined => {
    const ids = listing.get(sessionKey(mid, sid));
    const tied = lookup(mid, sid)?.todo?.id;
    return tied && ids?.includes(tied) ? tied : ids?.[0];
  };
  for (const todo of todos) {
    const active = activeAgents(todo);
    // what the task waits on the user for: its own Agents' cards (an Agent another task holds asks there), and those the
    // view lists, such as one a released worker still waits on
    const asks = todo.done_at ? [] : active.filter((a) => homeOf(a.machine_id, a.session_id) === todo.id)
      .flatMap((a) => asksOf.get(sessionKey(a.machine_id, a.session_id)) ?? []);
    for (const ask of todo.done_at ? [] : todo.view?.asks ?? []) {
      const ix = ask.interaction ? lookup.interaction?.(ask.interaction) : undefined;
      const home = ix && homeOf(ix.machine_id, ix.session_id);
      if (ix && !ix.supervisor_pending && (!home || home === todo.id) && !asks.some((card) => card.id === ix.id)) asks.push(ix);
    }
    asks.sort((a, b) => byTime(a.created_at, b.created_at) || a.id.localeCompare(b.id));
    const key = `task:${todo.id}`;
    const [first, ...others] = asks.filter((ix) => !placedAsks.has(ix.id));
    const action = !input.decisionTodos?.has(todo.id) ? taskOwnerAction(todo, now) : undefined;
    if (first) {
      asking.push({ kind: "task", key, todo, asks: [first, ...others] });
      for (const ask of [first, ...others]) placedAsks.add(ask.id);
    } else if (action) deciding.push({ kind: "task_action", key, todo, asks: [], action });
    for (const agent of active) folded.add(sessionKey(agent.machine_id, agent.session_id));
    for (const ask of asks) folded.add(sessionKey(ask.machine_id, ask.session_id));
  }

  const agents: Session[] = [];
  for (const { session, state } of dockAgents(sessions.map((s) => lookup(s.machine_id, s.session_id) ?? s), input.todos)) {
    const k = sessionKey(session.machine_id, session.session_id);
    if (folded.has(k)) continue;
    const [first, ...others] = (asksOf.get(k) ?? []).filter((ask) => !placedAsks.has(ask.id));
    if (first) {
      asking.push({ kind: "agent", key: `agent:${k}`, session, asks: [first, ...others] });
      for (const ask of [first, ...others]) placedAsks.add(ask.id);
    } else if (state !== "needs_you") agents.push(session);
  }
  return { needsYou: [...asking.sort((a, b) => byTime(a.asks[0]?.created_at, b.asks[0]?.created_at)), ...deciding], agents };
}
