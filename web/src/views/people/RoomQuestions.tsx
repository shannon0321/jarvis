// Questions in one private run use the same cards as the tray in Main, so that one answer settles both.
import { useCallback, useEffect, useState } from "react";
import type { MissionNeed } from "../../lib/mission";
import { hasFinePointer } from "../../lib/viewport";
import { DecisionDock } from "../cockpit/DecisionDock";
import { PartBoundary } from "../PartBoundary";

const outsideField = (at: EventTarget | null) => at instanceof Element && at.matches("textarea, input") && !at.closest("[data-decision-dock]");

/** On a touch screen, a field outside the tray that takes typing has the keyboard up: the tray makes room for it, as Main's does. */
function useTypingElsewhere(): boolean {
  const [typing, setTyping] = useState(() => !hasFinePointer() && outsideField(document.activeElement));
  useEffect(() => {
    if (hasFinePointer()) return;
    const into = (e: FocusEvent) => setTyping(outsideField(e.target));
    const out = (e: FocusEvent) => setTyping(outsideField(e.relatedTarget));
    document.addEventListener("focusin", into);
    document.addEventListener("focusout", out);
    return () => {
      document.removeEventListener("focusin", into);
      document.removeEventListener("focusout", out);
    };
  }, []);
  return typing;
}

const dismissKeyboard = () => (document.activeElement as HTMLElement | null)?.blur();

export function RoomQuestions({ room, needs, batchFooter }: { room: string; needs: ReadonlySet<string>; batchFooter: boolean }) {
  const only = useCallback((need: MissionNeed) => needs.has(need.key), [needs]);
  const includes = useCallback((need: MissionNeed) => need.chat === room, [room]);
  const typing = useTypingElsewhere();
  return <PartBoundary><DecisionDock only={only} aside batch={{ includes, footer: batchFooter }} keyboard={typing} onDismissKeyboard={dismissKeyboard} /></PartBoundary>;
}
