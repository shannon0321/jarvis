import { useEffect, useMemo, useRef } from "react";

import {
  followsAgain, isScrollbarPress, leavesOnKey, leavesOnScrollbarDrag, leavesOnTouch, leavesOnWheel,
  scrollsUpOnKey, scrollsUpOnTouch, scrollsUpOnWheel,
} from "../../lib/disclosure";
import { endGap } from "./chat-scroll-place";
import { scrollsAFold } from "./fold-scroll";

type Direction = "up" | "down" | undefined;

/** Tracks the reader's intent separately from scroll events, which can come from layout or navigation. */
export function useChatScrollIntent(
  scroller: HTMLDivElement | null,
  onUp: (canLeaveEnd: () => boolean) => void,
  onDownAtEnd?: () => void,
) {
  const input = useRef({ direction: undefined as Direction, dragging: false });
  const requestUp = useRef(onUp);
  requestUp.current = onUp;
  const requestDown = useRef(onDownAtEnd);
  requestDown.current = onDownAtEnd;

  useEffect(() => {
    if (!scroller) return;
    const size = () => ({ scrollHeight: scroller.scrollHeight, clientHeight: scroller.clientHeight });
    const point = (up: boolean, down: boolean, canLeave: () => boolean) => {
      input.current.direction = up ? "up" : down ? "down" : undefined;
      if (up) requestUp.current(canLeave);
      else if (down && requestDown.current && endGap(scroller) <= 0) requestDown.current();
    };
    const wheel = (e: WheelEvent) => {
      const { deltaX, deltaY } = e;
      if (scrollsAFold(e.target, scroller, deltaY)) return;
      point(scrollsUpOnWheel(deltaX, deltaY), scrollsUpOnWheel(deltaX, -deltaY),
        () => leavesOnWheel({ deltaX, deltaY, ...size() }));
    };
    let startY: number | null = null;
    const touchStart = (e: TouchEvent) => {
      startY = e.touches[0]?.clientY ?? null;
      input.current.direction = undefined;
    };
    const touchMove = (e: TouchEvent) => {
      const y = e.touches[0]?.clientY;
      const start = startY;
      if (start === null || y === undefined || scrollsAFold(e.target, scroller, start - y)) return;
      point(scrollsUpOnTouch(start, y), scrollsUpOnTouch(y, start),
        () => leavesOnTouch({ startY: start, y, ...size() }));
    };
    const key = (e: KeyboardEvent) => {
      const target = e.target instanceof Element ? e.target : null;
      if (target?.closest("input, textarea, [contenteditable=true]")) return;
      if (e.defaultPrevented || (target && target !== document.body && !scroller.contains(target))) return;
      point(scrollsUpOnKey(e.key), ["ArrowDown", "PageDown", "End", " "].includes(e.key) && !e.shiftKey,
        () => leavesOnKey({ key: e.key, ...size() }));
    };
    const down = (e: PointerEvent) => { input.current.dragging = isScrollbarPress({ targetIsView: e.target === scroller }); };
    const up = () => { input.current.dragging = false; };
    scroller.addEventListener("wheel", wheel, { passive: true });
    scroller.addEventListener("touchstart", touchStart, { passive: true });
    scroller.addEventListener("touchmove", touchMove, { passive: true });
    scroller.addEventListener("pointerdown", down);
    window.addEventListener("pointerup", up);
    window.addEventListener("keydown", key);
    return () => {
      input.current.dragging = false;
      scroller.removeEventListener("wheel", wheel);
      scroller.removeEventListener("touchstart", touchStart);
      scroller.removeEventListener("touchmove", touchMove);
      scroller.removeEventListener("pointerdown", down);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("keydown", key);
    };
  }, [scroller]);

  return useMemo(() => ({
    reset: () => { input.current.direction = undefined; },
    wantsEarlier: () => input.current.direction === "up",
    scroll(el: HTMLElement, delta: number, mayFollow: boolean) {
      const state = input.current;
      const leaves = leavesOnScrollbarDrag({ dragging: state.dragging, delta });
      if (leaves) state.direction = "up";
      const follows = mayFollow && delta > 0 && (state.direction === "down" || state.dragging) &&
        followsAgain({ gap: endGap(el), delta });
      return { leaves, follows };
    },
  }), []);
}
