// Folding rows, and following the end of a scrolled list.

import { t } from "../i18n";

/** What a collapse renders: lazy ones mount their children when they open and keep them while the height runs back to
 *  zero (the content goes down with the height instead of vanishing), then drop them. */
export function collapseMounted(lazy: boolean, open: boolean, closing: boolean): boolean {
  return !lazy || open || closing;
}

// ── following the end (cindy's autoFollowIntent) ──
//
// Only the reader leaves the end, and only by saying so: the wheel or a trackpad going up, a finger pulling the list
// down, PageUp / ↑ / Home, dragging the scroll bar up. A scroll event alone never does (#1340: the chat's own pin whose
// event lands after more content did sees the end far away). Back near the end, following picks up again.

/** Scrolling down within this far of the end follows again. */
const REPIN_NEAR = 100;
export const nearEnd = (gap: number): boolean => gap < REPIN_NEAR;
/** A finger has to move this far before it counts as pulling the list. */
const TOUCH_INTENT = 8;
/** A scroll bar drag moving the offset up by more than this leaves the end. */
const SCROLLBAR_DEAD_ZONE = 2;
/** Unfolding a card holds off following this long, the clicked row held where it was. */
export const UNFOLD_PAUSE = 300;

const UP_KEYS = new Set(["PageUp", "ArrowUp", "Home"]);

/** Whether there is anything to scroll (a list that fits cannot leave its end). */
const scrollable = (m: { scrollHeight: number; clientHeight: number }) => m.scrollHeight - m.clientHeight > 1;

export const scrollsUpOnWheel = (deltaX: number, deltaY: number): boolean => deltaY < 0 && Math.abs(deltaY) >= Math.abs(deltaX);
export const scrollsUpOnTouch = (startY: number, y: number): boolean => y - startY > TOUCH_INTENT;
export const scrollsUpOnKey = (key: string): boolean => UP_KEYS.has(key);

export function leavesOnWheel(m: { deltaX: number; deltaY: number; scrollHeight: number; clientHeight: number }): boolean {
  return scrollsUpOnWheel(m.deltaX, m.deltaY) && scrollable(m);
}

/** A finger moving down (the list's older part coming into view) by more than TOUCH_INTENT. */
export function leavesOnTouch(m: { startY: number; y: number; scrollHeight: number; clientHeight: number }): boolean {
  return scrollsUpOnTouch(m.startY, m.y) && scrollable(m);
}

export function leavesOnKey(m: { key: string; scrollHeight: number; clientHeight: number }): boolean {
  return scrollsUpOnKey(m.key) && scrollable(m);
}

/** A press on the view's own scroll bar: the target is the view itself and the point is past its content width. */
export function isScrollbarPress(m: { targetIsView: boolean }): boolean {
  // a press on the view itself, not on what is in it: overlay scroll bars (macOS, iOS) sit inside clientWidth, so
  // where the press landed horizontally says nothing
  return m.targetIsView;
}

export function leavesOnScrollbarDrag(m: { dragging: boolean; delta: number }): boolean {
  return m.dragging && m.delta < -SCROLLBAR_DEAD_ZONE;
}

/** Whether a scroll event while not following brings following back: the reader scrolls down near the end. (While
 *  following, a scroll event changes nothing: only the intents above leave.) */
export function followsAgain(m: { gap: number; delta: number }): boolean {
  return nearEnd(m.gap) && m.delta > 0;
}

/** The pill while away from the end: "New messages" when something came in since leaving it, else "Jump to bottom". */
export function jumpLabel(newSince: boolean): string {
  return newSince ? t("lib-disclosure.new_messages") : t("lib-disclosure.jump_to_bottom");
}
