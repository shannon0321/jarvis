// Single source of truth for the global "Needs you" ("要你处理") count and label.
// The mission (views/cockpit/mission-context.tsx) is worked out from this one selector, and the browser tab's title, Main's row and
// the tray over its message box read the mission, so counts and naming never diverge or double-count across tasks, agents, asks,
// decisions, and pairings.
import { useEffect, useMemo, useReducer } from "react";
import { usePairingRequests } from "./a2a-pairing";
import { assistantEntries, type AssistantEntries } from "./assistant-entries";
import { decisionTrays, isActionable, useDecisions } from "./decisions";
import { useInteractiveTerminals, type InteractiveTerminalWait } from "./interactive-terminals";
import { useChosenManager, useShownManager } from "./manager-choice";
import { installedManagers, multiManager, ownerIn, useRoster } from "./managers";
import { answeredLookup, answeredSessions } from "./session-answers";
import { SESSIONS_LIST_FEATURE } from "./session-list";
import { directoryVisibleCards, useAgentSessions } from "./sessions";
import { ownerInteractions, type OwnerAction } from "./owner-actions";
import { stateCount, stateName } from "./state-labels";
import { useHeldDecisions, withHeld } from "./seal";
import { useRooms } from "./rooms";
import type { RoomRow } from "./types";
import { useStore } from "./store";
import type { AnsweredCard } from "./store-interactions";
import { isPersonalTodo } from "./todo-actions";
import { useTodoMinute } from "./todo-owner-needs";
import { makeSessionLookup, type SessionLookup, type Todo } from "./todos";
import type { A2APairingRequest, ExternalDecision, Interaction, Session } from "./types";

const EMPTY_TODOS: Todo[] = [];
const EMPTY_SESSIONS: Session[] = [];
const EMPTY_SESSIONS_MAP: Record<string, Session[]> = {};
const EMPTY_TASK_ROWS: Record<string, Session> = {};
const EMPTY_INTERACTIONS: Interaction[] = [];
const EMPTY_ANSWERED: Record<string, AnsweredCard> = {};
const EMPTY_STRINGS: string[] = [];

/** Unified display name for "Needs you" ("要你处理") across all surfaces. */
export function needsYouLabel(): string {
  return stateName("needs_you");
}

/** Unified count description ("{count} 个要你处理" / "{count} needs you"). */
export function needsYouCountLabel(count: number): string {
  return stateCount("needs_you", count);
}

export interface ComputeNeedsYouInput {
  rooms?: readonly RoomRow[];
  todos: Todo[];
  sessions: Session[];
  taskRows?: Record<string, Session>;
  interactions: Interaction[];
  answered?: Record<string, AnsweredCard>;
  decisionsNeeds: ExternalDecision[];
  pairingRequests: A2APairingRequest[];
  terminalWaits?: InteractiveTerminalWait[];
  pushGrading?: boolean;
  now?: number;
}

export interface NeedsYouResult {
  count: number;
  entries: AssistantEntries;
  actions: OwnerAction[];
}

function buildLookup(sessions: Session[], taskRows: Record<string, Session> | undefined): SessionLookup {
  const base = makeSessionLookup(sessions);
  if (!taskRows || !Object.keys(taskRows).length) return base;
  return (mid, sid) => base(mid, sid) ?? taskRows[JSON.stringify([mid, sid])];
}

/** Pure single-source-of-truth computation for the "Needs you" count and rows. */
export function computeNeedsYou(input: ComputeNeedsYouInput): NeedsYouResult {
  const now = input.now ?? Date.now();
  const answered = input.answered ?? EMPTY_ANSWERED;
  const effectiveSessions = answeredSessions(input.sessions, input.interactions, answered);
  const lookupBase = answeredLookup(buildLookup(effectiveSessions, input.taskRows), input.interactions, answered);
  const activeInteractions = ownerInteractions(input.interactions,
    { todos: input.todos, lookup: lookupBase, answered, pushGrading: input.pushGrading, now });

  const decisions = [...new Map(input.decisionsNeeds.filter((d) => isActionable(d, now) && d.id && d.state_hash && d.card.actions.some((action) => action.id))
    .map((d) => [d.id, d])).values()];
  const pairings = [...new Map(input.pairingRequests.filter((p) => p.peer_id && p.requested_at &&
    p.state === "pending_approval" && Date.parse(p.expires_at) > now).map((p) => [p.peer_id, p])).values()];
  // a task asks through its decision, never a second time by itself
  const decisionTodos = new Set(decisions.flatMap((d) => (d.todo_id ? [d.todo_id] : [])));
  const terminals = (input.terminalWaits ?? []).filter((row) =>
    row.waiting && row.id && row.machine_id && row.session_id && row.started_at && row.terminal_url &&
    !input.todos.some((todo) => todo.id === row.todo_id && todo.done_at));
  const entries = assistantEntries({
    todos: input.todos,
    sessions: effectiveSessions,
    interactions: activeInteractions,
    lookup: lookupBase,
    now,
    decisionTodos,
  });

  const taskAskIDs = new Set(entries.needsYou.flatMap((item) => item.asks.map((ask) => ask.id)));
  const standaloneAsks = activeInteractions.filter((ix) => !taskAskIDs.has(ix.id));
  const toAction = (ix: Interaction): OwnerAction =>
    ({ kind: "interaction", id: ix.id, revision: ix.created_at!, interaction: ix });
  const actions: OwnerAction[] = [
    ...entries.needsYou.flatMap((item): OwnerAction[] => item.kind === "task_action"
      ? [{ kind: "task_action", id: item.todo.id, revision: item.action.revision, todo: item.todo, action: item.action }]
      : item.asks.map(toAction)),
    ...standaloneAsks.map(toAction),
    ...(input.rooms ?? []).flatMap((room) => (room.prompts ?? []).map((prompt): OwnerAction => ({
      kind: "room_question", room: room.id, id: prompt.line, revision: prompt.at, prompt,
    }))),
    ...decisions.map((decision): OwnerAction => ({ kind: "decision", id: decision.id, revision: decision.state_hash, decision })),
    ...pairings.map((pairing): OwnerAction => ({ kind: "pairing", id: pairing.peer_id, revision: pairing.requested_at, pairing })),
    ...terminals.map((terminal): OwnerAction => ({ kind: "terminal_input", id: terminal.id, revision: terminal.started_at!, terminal })),
  ];
  return { count: actions.length, entries, actions };
}

/**
 * Shared React selector for "Needs you" ("要你处理"), consumed by the cockpit (views/cockpit/mission-context.tsx). It has what the
 * lists read so far say: a number to show comes from the mission, which has none until each of them was read.
 */
export function useNeedsYou(): NeedsYouResult {
  const manager = useShownManager();
  const { rooms } = useRooms();
  const picked = useChosenManager();
  const roster = useRoster();
  const multi = multiManager(roster);
  const scopeHas = useMemo(() => {
    if (!roster && picked) return (m: string | undefined) => m === picked;
    if (!multi) return () => true;
    const ids = new Set(installedManagers(roster).map((m) => m.id));
    return (m: string | undefined) => ownerIn(roster, m) === manager || (!m && !ids.has(manager));
  }, [roster, picked, multi, manager]);

  const rawTodos = useStore((s) => s?.todos) ?? EMPTY_TODOS;
  const rawSessionsMap = useStore((s) => s?.sessions) ?? EMPTY_SESSIONS_MAP;
  const rawSummaries = useStore((s) => s?.sessionSummaries) ?? EMPTY_SESSIONS;
  const taskRows = useStore((s) => s?.taskRows) ?? EMPTY_TASK_ROWS;
  const rawInteractions = useStore((s) => s?.interactions && directoryVisibleCards(s.interactions)) ?? EMPTY_INTERACTIONS;
  const answered = useStore((s) => s?.answered) ?? EMPTY_ANSWERED;
  const features = useStore((s) => s?.features) ?? EMPTY_STRINGS;
  const pushGrading = Boolean(useStore((s) => s?.pushGrading));
  const agentSessions = useAgentSessions() ?? EMPTY_SESSIONS;

  const bounded = features.includes(SESSIONS_LIST_FEATURE);
  const minute = useTodoMinute();
  const terminalWaits = useInteractiveTerminals();

  const sharedDecisions = useDecisions(manager);
  const pairingRequests = usePairingRequests(manager);
  const held = useHeldDecisions();
  const decisionsNeeds = useMemo(
    () => withHeld(decisionTrays(sharedDecisions.list, Date.now()).needs, held, manager),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- minute wakes snoozed decisions
    [sharedDecisions.list, held, manager, minute],
  );

  const scopedTodos = useMemo(
    () => (multi || (!roster && picked) ? rawTodos.filter((td) => scopeHas(td.manager)) : rawTodos),
    [rawTodos, multi, roster, picked, scopeHas],
  );
  const scopedInteractions = useMemo(
    () => (multi || (!roster && picked) ? rawInteractions.filter((ix) => scopeHas(ix.manager)) : rawInteractions),
    [rawInteractions, multi, roster, picked, scopeHas],
  );
  const scopedSessions = useMemo(() => {
    const storeRows = bounded ? rawSummaries : Object.values(rawSessionsMap).flat();
    const base = storeRows.length > 0 ? storeRows : agentSessions;
    return multi || (!roster && picked) ? base.filter((row) => scopeHas(row.manager)) : base;
  }, [bounded, rawSummaries, rawSessionsMap, agentSessions, multi, roster, picked, scopeHas]);


  const [reminderTick, reminderElapsed] = useReducer((n: number) => n + 1, 0);
  const reminderNow = useMemo(() => Date.now(), [scopedTodos, reminderTick, minute]);
  useEffect(() => {
    let next = Infinity;
    for (const todo of scopedTodos) {
      const at = Date.parse(todo.remind_at ?? "");
      if (!todo.done_at && isPersonalTodo(todo) && at > reminderNow) next = Math.min(next, at);
    }
    if (!Number.isFinite(next)) return;
    const timer = setTimeout(reminderElapsed, Math.max(0, Math.min(next - Date.now(), 2_147_483_647)));
    return () => clearTimeout(timer);
  }, [scopedTodos, reminderNow]);
  return useMemo(
    () => computeNeedsYou({
      rooms, todos: scopedTodos,
      sessions: scopedSessions,
      taskRows,
      interactions: scopedInteractions,
      answered,
      decisionsNeeds,
      pairingRequests,
      terminalWaits,
      pushGrading,
      now: Date.now(),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- minute turns an overdue wait into a nudge
    [
      rooms, scopedTodos,
      scopedSessions,
      taskRows,
      scopedInteractions,
      answered,
      decisionsNeeds,
      pairingRequests,
      terminalWaits,
      pushGrading,
      minute,
      reminderTick,
    ],
  );
}
