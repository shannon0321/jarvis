// The questions of the tray, each with what the page can do with it beside others and what is chosen on it.
import { useSyncExternalStore } from "react";
import { isChosen, stagedAction, type StagedAction } from "../../lib/decision-batch";
import { getDecisionDraftsSnapshot, subscribeDecisionDrafts } from "../../lib/decision-drafts";
import { interactionDraftsRevision, subscribeInteractionDrafts } from "../../lib/interaction-drafts";
import type { MissionNeed } from "../../lib/mission";
import { useTodoLookup } from "../../lib/todo-owner-needs";

/** Which question it is, whatever became of it since: a new version of it keeps its place. */
export const questionOf = (key: string | undefined) => key?.slice(0, key.lastIndexOf("@"));

/** One of the questions, and what this page can do with it beside others. */
export interface TrayItem { need: MissionNeed; card?: StagedAction; chosen: boolean }

export function useTrayItems(needs: readonly MissionNeed[]): TrayItem[] {
  const lookup = useTodoLookup();
  // what is chosen is kept with each card's draft
  useSyncExternalStore(subscribeDecisionDrafts, getDecisionDraftsSnapshot, getDecisionDraftsSnapshot);
  useSyncExternalStore(subscribeInteractionDrafts, interactionDraftsRevision, interactionDraftsRevision);
  return needs.map((need) => {
    const card = stagedAction(need.action, (ix) => lookup(ix.machine_id, ix.session_id));
    return { need, card, chosen: Boolean(card && isChosen(card)) };
  });
}
