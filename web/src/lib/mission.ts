// The one record of work every part of the cockpit reads: the right column, the folded strip and the chat's
// anchors. A task's zone is todo-place's; what needs the owner is needs-you's list of actions, so a
// number shown twice is the same number. Pure: the provider (views/cockpit/mission-context.tsx) feeds it the store.
import { taskOfAgent } from "./agent-tasks";
import { interactionAsk } from "./interaction-ask";
import { waitingAgent } from "./interactive-terminals";
import { currentLanguage, t } from "../i18n";
import { sessionTitle } from "./format";
import type { NeedsYouResult } from "./needs-you";
import type { OwnerAction } from "./owner-actions";
import { plainMarkdown } from "./plain-markdown";
import { timeMs } from "./times";
import { isPersonalTodo, personalReminderDue } from "./todo-actions";
import { taskLine } from "./todo-presentation";
import { stepsWords } from "./todo-steps";
import { countedAgents, isSupervisorAgent } from "./todo-members";
import { comparePlaced, placeOf, type TodoPlace } from "./todo-place";
import { todoStageIndex } from "./todo-stage";
import { handedIn } from "./todo-supervisor";
import { stateName } from "./state-labels";
import { MAX_PART_DEPTH } from "./todo-parts";
import { dependencyName, waitingOn } from "./task-dependencies";
import type { TodoDependency, TodoWait } from "./todo-view-wire";
import { closedUndone, compareSubtasks, heldDelivery, isCancelled, openAsk, todoClosedAt, type SessionLookup, type Todo } from "./todos";
import type { Interaction, Session } from "./types";
import { lookingLine, waitLine } from "./waits";

/** Longer than this without an event and it says so. */
export const QUIET_MS = 90_000;

/** One thing only the owner can answer. */
export interface MissionNeed {
  /** The action's identity and round: a new round is a new card. */
  key: string;
  action: OwnerAction;
  /** The question, in a line. */
  ask: string;
  /** Whose question: the task's title, else the Agent's. */
  from: string;
  /** When it was asked, ms (0: unknown). */
  at: number;
  todo?: Todo;
  parent?: Todo;
  session?: { mid: string; sid: string };
  /** The shared chat this request belongs to (lib/rooms.ts). */
  chat?: string;
}

/** One piece of work: a task (a goal with its steps is one), or an Agent at work that no open task has. */
export interface MissionRow {
  /** The to-do's id, or `agent:<machine>/<session>`. */
  id: string;
  title: string;
  todo?: Todo;
  session?: { mid: string; sid: string };
  place?: TodoPlace;
  /** What makes it go on now that nobody is at it, as the manager says it. */
  wait?: TodoWait;
  waiting?: readonly TodoDependency[];
  group?: TaskGroup;
  /** It waits for an answer only the owner has. */
  asking?: boolean;
  /** It is at work, or something in it is. */
  running?: boolean;
  /** Somebody is at work on it now: its Agent, or its supervisor at the check. Not where it waits for Main or a quota. */
  goesOn?: boolean;
  queued?: boolean;
  added?: number;
  /** Its state by itself, in a word: why it did not start, what it waits for. */
  label: string;
  /** What it does now, in a line. */
  line: string;
  /** It did not start, or nothing moves it any more (stalledLine): a mark and its reason, not a colour alone. */
  failed?: boolean;
  /** A reminder that is not due: it waits until later. */
  later?: boolean;
  /** The computer its Agents work on, by name, while that is offline. */
  away?: string;
  /** An Agent whose last task is closed, at work again. */
  afterClose?: boolean;
  /** When its Agents last did something, ms (0: unknown). Only real activity moves it: a rename or a pin does not. */
  movedAt: number;
  /** The computers it runs on. */
  machines: string[];
}

/** What a parent's subtasks are counted in, in the order it is said. */
const PARTS = ["needs", "running", "waiting", "done"] as const;
type Part = typeof PARTS[number];

/** A parent's subtasks. Each is counted in one part, and the total is the sum of the parts. One that was called off, or that
 *  another task took over, is no part any more: the hub's own count (`view.steps`) still has it, as closed. A subtask with
 *  subtasks of its own, a topic, is counted by theirs. */
export interface TaskGroup extends Record<Part, number> {
  children: readonly Todo[];
  /** At work after their subtask was closed, or was given to another Agent: they stand in it, not on a row of their own. */
  agents: readonly MissionRow[];
  total: number;
  /** An open subtask, or one under a topic, waits for an answer only the owner has; a topic may ask one of its own. */
  asks: boolean;
}

export interface Mission {
  tasks: ReadonlyMap<string, MissionRow>;
  loaded: boolean;
  needs: MissionNeed[];
  /** What is under way, and every task that waits for an answer of the owner's. */
  active: MissionRow[];
  /** Agents at work that no open task has: the left column's alone, in no list and no count of tasks. */
  agents: MissionRow[];
  /** What nobody is at, and goes on by itself: for whatever it waits. */
  waiting: MissionRow[];
  reminders: MissionRow[];
  /** Closed since the day began, the newest first; what closed without being done stands after what was. */
  done: MissionRow[];
}

export interface MissionInput {
  loaded: boolean;
  todos: readonly Todo[];
  needsYou: Pick<NeedsYouResult, "actions" | "entries">;
  lookup: SessionLookup;
  interactions: Interaction[];
  /** The computers that are offline, by id, and their names. */
  offline?: ReadonlyMap<string, string>;
  /** The chat with a colleague a card or a question is about, if any (lib/rooms.ts). */
  chatOf?: (action: OwnerAction) => { id: string; name: string } | undefined;
  now: number;
}

const agentsOf = (todo: Todo) => (todo.agents ?? []).filter((a) => !a.released_at && !a.dismissed_at);

const sessionMoved = (s: Session | undefined) =>
  s ? Math.max(timeMs(s.updated_at), timeMs(s.activity_at), ...(s.subagents ?? []).map((a) => timeMs(a.updated_at))) : 0;

/** When the task's Agents last did something: their transcripts, their subagents, a report to its supervisor. */
export function lastEvent(todo: Todo, lookup: SessionLookup): number {
  return Math.max(0, timeMs(todo.supervision?.progress?.at), ...agentsOf(todo).map((a) => sessionMoved(lookup(a.machine_id, a.session_id))));
}

const oneLine = (text: string) => plainMarkdown(text).replace(/\s+/g, " ").trim();

function needOf(action: OwnerAction, taskOf: ReadonlyMap<string, Todo>, todos: ReadonlyMap<string, Todo>, lookup: SessionLookup): MissionNeed {
  const key = `${action.kind}:${action.id}@${action.revision}`;
  switch (action.kind) {
    case "interaction": {
      const ix = action.interaction;
      const todo = taskOf.get(ix.id);
      const row = lookup(ix.machine_id, ix.session_id);
      return { key, action, todo, session: { mid: ix.machine_id, sid: ix.session_id }, ask: oneLine(interactionAsk(ix)) || todo?.title || t("app.title_request"),
        from: todo?.title ?? (row ? sessionTitle(row) : ""), at: timeMs(ix.created_at) };
    }
    case "room_question": return { key, action, ask: action.prompt.text, from: "", chat: action.room, at: timeMs(action.prompt.at) };
    case "decision": {
      const todo = action.decision.todo_id ? todos.get(action.decision.todo_id) : undefined;
      return { key, action, todo, ask: oneLine(action.decision.card.title), from: [action.decision.card.source_label, todo?.title].filter(Boolean).join(" · "), at: timeMs(action.decision.created_at) };
    }
    case "task_action": {
      const ask = action.action.kind === "question" ? openAsk(action.todo) : undefined;
      const text = action.action.kind === "recovery" ? t(action.action.id === "interrupted" ? "cockpit.need_interrupted" : "cockpit.need_not_started", { title: action.todo.title })
        : ask && oneLine(ask.question || ask.verdict || "");
      // the to-do of a question that ran out is the question, and has no other name
      return { key, action, todo: action.todo, ask: text || action.todo.title, from: text && !action.todo.id.startsWith("todo_ask_") ? action.todo.title : "", at: timeMs(ask?.asked_at ?? (action.action.kind === "personal" ? action.todo.remind_at : action.todo.view?.since)) };
    }
    case "pairing":
      return { key, action, ask: t("cockpit.need_pairing", { name: action.pairing.name }), from: "", at: timeMs(action.pairing.requested_at) };
    case "terminal_input": {
      const { terminal } = action;
      const todo = terminal.todo_id ? todos.get(terminal.todo_id) : undefined;
      return { key, action, todo, session: { mid: terminal.machine_id, sid: terminal.session_id }, ask: terminal.hint || terminal.title || t("cockpit.need_terminal"),
        from: waitingAgent(terminal), at: timeMs(terminal.started_at) };
    }
  }
}

/** What a task waits for by the fields a manager had before it said so itself: whom its park names, a task before it, its quota, the next look. */
function waitBefore({ view, supervision: sup }: Todo, { gate }: TodoPlace, waiting: readonly TodoDependency[]): TodoWait | undefined {
  if (view?.section === "working" || view?.section === "needs_you") return undefined;
  if (gate) return { kind: "outside", who: gate.actor, what: gate.label ?? gate.summary, until: gate.until, since: view?.since };
  if (waiting.length || view?.reason === "queued") return { kind: "task", what: waiting[0]?.title, more: waiting.length - 1 };
  if (view?.reason === "usage_limit") return { kind: "model", until: view.line?.args?.resets_at };
  return sup?.next_check_at ? { kind: "check", who: sup.supervisor.includes("/") ? "supervisor" : "main", until: sup.next_check_at } : undefined;
}

/** It failed to start or was cut off, and that is with Main: the owner gave it there, or Main supervises it. */
export const mainHasIt = ({ start_error, view }: Todo) => view?.next_actor === "main" && Boolean(start_error || view.reason === "interrupted");

function rowOf(todo: Todo, input: Pick<MissionInput, "lookup" | "interactions" | "offline" | "now">, byId: ReadonlyMap<string, Todo>, asking: boolean): MissionRow {
  const { lookup, interactions, now } = input;
  const view = taskLine(todo, lookup, interactions);
  // "Needs you" is said with the question that asks it, and of nothing else; how far its subtasks are, by the group's own count
  const label = view.status === "needs_you" && !asking || view.label === stepsWords(todo, view.status)?.label ? t("cockpit.zone_active") : view.label;
  const place = placeOf(todo, now);
  const waiting = place.zone === "done" ? [] : waitingOn(todo, byId);
  const wait = place.zone === "done" ? undefined : todo.view?.wait ?? waitBefore(todo, place, waiting);
  const running = todo.view ? todo.view.section === "working" : view.status === "working";
  // whose move it is: work that is in is its supervisor's, and Main's where there is none or it is through
  const on = agentsOf(todo);
  const inHand = place.zone !== "done" && view.status !== "usage_limit" && handedIn(todo);
  const checking = todo.supervision?.state === "ready_for_main_closeout" ? [] : on.filter(isSupervisorAgent);
  const byMain = mainHasIt(todo), ended = waiting.find((link) => link.ended);
  const acting = !running || byMain ? [] : inHand ? checking : countedAgents({ agents: on });
  // once a computer dropped, the hub knows no state of its Agents, and their task reads as one nobody works on. What is waited for elsewhere
  // comes whether it is there or not
  const held = inHand ? checking : view.status === "follow_up" && wait?.kind !== "outside" && wait?.kind !== "task" ? countedAgents({ agents: on }) : acting;
  const away = held.length && held.every((a) => input.offline?.has(a.machine_id)) ? input.offline?.get(held[0].machine_id) : undefined;
  // a look changes nothing about the task but its line
  const sup = todo.supervision, rests = running || place.zone === "done" ? "" : sup?.run_started_at ? lookingLine(!sup.supervisor.includes("/")) : waitLine(wait, now);
  return {
    id: todo.id, title: todo.title, todo, place, wait, waiting, asking,
    running, away, goesOn: running && !byMain && (!inHand || checking.length > 0) && view.status !== "usage_limit",
    queued: todo.view?.reason === "queued" || todo.launch_state === "queued" || Boolean(waiting.length),
    line: (ended && t("cockpit.prerequisite_ended", { title: dependencyName(ended) })) || (view.status === "failed" && todo.start_error) || awayLine(away)
      || (byMain ? t("cockpit.with_main") : inHand && !checking.length ? t("cockpit.awaits_main") : "") || rests || view.said
      || !running && !inHand && todo.view?.next_actor === "main" && (on.length ? view.status === "unread" && t("cockpit.awaits_main") : t("lib-state-labels.wait_start")) || label,
    label,
    failed: Boolean(ended) || view.failed,
    movedAt: lastEvent(todo, lookup),
    machines: [...new Set(on.map((a) => a.machine_id))],
  };
}

const awayLine = (name: string | undefined) => name && t("cockpit.computer_offline", { name });

/** A reminder that is not due: there is nothing to do about it yet. */
const notDue = ({ asking, group, running, queued, failed, place, todo }: MissionRow, now: number) => Boolean(todo && !todo.done_at &&
  !asking && !group && !running && !queued && !failed && place?.tier !== "waits" &&
  (!todo.view || todo.view.reason === "rest" || todo.view.reason === "deferred") && isPersonalTodo(todo) && !personalReminderDue(todo, now));

/** The row of a task the mission does not hold (it left the list, or is another assistant's). What the owner is asked is on
 *  the mission's list alone, so such a row never says that it waits for them. */
export function rowAlone(todo: Todo, lookup: SessionLookup, now: number): MissionRow {
  const row = rowOf(todo, { lookup, interactions: [], now }, new Map(), false);
  return { ...row, later: notDue(row, now) };
}

/** The tasks a row stands for in the chat: itself and everything under it. */
export function taskAnchorIds(row: MissionRow, tasks?: Mission["tasks"], depth = 0): string[] {
  const under = depth < MAX_PART_DEPTH ? row.group?.children.flatMap((child) => {
    const part = tasks?.get(child.id);
    return part ? taskAnchorIds(part, tasks, depth + 1) : [child.id];
  }) : undefined;
  return [row.id, ...under ?? []];
}

/** It waits for an answer only the owner has, or something under it does. */
export const waitsForOwner = ({ asking, group }: Pick<MissionRow, "asking" | "group">) => Boolean(asking || group?.asks);

/** The one part a subtask is counted in, whatever else is true of it. */
const partOf = ({ place, todo, asking, running }: MissionRow): Part | undefined =>
  place?.zone === "done" ? closedUndone(todo!) ? undefined : "done" : asking ? "needs" : running ? "running" : "waiting";

function countParts(steps: readonly MissionRow[]): Omit<TaskGroup, "children" | "agents"> {
  const parts: Record<Part, number> = { needs: 0, running: 0, waiting: 0, done: 0 };
  for (const step of steps) {
    const part = partOf(step), { group } = step;
    if (!part) continue;
    if (!group) parts[part]++;
    // a topic that closed counts all of its as done, as the manager does
    else if (part === "done") parts.done += group.total;
    else for (const name of PARTS) parts[name] += group[name];
  }
  const asks = steps.some((step) => step.place?.zone !== "done" && waitsForOwner(step));
  return { ...parts, total: PARTS.reduce((sum, part) => sum + parts[part], 0), asks };
}

function rollUp(row: MissionRow, children: Todo[], rows: ReadonlyMap<string, MissionRow>, agents: readonly MissionRow[]): MissionRow {
  const steps = children.map((child) => rows.get(child.id)!);
  const all = [...steps, ...agents], working = all.filter((step) => step.running);
  const group: TaskGroup = { children, agents, ...countParts(steps) };
  const lead = working[0];
  const waiting = lead ? [] : row.waiting?.length ? row.waiting : steps.find((step) => step.waiting?.length)?.waiting ?? [];
  const away = working.every((step) => step.away) ? lead?.away : undefined;
  return {
    ...row, group, line: awayLine(away) || row.line, wait: lead ? undefined : row.wait, waiting, away, running: row.running || Boolean(lead), goesOn: row.goesOn || working.some((step) => step.goesOn),
    queued: row.queued || steps.some((step) => step.queued && step.place?.zone !== "done"),
    failed: waiting.some((link) => link.ended) || (lead?.failed ?? false),
    movedAt: Math.max(row.movedAt, ...all.map((step) => Math.max(step.movedAt, step.todo ? todoClosedAt(step.todo) : 0))),
    machines: [...new Set([row, ...all].flatMap((step) => step.machines))],
  };
}

/** An Agent at work that no open task has. `had`: the one it had last. */
function agentRow(s: Session, had: Todo | undefined, offline: MissionInput["offline"]): MissionRow {
  const away = offline?.get(s.machine_id), afterClose = Boolean(had?.done_at);
  return {
    id: `agent:${s.machine_id}/${s.session_id}`, title: sessionTitle(s), label: "", away, afterClose, running: true, goesOn: true,
    session: { mid: s.machine_id, sid: s.session_id }, line: awayLine(away) || (afterClose ? t("cockpit.agent_goes_on") : ""),
    movedAt: sessionMoved(s), machines: [s.machine_id],
  };
}

/** Which question comes first: one that runs out while it waits (a code to type, a pairing, a prompt with a deadline), then
 *  what holds up the most work, then the oldest. Something the owner only asked to be reminded of comes last. */
function byUrgency(a: MissionNeed, b: MissionNeed): number {
  const rank = ({ action }: MissionNeed) => action.kind === "terminal_input" || action.kind === "pairing" ||
    action.kind === "interaction" && action.interaction.dialog?.deadline_at ? 0
    : action.kind === "task_action" && action.action.kind === "personal" ? 2 : 1;
  const holdsUp = (need: MissionNeed) => need.todo?.view?.unblocks?.length ?? 0;
  const asked = (need: MissionNeed) => need.at || Number.MAX_SAFE_INTEGER;
  return rank(a) - rank(b) || holdsUp(b) - holdsUp(a) || asked(a) - asked(b);
}

const NO_LOOKUP: SessionLookup = () => undefined;
const NO_INTERACTIONS: Interaction[] = [];

interface MissionTodosCache {
  lang: string;
  day: number;
  byId: Map<string, Todo>;
  children: Map<string, Todo[]>;
  liveIds: Set<string>;
  liveParents: Set<string>;
  settledTasks: Map<string, MissionRow>;
}

const missionTodosCache = new WeakMap<readonly Todo[], MissionTodosCache>();

/** A closed task from before today whose derived row depends only on the task itself and the UI language. */
function isSettledDone(todo: Todo, day: number): boolean {
  if (!todo.done_at || todo.start_error || todo.stalled || todo.orphaned) return false;
  if (todoClosedAt(todo) >= day) return false;
  const v = todo.view;
  if (!v) return true;
  return v.phase === "done" && v.section !== "waiting" && v.section !== "just_finished" && v.next_actor !== "owner";
}

function cachedTodos(todos: readonly Todo[], lang: string, day: number): MissionTodosCache {
  const prev = missionTodosCache.get(todos);
  if (prev && prev.lang === lang && prev.day === day) return prev;
  const byId = new Map<string, Todo>();
  for (const todo of todos) byId.set(todo.id, todo);
  const children = new Map<string, Todo[]>();
  for (const todo of todos) {
    const parent = todo.part_of;
    if (!parent || parent === todo.id || !byId.has(parent)) continue;
    const siblings = children.get(parent);
    if (siblings) siblings.push(todo);
    else children.set(parent, [todo]);
  }
  for (const siblings of children.values()) siblings.sort(compareSubtasks);
  // Any non-settled task pulls its whole goal tree into the live set so roll-ups stay exact.
  const liveIds = new Set<string>();
  const addDesc = (id: string) => {
    const kids = children.get(id);
    if (!kids) return;
    for (const child of kids) {
      if (liveIds.has(child.id)) continue;
      liveIds.add(child.id);
      addDesc(child.id);
    }
  };
  for (const todo of todos) {
    if (isSettledDone(todo, day)) continue;
    liveIds.add(todo.id);
    for (let at = todo.part_of, up = 0; at && up < MAX_PART_DEPTH && byId.has(at); up++) {
      liveIds.add(at);
      at = byId.get(at)?.part_of;
    }
  }
  for (const id of [...liveIds]) addDesc(id);
  const liveParents = new Set<string>();
  const settledTasks = new Map<string, MissionRow>();
  const settledInput = { lookup: NO_LOOKUP, interactions: NO_INTERACTIONS, now: day };
  for (const todo of todos) {
    if (liveIds.has(todo.id)) {
      if (children.has(todo.id)) liveParents.add(todo.id);
      continue;
    }
    settledTasks.set(todo.id, rowOf(todo, settledInput, byId, false));
  }
  const rolled = new Set<string>();
  const rollSettled = (id: string) => {
    const subtasks = children.get(id);
    if (!subtasks || rolled.has(id) || liveIds.has(id)) return;
    rolled.add(id);
    for (const subtask of subtasks) rollSettled(subtask.id);
    settledTasks.set(id, rollUp(settledTasks.get(id)!, subtasks, settledTasks, []));
  };
  for (const id of children.keys()) rollSettled(id);
  const cache: MissionTodosCache = { lang, day, byId, children, liveIds, liveParents, settledTasks };
  missionTodosCache.set(todos, cache);
  return cache;
}

export function missionOf(input: MissionInput): Mission {
  const { todos, needsYou, lookup, now } = input;
  const day = new Date(now).setHours(0, 0, 0, 0);
  const { byId, children, liveIds, liveParents, settledTasks } = cachedTodos(todos, currentLanguage(), day);
  const taskOf = new Map(needsYou.entries.needsYou.flatMap((row) => row.kind === "agent" ? [] : row.asks.map((ix) => [ix.id, row.todo] as const)));
  const asked = (action: OwnerAction): MissionNeed => {
    const need = needOf(action, taskOf, byId, lookup);
    // what a chat asks is named after the chat, whatever conversation or task it came by
    const chat = input.chatOf?.(action);
    if (chat) return { ...need, chat: chat.id, from: chat.name };
    const parent = need.todo?.part_of && byId.get(need.todo.part_of);
    return parent ? { ...need, parent } : need;
  };
  const needs = needsYou.actions.map(asked).sort(byUrgency);
  // a reminder that is due asks from the tray and keeps its place among the reminders
  const due = new Set(needs.flatMap(({ action }) => action.kind === "task_action" && action.action.kind === "personal" ? [action.id] : []));
  // work that broke off, or never began, says so on its row while the tray asks what to do about it
  const stopped = new Set(needs.flatMap(({ action }) => action.kind === "task_action" && action.action.kind === "recovery" ? [action.id] : []));
  const asking = new Set(needs.flatMap((need) => need.todo ? [need.todo.id] : []));
  const tasks = new Map(settledTasks);
  const recompute = new Set(liveIds);
  const extraParents = new Set<string>();
  const pullTree = (id: string) => {
    recompute.add(id);
    if (children.has(id)) extraParents.add(id);
    for (let at = byId.get(id)?.part_of, up = 0; at && up < MAX_PART_DEPTH && byId.has(at); up++) {
      recompute.add(at);
      if (children.has(at)) extraParents.add(at);
      at = byId.get(at)?.part_of;
    }
  };
  for (const id of asking) if (byId.has(id) && !recompute.has(id)) pullTree(id);
  for (const id of stopped) if (byId.has(id) && !recompute.has(id)) pullTree(id);
  for (const id of recompute) {
    const todo = byId.get(id)!;
    const row = rowOf(todo, input, byId, asking.has(id));
    tasks.set(id, { ...row, failed: row.failed || stopped.has(id) });
  }
  // an Agent stands where the task it had last does: a subtask's in the nearest open goal or topic over it
  const agents: MissionRow[] = [], inGoal = new Map<string, MissionRow[]>();
  for (const s of needsYou.entries.agents) {
    const had = taskOfAgent(todos, s);
    let goal = had?.part_of ?? "";
    for (let up = 1; up < MAX_PART_DEPTH && tasks.get(goal)?.place?.zone === "done"; up++) goal = byId.get(goal)?.part_of ?? "";
    const row = agentRow(s, had, input.offline);
    if (children.has(goal) && tasks.get(goal)!.place?.zone !== "done") inGoal.set(goal, [...inGoal.get(goal) ?? [], row]);
    else agents.push(row);
  }
  // a topic is rolled up before the goal that holds it, which reads its counts
  const rolled = new Set<string>();
  const roll = (id: string) => {
    const subtasks = children.get(id);
    if (!subtasks || rolled.has(id)) return;
    rolled.add(id);
    for (const subtask of subtasks) roll(subtask.id);
    tasks.set(id, rollUp(tasks.get(id)!, subtasks, tasks, inGoal.get(id) ?? []));
  };
  for (const id of liveParents) roll(id);
  for (const id of extraParents) roll(id);
  for (const id of inGoal.keys()) roll(id);
  const candidates: MissionRow[] = [];
  for (const id of recompute) {
    const row = tasks.get(id)!;
    const todo = row.todo!;
    const place = row.place!;
    if (place.zone === "done" && todoClosedAt(todo) < day && !due.has(row.id)) continue;
    candidates.push(row);
  }
  const ordered = candidates.sort((a, b) => comparePlaced({ todo: a.todo!, place: a.place! }, { todo: b.todo!, place: b.place! }));
  const active: MissionRow[] = [], waiting: MissionRow[] = [], reminders: MissionRow[] = [], done: MissionRow[] = [], undone: MissionRow[] = [];
  for (const row of ordered) {
    const todo = row.todo!;
    const place = row.place!;
    row.later = notDue(row, now);
    if (row.later || due.has(row.id) && !row.group) {
      reminders.push(row);
      continue;
    }
    const parent = todo.part_of && tasks.get(todo.part_of);
    if (parent && parent !== row && (parent.place?.zone !== "done" || place.zone === "done")) continue;
    if (place.zone === "done") {
      if (todoClosedAt(todo) >= day) (closedUndone(todo) ? undone : done).push(row);
    } else if (waitsForOwner(row) || row.running || place.zone === "active" || place.tier === "waits" || place.tier === "now" || row.waiting?.length || row.queued) {
      const { state } = taskLook(row, true);
      (state === "waits" || state === "away" ? waiting : active).push(row);
    }
  }

  // what waits for the owner stands before the rest, where no fold hides it
  const waits = (row: MissionRow) => Number(waitsForOwner(row));
  active.sort((a, b) => waits(b) - waits(a));

  // the soonest first; one with no date waits behind them all
  const when = (row: MissionRow) => timeMs(row.todo!.remind_at) || Number.POSITIVE_INFINITY;
  reminders.sort((a, b) => when(a) === when(b) ? 0 : when(a) - when(b));

  return { loaded: input.loaded, tasks, needs, active, agents, waiting, reminders, done: [...done, ...undone] };
}

/** A running row with no event for a while. One with no time at all has nothing to be quiet about. */
export const isQuiet = (row: Pick<MissionRow, "movedAt">, now: number) => row.movedAt > 0 && now - row.movedAt > QUIET_MS;

/** Its work is with whoever checks it, an Agent of its own or Main, or Main sees to it that it goes on. */
export const withChecker = ({ todo, group }: Pick<MissionRow, "todo" | "group">) => Boolean(todo && !group && !todo.done_at &&
  (todo.supervision?.supervisor && (handedIn(todo) || todo.supervision.state === "ready_for_main_closeout") || mainHasIt(todo)));

export type TaskState = "needs" | "live" | "handed" | "waits" | "away" | "failed" | "done" | "undone";

/** Where a piece of work stands: the state its mark draws, that state in a word, and what there is to say of it in a line. */
export interface TaskLook { state: TaskState; word: string; why: string }

/** The three together, so that no place takes one of them from somewhere else: a row and the strip, its page, its Agents, ⌘K, a list, and the
 *  lines of the chat that name it. Work somebody is at is under way; work nobody is at waits, also where nobody can say what for. Without the
 *  hub (`online`), or its computer, nobody knows. */
export function taskLook(row: MissionRow, online: boolean): TaskLook {
  const is = (state: TaskState, word: string, why = ""): TaskLook => ({ state, word, why: why === word || why === row.label ? "" : why });
  const { todo, line } = row;
  if (waitsForOwner(row)) return is("needs", stateName("needs_you"));
  if (row.place?.zone === "done") return is(todo && closedUndone(todo) ? "undone" : "done", closedWord(row));
  if (row.failed) return is("failed", row.label, line);
  if (row.later) return is("waits", t("cockpit.reminders"));
  if (!online || row.away) return is("away", t("sidebar.offline"), row.away && line);
  if (withChecker(row)) return is("handed", t(mainHasIt(todo!) ? "cockpit.with_main" : "assistant-tasks.review_pending"));
  return row.goesOn ? is("live", t("cockpit.zone_active"), line) : is("waits", stateName("waiting"), line);
}

/** The question a task waits with: its own, else one of a part's, or of a part of a topic's. */
export function needAt(id: string, needs: readonly MissionNeed[], tasks?: Mission["tasks"]): MissionNeed | undefined {
  const under = ({ todo }: MissionNeed) => {
    for (let at = todo, up = 0; at?.part_of && up < MAX_PART_DEPTH; at = tasks?.get(at.part_of)?.todo, up++) if (at.part_of === id) return true;
    return false;
  };
  return needs.find(({ todo }) => todo?.id === id) ?? needs.find(under);
}
export const askOf = (id: string, needs: readonly MissionNeed[], tasks?: Mission["tasks"]) => needAt(id, needs, tasks)?.key;

/** How closed work ended: called off, taken over by another task, held short of live, or done. */
export function closedWord({ todo, group }: Pick<MissionRow, "todo" | "group">): string {
  if (todo && closedUndone(todo)) return t(isCancelled(todo) ? "lib-todos.review_cancelled" : "cockpit.superseded");
  const held = todo && heldDelivery(todo);
  if (held) return t(`todos.delivery_${held.state}`);
  return t(!group && todo?.stage_kind !== "general" && todoStageIndex(todo?.stage) >= 0 ? "cockpit.shipped" : "cockpit.finished");
}

/** What finished between two readings of the mission: it was somebody's here in the first, not one outside, and is done in the second. */
export function justFinished(before: Mission, after: Mission): string[] {
  if (!before.loaded) return [];
  const active = new Set([...before.active, ...before.waiting.filter(({ wait }) => wait?.kind !== "outside")].map((row) => row.id));
  return after.done.flatMap((row) => active.has(row.id) && !closedUndone(row.todo!) ? [row.id] : []);
}
