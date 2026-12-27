// How an Agent stands, in the left column, on its task's page and where the chat names it: by what it does itself, then by what it waits
// for. With nothing of its own it goes by the task it has, so that no two places say different things of the same work.
import { turnStatus } from "./format";
import { taskLook, type MissionRow } from "./mission";
import { sessionListState } from "./session-list-state";
import { countedAgents } from "./todo-members";
import type { TodoWait } from "./todo-view-wire";
import type { AgentState, Session } from "./types";
import { moves, waitOf } from "./waits";

export interface AgentLook {
  state: AgentState | "waits";
  wait?: TodoWait;
  /** The wait is its task's, which says it where the two stand together. */
  shared?: boolean;
}

/** A finished turn is independent of the task's outcome. An empty session or a name alone has no result. */
export function agentWorkMark(s: Session | undefined, state: AgentLook["state"] | undefined) {
  if (state === "needs_you") return "needs";
  if (state === "offline") return "away";
  if (state === "waits") return "waits";
  const status = s && turnStatus(s);
  if (status === "offline" || status === "interrupted" || s?.archived) return "away";
  if (s?.awaiting_first_message || s?.starting) return "not_started";
  if (state === "working") return "live";
  return (state === "idle" || state === "unread") && s && !s.turn_error ? "agent" : "unknown";
}

export type AgentWorkMark = ReturnType<typeof agentWorkMark>;

/** `task`: the one its row names, as the mission has it. `state`: where a parent stands as its child sessions do (lib/child-sessions.ts). */
export function agentLook(s: Session, task: MissionRow | undefined, state = sessionListState(s)): AgentLook {
  if (state === "needs_you" || state === "offline") return { state };
  if (moves(s) || state === "working" && !s.background_waiting) return { state: "working" };
  const wait = waitOf(s);
  if (wait) return { state: "waits", wait };
  if (state === "working") return { state };
  const on = task?.todo && !task.later ? countedAgents(task.todo) : [];
  const mine = on.find((a) => a.machine_id === s.machine_id && a.session_id === s.session_id);
  if (!mine || mine.assignment?.state === "done") return { state };
  const its = taskLook(task!, true).state;
  if (its === "waits") return { state: "waits", wait: task!.wait, shared: true };
  // a stop is not believed at once: until it is, its task is under way, and so is whoever has it alone
  return { state: its === "live" && on.length === 1 && !task!.group ? "working" : state };
}
