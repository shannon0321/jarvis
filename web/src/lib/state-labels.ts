// The one set of names for an agent's and a task's state on the web (#3415; AGENTS/protocol/i18n.md "Agent states",
// AGENTS/protocol/agent-states.md): every page takes its state words from here, so a state is never Needs you on one page and Waiting for you
// on the next. The words are in lib-state-labels.json; state-labels.test.ts keeps other namespaces from defining them.
import { t } from "../i18n";
import type { AgentState, TodoLaunchState } from "./types";

/** An agent's state (AgentState), Waiting, Waiting in the background (#6045), Awaiting reply (#5096), Just finished (an agent's turn or a to-do, #9751), Finished, not opened (an agent's turn past Just finished, #14447), and the states only a task or a summary has: Done, Interrupted, Follow-up, Not started, Didn't start; Ended unexpectedly, an Agent that stopped without being asked to (lib/session-list-state.ts sessionAlertState). A task whose agent waits to be brought back (#3274) is named by what it waits on (waitName). */
export type StateName = AgentState | "waiting" | "bg_waiting" | "awaits_reply" | "just_finished" | "unopened" | "done" | "interrupted" | "follow_up" | "not_started" | "failed" | "ended_unexpectedly" | "ended_unexpectedly_done";

export function stateName(s: StateName): string {
  return t(`lib-state-labels.${s}`);
}

/** What a waiting task waits on (#11090, lib/todos.ts todoWait): another Agent, something outside Persona, or its own
 *  background work or a retry that brings it back. None asks anything of the owner. */
export type WaitReason = "prerequisite" | "external" | "background";

/** A waiting task's state word: Waiting on a prerequisite, on something external, on background work. */
export function waitName(r: WaitReason): string {
  return t(`lib-state-labels.waits_${r}`);
}

export function launchLabel(state: TodoLaunchState): string {
  switch (state) {
    case "waiting_prerequisites": return t("assistant-tasks.status_waiting_prerequisites");
    case "queued": return t("assistant-tasks.status_queued");
    case "starting": return t("assistant-tasks.status_starting");
    case "unconfirmed": return t("assistant-tasks.status_start_unconfirmed");
  }
}

/** The states a list counts in its headers and summaries: "3 need you". */
export type CountedState = "needs_you" | "working" | "bg_waiting" | "unread" | "done";

export function stateCount(s: CountedState, count: number): string {
  return t(`lib-state-labels.count_${s}`, { count });
}

/** The label for marking all finished, unseen agents as seen, optionally with a count. */
export function markAllSeenLabel(count?: number): string {
  return count === undefined ? t("lib-state-labels.mark_all_seen") : t("lib-state-labels.mark_all_seen_count", { count });
}

export const STATE_LABEL: Record<AgentState, string> = {
  needs_you: stateName("needs_you"),
  working: stateName("working"),
  unread: stateName("unread"),
  idle: stateName("idle"),
  offline: stateName("offline"),
  unknown: stateName("unknown"),
};
