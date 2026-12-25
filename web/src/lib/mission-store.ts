// The mission as it is now, for whoever names a task: the cockpit's parts, and a task's name in a reply (ui/EntityReference).
// Whether a task waits for the owner is answered here alone, by the list the rail draws, so no two places can disagree.
// The provider (views/cockpit/mission-context.tsx) feeds it.
import { createContext, useContext } from "react";
import { taskLook, type Mission, type TaskState } from "./mission";
import { usePicked } from "./store-state";

export interface MissionView extends Mission {
  /** Finished a moment ago, and not among `done` yet: the count moves when the card folds. */
  fresh: Mission["done"];
  /** The hub is reached: nothing pretends to be live without it. */
  online: boolean;
  /** The tasks and the decisions were read and are this assistant's: only then does an empty list say there is nothing. */
  known: boolean;
  /** They are being read for the first time, and nothing has failed. */
  reading: boolean;
  /** Keeps the fresh cards standing while the pointer is on one. */
  hold: (on: boolean) => void;
}

export const EMPTY_MISSION: Mission = { tasks: new Map(), loaded: false, needs: [], active: [], agents: [], waiting: [], reminders: [], done: [] };

/** The mission as it is now, for whoever draws a part of it. */
export function missionStore(view: MissionView) {
  const listeners = new Set<() => void>();
  return {
    read: () => view,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    },
    publish: (next: MissionView) => {
      if (next === view) return;
      view = next;
      for (const listener of listeners) listener();
    },
  };
}
export const MissionContext = createContext(missionStore({ ...EMPTY_MISSION, fresh: [], online: false, known: false, reading: true, hold: () => {} }));

/** One part of the mission, drawn again only when that part changes: a value, or a flat array of what the mission holds.
 *  Every line of the chat that names a task reads it, and an Agent at work moves the mission all the time. */
export function useMissionPart<T>(pick: (mission: MissionView) => T): T {
  const store = useContext(MissionContext);
  return usePicked(store.subscribe, () => pick(store.read()));
}
export const useMission = () => useMissionPart((mission) => mission);

/** Where a task stands now, for a line that names it elsewhere; undefined for one the list does not hold. */
export function useTaskState(id: string | undefined): TaskState | undefined {
  return useMissionPart((mission) => {
    const row = id ? mission.tasks.get(id) : undefined;
    return row && taskLook(row, mission.online).state;
  });
}
