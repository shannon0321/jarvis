// Pure projection for the unified single work tree (One Single Unified Tree):
// classifies primary workers and recursive `source: "spawned"` collaborating sub-agents into the strict 3-tier gravity
// order (Running on top -> Waiting/Idle collapsible -> Completed/Ended at the very bottom) while preserving static
// `folder · model · effort` metadata and `#45` missing-row (`lookup.gone`) offline handling.
import { agentLook } from "./agent-look";
import { agentKey } from "./agent-role";
import { runsOn } from "./agent-runs";
import { foldedState } from "./child-sessions";
import type { MissionRow, TaskState } from "./mission";
import { taskTeam, type AgentPart, type TeamRow } from "./task-tree";
import type { SessionLookup, Todo, TodoAgent } from "./todos";
import type { Machine, Session } from "./types";

export type TreeTier = "run" | "wait" | "done";
export type AgentMarkState = "live" | "needs" | "failed" | "waits" | "away" | "done" | "agent";

export interface ClassifiedMember {
  row: TeamRow;
  key: string;
  tier: TreeTier;
  mark: AgentMarkState;
  /** Visual nesting depth under its owner (0 = direct helper, >= 1 = grandchild/deeper, clamped in UI with `↳`). */
  nestedDepth: number;
  session?: Session;
  away: boolean;
  gone: boolean;
  /** Full 4-part runs-on facts: [computer, directory, model, effort]. */
  four: string[];
  /** Static `folder · model · effort` subtitle (or with computer when remote). Never includes `session.activity`. */
  staticMeta: string;
  /** Wait object from agentLook when waiting on its own. */
  ownWait?: ReturnType<typeof agentLook>["wait"];
  sharedWait?: boolean;
}

export interface SubtaskMembers {
  checks?: AgentPart;
  workers: ClassifiedMember[];
  /** Spawned collaborating sub-agents grouped in strict 3-tier order. */
  runningHelpers: ClassifiedMember[];
  waitingHelpers: ClassifiedMember[];
  doneHelpers: ClassifiedMember[];
  /** Released non-spawned workers (for single-task ended history). */
  endedWorkers: ClassifiedMember[];
}

const dots = (...words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");

/** What one dot of a fold says of a row it holds: an Agent's mark, or where a subtask stands. */
export type DotState = AgentMarkState | TaskState;

/** Most urgent first; an idle Agent and a subtask called off weigh the same, and least. */
const DOT_RANK: Record<DotState, number> = { needs: 0, failed: 1, live: 2, handed: 2, waits: 3, away: 4, done: 5, agent: 6, undone: 6 };
export const byUrgency = (a: DotState, b: DotState) => DOT_RANK[a] - DOT_RANK[b];

/** The dots a fold draws for the rows it holds, most urgent first: one for each up to five. Past five, four: one at least of
 *  each state there is (the four most urgent), and how many more it holds. */
export function dotsOf(marks: readonly DotState[]): { dots: DotState[]; more: number } {
  const all = marks.map((mark) => mark === "handed" ? "live" : mark).sort(byUrgency);
  if (all.length <= 5) return { dots: all, more: 0 };
  const dots = [...new Set(all)].slice(0, 4), rest = [...all];
  for (const state of dots) rest.splice(rest.indexOf(state), 1);
  return { dots: [...dots, ...rest.slice(0, 4 - dots.length)].sort(byUrgency), more: all.length - 4 };
}

/** The room a fold's dots take at the end of its owner's first line (`data-has-dots`, unified-tree.css), by what is drawn. */
export function dotsRoom(marks: readonly DotState[]): "1" | "2" | "3-5" | "many" | undefined {
  if (!marks.length) return undefined;
  const { dots, more } = dotsOf(marks);
  return more ? "many" : dots.length > 2 ? "3-5" : dots.length === 2 ? "2" : "1";
}

/** Formats static `folder · model · effort` metadata without ever including live `session.activity`. */
export function staticRunsLine(four: readonly string[], includeComputer = false): string {
  const [computer, directory, model, effort] = four;
  if (includeComputer) return dots(computer, directory, model, effort);
  return dots(directory, model, effort) || computer || "";
}

/** Classifies a single TeamRow into its visual mark and 3-tier gravity bucket (run | wait | done). */
export function classifyMember(
  row: TeamRow,
  task: MissionRow,
  lookup: SessionLookup,
  machines: readonly Machine[],
  parentMachineId?: string,
  nestedDepth = 0,
): ClassifiedMember {
  const { agent: who, at, failed, ended } = row;
  const key = agentKey(who);
  const session = lookup(who.machine_id, who.session_id);
  const machine = machines.find((m) => m.id === who.machine_id);
  const away = machine?.online === false;
  const gone = Boolean(!session && lookup.gone?.(who.machine_id, who.session_id));
  const four = runsOn(who, session, machine?.name ?? "");
  const includeComputer = Boolean(parentMachineId && who.machine_id && who.machine_id !== parentMachineId);
  const staticMeta = staticRunsLine(four, includeComputer);

  if (ended) {
    return { row, key, tier: "done", mark: "done", nestedDepth, session, away, gone, four, staticMeta };
  }
  if (failed) {
    return { row, key, tier: "run", mark: "failed", nestedDepth, session, away, gone, four, staticMeta };
  }
  const look = session && !session.archived ? agentLook(session, task, foldedState(session)) : undefined;
  // `#45`: an Agent whose row the hub no longer pushes (or whose computer is offline) is out of reach, never running.
  const is = away || gone ? "offline" : look?.state ?? (at === "works" ? "working" : "offline");
  const mark: AgentMarkState =
    at === "handed" ? "done"
    : is === "needs_you" ? "needs"
    : is === "offline" ? "away"
    : is === "working" ? "live"
    : is === "waits" ? "waits"
    : "agent";
  const tier: TreeTier = mark === "live" || mark === "needs" ? "run" : "wait";
  return {
    row, key, tier, mark, nestedDepth, session, away, gone, four, staticMeta,
    ownWait: look?.wait, sharedWait: look?.shared,
  };
}

/** Projects a task's primary workers and recursive `source: "spawned"` collaborating sub-agents into strict 3-tier order. */
export function subtaskMembers(
  todo: Todo,
  todos: readonly Todo[],
  task: MissionRow,
  state: { asking: boolean; live: boolean; lookup: SessionLookup },
  machines: readonly Machine[],
): SubtaskMembers {
  const team = taskTeam(todo, todos, state);
  const primary = team.rows.find((r) => r.agent.source !== "spawned");
  const primaryMid = primary?.agent.machine_id;

  const workers: ClassifiedMember[] = [];
  const runningHelpers: ClassifiedMember[] = [];
  const waitingHelpers: ClassifiedMember[] = [];
  const doneHelpers: ClassifiedMember[] = [];
  const endedWorkers: ClassifiedMember[] = [];

  for (const r of team.rows) {
    if (r.agent.source === "spawned") {
      // Depth 1 under primary worker -> nestedDepth 0; Depth >= 2 -> nestedDepth >= 1 (clamped visually with `↳`).
      const nestedDepth = Math.max(0, r.depth - (primary ? 1 : 0));
      const c = classifyMember(r, task, state.lookup, machines, primaryMid, nestedDepth);
      if (c.tier === "run") runningHelpers.push(c);
      else waitingHelpers.push(c);
    } else {
      workers.push(classifyMember(r, task, state.lookup, machines, undefined, 0));
    }
  }

  for (const r of team.ended) {
    const c = classifyMember(r, task, state.lookup, machines, primaryMid, 0);
    if (r.agent.source === "spawned") doneHelpers.push(c);
    else endedWorkers.push(c);
  }

  // Urgent helpers (`needs`, `failed`) pin ahead of ordinary `live` helpers within Running.
  const urgentRank = (m: ClassifiedMember) => (m.mark === "needs" || m.mark === "failed" ? 0 : 1);
  runningHelpers.sort((a, b) => urgentRank(a) - urgentRank(b));

  return { checks: team.checks, workers, runningHelpers, waitingHelpers, doneHelpers, endedWorkers };
}

/** Helper to collect every TodoAgent across a SubtaskMembers projection (for team-name resolution). */
export function memberAgentsList(m: SubtaskMembers): { agent: TodoAgent; called: string }[] {
  return [...m.workers, ...m.runningHelpers, ...m.waitingHelpers, ...m.doneHelpers, ...m.endedWorkers].map((x) => ({
    agent: x.row.agent,
    called: x.row.called,
  }));
}
