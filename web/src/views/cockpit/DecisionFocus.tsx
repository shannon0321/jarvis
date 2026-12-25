import { useEffect } from "react";
import { FOCUS_DECISION_EVENT, type FocusDecisionDetail } from "../../lib/entity-reference-live";
import { sameManager, useShownManager } from "../../lib/manager-choice";
import { useMissionPart } from "./mission-context";
import { revealNeed } from "./reveal-need";

/** A decision named somewhere in the app opens its card in the tray, while it still waits for an answer. */
export function DecisionFocus() {
  const needs = useMissionPart((mission) => mission.needs);
  const manager = useShownManager();
  useEffect(() => {
    const focus = (event: Event) => {
      const { detail } = event as CustomEvent<FocusDecisionDetail>;
      const need = needs.find((n) => n.action.kind === "decision" && n.action.id === detail?.id);
      if (!need || detail.manager && !sameManager(detail.manager, manager)) return;
      detail.handled = true;
      revealNeed(need.key);
    };
    window.addEventListener(FOCUS_DECISION_EVENT, focus);
    return () => window.removeEventListener(FOCUS_DECISION_EVENT, focus);
  }, [needs, manager]);
  return null;
}
