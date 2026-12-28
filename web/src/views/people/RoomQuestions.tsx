// What waits for the owner's answer in one shared chat, over that chat's message box: the same cards as in the tray beside the
// Main chat (cockpit/DecisionDock.tsx), so that one answer settles both.
import { useCallback, useEffect, useRef, useState } from "react";
import type { MissionNeed } from "../../lib/mission";
import { hasFinePointer } from "../../lib/viewport";
import { DecisionDock } from "../cockpit/DecisionDock";
import { useMissionPart } from "../cockpit/mission-context";
import { PartBoundary } from "../PartBoundary";

export interface RoomQuestionsProps {
  /** The room's id. */
  room: string;
  /** The chat is looked at beside the page (ChatPeek.tsx): its keys are its own only while the keyboard is in it. */
  aside?: boolean;
}

/** On a touch screen, a field outside the tray that takes typing has the keyboard up: the tray makes room for it, as Main's does. */
function useTypingElsewhere(): boolean {
  const [typing, setTyping] = useState(false);
  useEffect(() => {
    if (hasFinePointer()) return;
    const field = (at: EventTarget | null) => at instanceof Element && at.matches("textarea, input") && !at.closest("[data-decision-dock]");
    const into = (e: FocusEvent) => setTyping(field(e.target));
    const out = (e: FocusEvent) => setTyping(field(e.relatedTarget));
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

export function RoomQuestions({ room, aside }: RoomQuestionsProps) {
  const only = useCallback((need: MissionNeed) => need.chat === room, [room]);
  const asked = useMissionPart((mission) => mission.needs.some(only));
  const typing = useTypingElsewhere();
  // what waited already as the chat was opened stands there with it; whatever is asked from then on comes late
  const late = useRef(!asked);
  useEffect(() => { if (!asked) late.current = true; }, [asked]);
  return asked ? <PartBoundary key={room}><DecisionDock only={only} aside={aside} late={late.current} keyboard={typing} onDismissKeyboard={dismissKeyboard} /></PartBoundary> : null;
}
