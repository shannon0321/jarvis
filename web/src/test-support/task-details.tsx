// A task as the right column shows it, over the store's row and its detail read: for tests of what a task says and does. It follows a
// task opened from it.
import { act } from "react";
import { getCockpit, setWhole } from "../lib/cockpit";
import { useColumn } from "../lib/entry";
import { MissionProvider } from "../views/cockpit/mission-context";
import { TaskPage } from "../views/cockpit/TaskBrief";

export function TaskDetails({ selectedId }: { selectedId?: string }) {
  const { task } = useColumn(), id = task?.id ?? selectedId;
  return id ? <MissionProvider><div data-testid="task-details"><TaskPage key={id} id={id} title={task?.title ?? ""} /></div></MissionProvider> : null;
}

/** Opens what of the task waits behind a name: who worked on it, its notes, its decisions. */
export const unfoldDetails = () => act(async () => document.querySelectorAll<HTMLButtonElement>("[data-detail-fold][aria-expanded=false]").forEach((fold) => fold.click()));
/** What was opened is folded again: it stays open for as long as the page does. */
export const foldDetails = () => getCockpit().whole.forEach((name) => setWhole(name, false));
