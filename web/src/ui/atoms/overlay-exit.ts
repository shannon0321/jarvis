import { useLayoutEffect, useState } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { TOAST_EXIT_MS } from "../../lib/toast";

/** How long an overlay takes to leave: a little quicker than the enter it undoes (the card's and a toast's slide-up
 *  in --dur-state, the sheet's in --dur-layout). `glide`: a toast moving to its new place in the stack. */
export const EXIT_MS = { card: 150, sheet: 210, toast: TOAST_EXIT_MS, glide: 200 } as const;
/** The card goes back the way it came in (slide-up's first frame, styles.css). */
export const CARD_OUT: Keyframe[] = [{ opacity: 1, transform: "none" }, { opacity: 0, transform: "translateY(8px) scale(0.985)" }];

/** Calls `done` once the animations finish, or `ms` and a margin later if they never do (a hidden tab, an element
 *  that was not there); returns the cancel, which stops them without calling `done`. */
function afterAll(anims: (Animation | undefined)[], ms: number, done: () => void): () => void {
  let over = false;
  const end = () => {
    if (over) return;
    over = true;
    clearTimeout(timer);
    done();
  };
  const timer = setTimeout(end, ms + 120);
  const live = anims.filter((a): a is Animation => !!a);
  Promise.all(live.map((a) => a.finished)).then(end, () => {}); // a cancelled one rejects: the cancel ran already
  return () => {
    over = true;
    clearTimeout(timer);
    live.forEach((a) => a.cancel());
  };
}

/** Keeps an overlay on screen while it leaves: after `open` turns false it stays mounted (`leaving`) while `play`'s
 *  animations run, then goes. Opened again on the way out, it stops them and is simply open. */
export function useExit(open: boolean, ms: number, play: () => (Animation | undefined)[]) {
  const [leaving, setLeaving] = useState(false);
  const [was, setWas] = useState(open);
  if (was !== open) {
    // adjusted while rendering, like Collapse: the frame that closes it already has it leaving, not gone
    setWas(open);
    setLeaving(!open && exitsPlay());
  }
  useLayoutEffect(() => {
    if (!leaving) return;
    return afterAll(play(), ms, () => setLeaving(false));
  }, [leaving]);
  return { mounted: open || leaving, leaving };
}
