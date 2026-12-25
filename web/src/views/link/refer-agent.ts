// "Reference in Main chat": an Agent put over Main's message box, where the owner writes what they want of it. Nothing is sent.
import { isInlineMention } from "../../lib/inline-mentions";
import { addContext, getContexts, newContext, whenComposer, type ComposerHandle } from "../../lib/links";
import { sessionQuote } from "../../lib/mentions";
import type { Session } from "../../lib/types";
import { preloadContextChips } from "./ContextChips";
import { takeOff } from "./flight";
import { personaTarget } from "./handoff";

// this comes as the menu opens, and with it what the Agent is drawn with over the box
void preloadContextChips().catch(() => {});

/** A phone's page takes some frames to come, and a box under another page takes no keyboard. */
const FRAMES = 60;
function write(box: ComposerHandle, frames = FRAMES): void {
  box.focus();
  if (!(document.activeElement instanceof HTMLTextAreaElement) && frames > 0) requestAnimationFrame(() => write(box, frames - 1));
}

/** Has to be called in the press itself: the step to Main and the closing of the menu it came from are one step back then. The Agent is told of as an @ in
 *  the box tells of it, and stands there once, however often it is put there. */
export function referInMain(s: Session): void {
  const main = personaTarget(), { title, url, text } = sessionQuote(s), goOver = takeOff(s);
  const had = getContexts(main.key).some((c) => c.url === url && !isInlineMention(c));
  if (!had) addContext(main.key, newContext("context", title, url, text));
  main.go();
  goOver(main.key, had);
  whenComposer(main.key, (box) => write(box));
}
