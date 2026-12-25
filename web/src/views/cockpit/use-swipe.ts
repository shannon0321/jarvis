// A finger takes the open card aside: to the next question or the one before it. The card follows the finger, goes on where it was let go far or
// fast enough, else it is back. A mouse has the segments and the arrow keys.
import { useRef, type PointerEvent } from "react";
import { DEPTH, play } from "./motion";

/** From here on it is a swipe and no longer a press. */
const SLOP_PX = 10;
/** Let go this far aside, or this fast, the card goes. */
const FAR_PX = 56, FAST = .5;
/** What takes a finger sideways itself. */
const OWN = "input, textarea, pre, [data-scroll-x]";

/** The handlers of the box the card stands in; the card leaves the sideways way to them (touch-action: pan-y). `on` is told how far it stands aside. */
export function useSwipe(card: () => HTMLElement | null | undefined, on: (by: 1 | -1, aside: number) => void) {
  const from = useRef<{ x: number; y: number; at: number; by: number }>(undefined), swiped = useRef(0);
  const end = (e: PointerEvent, goes: boolean) => {
    const start = from.current, el = card();
    from.current = undefined;
    if (!start?.by || !el) return;
    swiped.current = e.timeStamp;
    if (goes && (Math.abs(start.by) > FAR_PX || Math.abs(start.by) / Math.max(1, e.timeStamp - start.at) > FAST)) return on(start.by < 0 ? 1 : -1, start.by);
    el.style.transform = "";
    play(el, [{ transform: `translateX(${start.by}px)` }, { transform: "none" }], DEPTH);
  };
  return {
    onPointerDown: (e: PointerEvent) => {
      from.current = e.pointerType === "touch" && e.isPrimary && !(e.target as Element).closest(OWN) ? { x: e.clientX, y: e.clientY, at: e.timeStamp, by: 0 } : undefined;
    },
    onPointerMove: (e: PointerEvent) => {
      const start = from.current, el = card();
      if (!start || !el) return;
      const x = e.clientX - start.x, y = e.clientY - start.y;
      if (!start.by) {
        if (Math.abs(y) > SLOP_PX) from.current = undefined;
        if (Math.abs(x) <= SLOP_PX || Math.abs(x) <= Math.abs(y)) return;
        // wherever the finger goes from here, it is this card's
        e.currentTarget.setPointerCapture?.(e.pointerId);
      }
      start.by = x - Math.sign(x) * SLOP_PX || Math.sign(x);
      el.style.transform = `translateX(${start.by}px)`;
    },
    onPointerUp: (e: PointerEvent) => end(e, true),
    onPointerCancel: (e: PointerEvent) => end(e, false),
    // the end of a swipe presses nothing
    onClickCapture: (e: { timeStamp: number; preventDefault: () => void; stopPropagation: () => void }) => {
      if (!swiped.current || e.timeStamp - swiped.current > 80) return;
      e.preventDefault();
      e.stopPropagation();
    },
  };
}
