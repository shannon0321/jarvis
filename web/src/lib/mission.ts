// The one record of work every part of the cockpit reads: the right column, the folded strip and the chat's
// anchors. A task's zone is todo-place's; what needs the owner is needs-you's list of actions, so a
// number shown twice is the same number. Pure: the provider (views/cockpit/mission-context.tsx) feeds it the store.
import { taskOfAgent } from "./agent-tasks";
import { interactionAsk } from "./interaction-ask";
import { waitingAgent } from "./interactive-terminals";
import { t } from "../i18n";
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
import { stateName, waitName } from "./state-labels";
import { waitingLine, waitingOn } from "./task-dependencies";
import type { TodoDependency } from "./todo-view-wire";
import { closedUndone, compareSubtasks, heldDelivery, isCancelled, openAsk, todoClosedAt, type SessionLookup, type Todo } from "./todos";
import type { Interaction, Session } from "./types";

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
}

/** One piece of work: a task (a goal with its steps is one), or an Agent at work that no open task has. */
export interface MissionRow {
  /** The to-do's id, or `agent:<machine>/<session>`. */
  id: string;
  title: string;
  todo?: Todo;
  session?: { mid: string; sid: string };
  place?: TodoPlace;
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
  /** It did not start, or nothing moves it any more: a mark and its reason, not a colour alone. */
  failed?: boolean;
  /** A reminder that is not due: it waits until later. */
  later?: boolean;
  /** The computer its Agents work on, by name, while that is offline. */
  away?: string;
  /** When its Agents last did something, ms (0: unknown). Only real activity moves it: a rename or a pin does not. */
  movedAt: number;
  /** The computers it runs on. */
  machines: string[];
}

/** What a parent's subtasks are counted in, in the order it is said. */
const PARTS = ["needs", "running", "waiting", "done"] as const;
type Part = typeof PARTS[number];

/** A parent's subtasks. Each is counted in one part, and the total is the sum of the parts. One that was called off, or that
 *  another task took over, is no part any more: the hub's own count (`view.steps`) still has it, as closed. */
export interface TaskGroup extends Record<Part, number> {
  children: readonly Todo[];
  /** At work after their subtask was closed, or was given to another Agent: they stand in it, not on a row of their own. */
  agents: readonly MissionRow[];
  total: number;
}

export interface Mission {
  tasks: ReadonlyMap<string, MissionRow>;
  loaded: boolean;
  needs: MissionNeed[];
  /** What is under way, and every task that waits for an answer of the owner's. */
  active: MissionRow[];
  /** Agents at work that no open task has: the left column's alone, in no list and no count of tasks. */
  agents: MissionRow[];
  outside: MissionRow[];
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

/** It failed to start or was cut off, and that is with Main: the owner gave it there, or Main supervises it. */
export const mainHasIt = ({ start_error, view }: Todo) => view?.next_actor === "main" && Boolean(start_error || view.reason === "interrupted");

function rowOf(todo: Todo, input: Pick<MissionInput, "lookup" | "interactions" | "offline" | "now">, byId: ReadonlyMap<string, Todo>, asking: boolean): MissionRow {
  const { lookup, interactions, now } = input;
  const view = taskLine(todo, lookup, interactions);
  // "Needs you" is said with the question that asks it, and of nothing else; how far its subtasks are, by the group's own count
  const label = view.status === "needs_you" && !asking || view.label === stepsWords(todo, view.status)?.label ? t("cockpit.zone_active") : view.label;
  const place = placeOf(todo, now);
  const waiting = place.zone === "done" ? [] : waitingOn(todo, byId);
  const running = todo.view ? todo.view.section === "working" : view.status === "working";
  // whose move it is: work that is in is its supervisor's, and Main's where there is none or it is through
  const on = agentsOf(todo);
  const inHand = place.zone === "active" && view.status !== "usage_limit" && handedIn(todo);
  const checking = todo.supervision?.state === "ready_for_main_closeout" ? [] : on.filter(isSupervisorAgent);
  const byMain = mainHasIt(todo);
  const acting = !running || byMain ? [] : inHand ? checking : countedAgents({ agents: on });
  // once a computer dropped, the hub knows no state of its Agents, and their task reads as one nobody works on
  const held = inHand ? checking : place.zone === "active" && view.status === "follow_up" ? countedAgents({ agents: on }) : acting;
  const away = held.length && held.every((a) => input.offline?.has(a.machine_id)) ? input.offline?.get(held[0].machine_id) : undefined;
  return {
    id: todo.id, title: todo.title, todo, place, waiting, asking,
    running, away, goesOn: acting.length > 0 && view.status !== "usage_limit",
    queued: todo.view?.reason === "queued" || todo.launch_state === "queued" || Boolean(waiting.length),
    line: waitingLine(waiting) || (view.status === "failed" && todo.start_error) || awayLine(away)
      || (byMain ? t("cockpit.with_main") : inHand && !checking.length ? t("cockpit.awaits_main") : "") || view.said || label,
    label,
    failed: waiting.some((link) => link.ended) || view.status === "failed" || view.stalled,
    movedAt: lastEvent(todo, lookup),
    machines: [...new Set(on.map((a) => a.machine_id))],
  };
}

const awayLine = (name: string | undefined) => name && t("cockpit.computer_offline", { name });

/** A reminder that is not due: there is nothing to do about it yet. */
const notDue = ({ asking, group, running, queued, failed, place, todo }: MissionRow, now: number) => Boolean(todo && !todo.done_at &&
  !asking && !group && !running && !queued && !failed && place?.tier !== "outside" &&
  (!todo.view || todo.view.reason === "rest" || todo.view.reason === "deferred") && isPersonalTodo(todo) && !personalReminderDue(todo, now));

/** The row of a task the mission does not hold (it left the list, or is another assistant's). What the owner is asked is on
 *  the mission's list alone, so such a row never says that it waits for them. */
export function rowAlone(todo: Todo, lookup: SessionLookup, now: number): MissionRow {
  const row = rowOf(todo, { lookup, interactions: [], now }, new Map(), false);
  return { ...row, later: notDue(row, now) };
}

export const taskAnchorIds = (row: MissionRow) => [row.id, ...row.group?.children.map((child) => child.id) ?? []];

/** The one part a subtask is counted in, whatever else is true of it. */
const partOf = ({ place, todo, asking, running }: MissionRow): Part | undefined =>
  place?.zone === "done" ? closedUndone(todo!) ? undefined : "done" : asking ? "needs" : running ? "running" : "waiting";

function countParts(steps: readonly MissionRow[]): Omit<TaskGroup, "children" | "agents"> {
  const parts = Object.fromEntries(PARTS.map((part) => [part, steps.filter((step) => partOf(step) === part).length])) as Record<Part, number>;
  return { ...parts, total: PARTS.reduce((sum, part) => sum + parts[part], 0) };
}

function rollUp(row: MissionRow, children: Todo[], rows: ReadonlyMap<string, MissionRow>, agents: readonly MissionRow[]): MissionRow {
  const steps = children.map((child) => rows.get(child.id)!);
  const all = [...steps, ...agents], working = all.filter((step) => step.running);
  const group: TaskGroup = { children, agents, ...countParts(steps) };
  const lead = working[0];
  const waiting = lead ? [] : row.waiting?.length ? row.waiting : steps.find((step) => step.waiting?.length)?.waiting ?? [];
  const away = working.every((step) => step.away) ? lead?.away : undefined;
  return {
    ...row, group, line: awayLine(away) || row.line, waiting, away, running: row.running || Boolean(lead), goesOn: row.goesOn || working.some((step) => step.goesOn),
    queued: row.queued || steps.some((step) => step.queued && step.place?.zone !== "done"),
    failed: waiting.some((link) => link.ended) || (lead?.failed ?? false),
    movedAt: Math.max(row.movedAt, ...all.map((step) => Math.max(step.movedAt, step.todo ? todoClosedAt(step.todo) : 0))),
    machines: [...new Set([row, ...all].flatMap((step) => step.machines))],
  };
}

/** An Agent at work that no open task has. `had`: the one it had last. */
function agentRow(s: Session, had: Todo | undefined, offline: MissionInput["offline"]): MissionRow {
  const away = offline?.get(s.machine_id);
  return {
    id: `agent:${s.machine_id}/${s.session_id}`, title: sessionTitle(s), label: "", away, running: true, goesOn: true,
    session: { mid: s.machine_id, sid: s.session_id }, line: awayLine(away) || (had?.done_at ? t("cockpit.agent_goes_on") : s.activity?.trim()) || "",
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

export function missionOf(input: MissionInput): Mission {
  const { todos, needsYou, lookup, now } = input;
  const byId = new Map(todos.map((todo) => [todo.id, todo]));
  const taskOf = new Map(needsYou.entries.needsYou.flatMap((row) => row.kind === "agent" ? [] : row.asks.map((ix) => [ix.id, row.todo] as const)));
  const asked = (action: OwnerAction): MissionNeed => {
    const need = needOf(action, taskOf, byId, lookup);
    const parent = need.todo?.part_of && byId.get(need.todo.part_of);
    return parent ? { ...need, parent } : need;
  };
  const needs = needsYou.actions.map(asked).sort(byUrgency);
  // a reminder that is due asks from the tray and keeps its place among the reminders
  const due = new Set(needs.flatMap(({ action }) => action.kind === "task_action" && action.action.kind === "personal" ? [action.id] : []));
  // work that broke off, or never began, says so on its row while the tray asks what to do about it
  const stopped = new Set(needs.flatMap(({ action }) => action.kind === "task_action" && action.action.kind === "recovery" ? [action.id] : []));
  const asking = new Set(needs.flatMap((need) => need.todo ? [need.todo.id] : []));
  const tasks = new Map(todos.map((todo): [string, MissionRow] => {
    const row = rowOf(todo, input, byId, asking.has(todo.id));
    return [todo.id, { ...row, failed: row.failed || stopped.has(todo.id) }];
  }));
  const children = new Map<string, Todo[]>();
  for (const todo of todos) {
    const parent = todo.part_of;
    if (!parent || parent === todo.id || !byId.has(parent)) continue;
    const siblings = children.get(parent);
    if (siblings) siblings.push(todo);
    else children.set(parent, [todo]);
  }
  // an Agent stands where the task it had last does: a subtask's in its goal, while that is open
  const agents: MissionRow[] = [], inGoal = new Map<string, MissionRow[]>();
  for (const s of needsYou.entries.agents) {
    const had = taskOfAgent(todos, s), goal = had?.part_of && children.has(had.part_of) ? had.part_of : "";
    const row = agentRow(s, had, input.offline);
    if (goal && tasks.get(goal)!.place?.zone !== "done") inGoal.set(goal, [...inGoal.get(goal) ?? [], row]);
    else agents.push(row);
  }
  for (const [id, subtasks] of children) tasks.set(id, rollUp(tasks.get(id)!, subtasks.sort(compareSubtasks), tasks, inGoal.get(id) ?? []));
  const day = new Date(now).setHours(0, 0, 0, 0);
  const ordered = [...tasks.values()].sort((a, b) => comparePlaced({ todo: a.todo!, place: a.place! }, { todo: b.todo!, place: b.place! }));
  const active: MissionRow[] = [], outside: MissionRow[] = [], reminders: MissionRow[] = [], done: MissionRow[] = [], undone: MissionRow[] = [];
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
    } else if (row.asking || row.group?.needs || row.running || place.zone === "active") active.push(row);
    else if (waitsOutside(row)) outside.push(row);
    else if (place.tier === "now" || row.waiting?.length || row.queued) active.push(row);
  }

  // what waits for the owner stands before the rest, where no fold hides it
  const waits = (row: MissionRow) => Number(Boolean(row.asking || row.group?.needs));
  active.sort((a, b) => waits(b) - waits(a));

  // the soonest first; one with no date waits behind them all
  const when = (row: MissionRow) => timeMs(row.todo!.remind_at) || Number.POSITIVE_INFINITY;
  reminders.sort((a, b) => when(a) === when(b) ? 0 : when(a) - when(b));

  return { loaded: input.loaded, tasks, needs, active, agents, outside, reminders, done: [...done, ...undone] };
}

/** A running row with no event for a while. One with no time at all has nothing to be quiet about. */
export const isQuiet = (row: Pick<MissionRow, "movedAt">, now: number) => row.movedAt > 0 && now - row.movedAt > QUIET_MS;

/** It is somebody else's move: a wait outside, overdue or not. */
export const waitsOutside = ({ place }: Pick<MissionRow, "place">) => Boolean(place && (place.nudge || place.tier === "outside"));

/** Its work is with whoever checks it, an Agent of its own or Main, or Main sees to it that it goes on. */
export const withChecker = ({ todo, group }: Pick<MissionRow, "todo" | "group">) => Boolean(todo && !group && !todo.done_at &&
  (todo.supervision?.supervisor && (handedIn(todo) || todo.supervision.state === "ready_for_main_closeout") || mainHasIt(todo)));

export type TaskState = "needs" | "undone" | "done" | "failed" | "live" | "handed" | "quiet" | "next";

/** Where a piece of work stands. Everything that marks it reads this: its row and the strip, its page, and the lines of the
 *  chat that name it. `live` has somebody at work on it, `handed` is with whoever checks it, `quiet` is begun and waits, `next`
 *  has nobody on it yet. Without the hub (`online`), or its computer, nothing pretends to move. */
export function taskState(row: MissionRow, online: boolean): TaskState {
  if (row.asking || row.group?.needs) return "needs";
  if (row.place?.zone === "done") return row.todo && closedUndone(row.todo) ? "undone" : "done";
  if (row.failed) return "failed";
  if (row.later) return "quiet";
  if (online && !row.away && withChecker(row)) return "handed";
  if (!row.running) {
    if (waitsOutside(row)) return "quiet";
    if (row.waiting?.length || row.queued || !row.machines.length) return "next";
  }
  return online && !row.away && row.goesOn ? "live" : "quiet";
}

/** The question a task waits with, by its key: its own, else a part's. */
export const askOf = (id: string, needs: readonly MissionNeed[]) => (needs.find(({ todo }) => todo?.id === id) ?? needs.find(({ todo }) => todo?.part_of === id))?.key;

/** How closed work ended: called off, taken over by another task, held short of live, or done. */
export function closedWord({ todo, group }: Pick<MissionRow, "todo" | "group">): string {
  if (todo && closedUndone(todo)) return t(isCancelled(todo) ? "lib-todos.review_cancelled" : "cockpit.superseded");
  const held = todo && heldDelivery(todo);
  if (held) return t(`todos.delivery_${held.state}`);
  return t(!group && todo?.stage_kind !== "general" && todoStageIndex(todo?.stage) >= 0 ? "cockpit.shipped" : "cockpit.finished");
}

/** taskState in one word, the same wherever a task is named: its page, its Agent's, the folded rail, ⌘K, a list. */
export function taskWord(row: MissionRow): string {
  switch (taskState(row, false)) {
    case "needs": return stateName("needs_you");
    case "done": case "undone": return closedWord(row);
    case "failed": case "next": return row.label;
  }
  if (row.later) return t("cockpit.reminders");
  if (row.todo?.view?.reason === "usage_limit") return row.line; // with when it resets
  if (row.todo && !row.group && mainHasIt(row.todo)) return t("cockpit.with_main");
  if (waitsOutside(row) && !row.running) return waitName("external");
  return row.todo && !row.group && handedIn(row.todo) ? t("assistant-tasks.review_pending") : t("cockpit.zone_active");
}

/** What finished between two readings of the mission: in progress in the first, done in the second. */
export function justFinished(before: Mission, after: Mission): string[] {
  if (!before.loaded) return [];
  const active = new Set(before.active.map((row) => row.id));
  return after.done.flatMap((row) => active.has(row.id) && !closedUndone(row.todo!) ? [row.id] : []);
}
