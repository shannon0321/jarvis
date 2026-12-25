import { showNeed } from "../../lib/cockpit";
import { showMain } from "../../lib/handoff";
import { openingCard } from "../chat/card-tap-guard";

/** Puts the question `need` in front of the owner, with the keyboard: Main has the middle, and the tray over the message box shows
 *  it (DecisionDock.tsx). */
export function revealNeed(need: string) {
  showMain();
  openingCard();
  showNeed(need);
}
