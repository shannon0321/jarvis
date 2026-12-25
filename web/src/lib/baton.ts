// Whose move it is on a task that has begun, for the line under it wherever tasks are listed (views/cockpit/BatonLine.tsx): whoever has it now,
// and the other of the two that share it, whoever does the work and whoever checks it.
import { mainHasIt, taskLook, type Mission, type MissionRow, type TaskState } from "./mission";
import { latestReview } from "./supervision";
import { timeMs } from "./times";
import { ownerAgent } from "./todo-members";
import { supervisionAgentOf, supervisionRole } from "./todo-supervisor";
import type { Todo, TodoAgent } from "./todos";

export interface Baton {
  /** Whoever does the work, whoever checks it, its owner, or somebody outside; `nobody` while it goes on by itself later. */
  has: "works" | "checks" | "owner" | "outside" | "nobody";
  works?: TodoAgent;
  /** Who checks it, an Agent or Main; none where nobody does. Main closes what an Agent has checked, and sees to a start that failed. */
  checks?: TodoAgent | "main";
  /** Whoever has it is at it this moment. */
  turns: boolean;
  /** Since when they have it, in ms; 0 where that is not known. */
  since: number;
}

/** None for one that is over, is a goal (its parts tell), or waits with nobody on it yet. */
export function batonOf(row: MissionRow, state: TaskState, todos: readonly Todo[]): Baton | undefined {
  const { todo } = row, sup = todo?.supervision;
  if (!todo || row.group || todo.done_at) return undefined;
  const works = ownerAgent(todo), closes = sup?.state === "ready_for_main_closeout";
  const checks = closes || mainHasIt(todo) ? "main" : sup?.supervisor ? supervisionAgentOf(todo, supervisionRole(todo, todos)) ?? "main" : undefined;
  const has = row.asking ? "owner" : state === "handed" ? "checks" : state === "live" ? "works" : state === "waits" && row.wait?.kind === "outside" ? "outside" : "nobody";
  if (has === "nobody" && !works) return undefined;
  return {
    has, works, checks, turns: has === "works" || has === "checks" && Boolean(row.goesOn || sup?.run_started_at),
    since: has !== "checks" ? row.movedAt : timeMs(closes ? latestReview(sup)?.at : sup?.pending_since ?? sup?.progress?.at),
  };
}

/** What a goal's parts are at, each counted once: over, with somebody at it (whoever does the work or whoever checks it), waiting for the
 *  owner, failed, and waiting for whatever else, also those nobody is on yet. One that was called off is no part any more. */
export interface PartCounts { done: number; live: number; needs: number; failed: number; waits: number }
const PART: Readonly<Partial<Record<TaskState, keyof PartCounts>>> = { done: "done", live: "live", handed: "live", needs: "needs", failed: "failed", waits: "waits", away: "waits" };

export function partsOf(row: MissionRow, tasks: Mission["tasks"], online: boolean): PartCounts {
  const counts: PartCounts = { done: 0, live: 0, needs: 0, failed: 0, waits: 0 };
  for (const child of row.group?.children ?? []) {
    const part = tasks.get(child.id), kind = part && PART[taskLook(part, online).state];
    if (kind) counts[kind]++;
  }
  return counts;
}
