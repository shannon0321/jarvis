// Opening a node's menu from a row: a right click opens it at the pointer, the menu key and Shift+F10 on the row itself
// (a browser that sends no contextmenu event for them is covered by the key handler), and so does a finger that rests on it
// (iOS Safari sends none for that either). Opening twice is harmless.
import { isContextKey, menuAtFromContext, type MenuAt } from "./menu-model";

/** How long a finger rests on a row until its menu opens, and how far it may stray meanwhile. */
const HOLD_MS = 450, STRAY_PX = 8;
/** What the browser still sends for the hold that opened the menu belongs to it: its own long press, the click on lifting. */
const SAME_HOLD_MS = 1000;

// one finger rests at a time
let resting: { timer: ReturnType<typeof setTimeout>; x: number; y: number } | undefined;
let openedAt = -Infinity;
const lift = () => {
  clearTimeout(resting?.timer);
  resting = undefined;
};
const justOpened = () => performance.now() - openedAt < SAME_HOLD_MS;

/** The handlers a row (or its header) gets. `open` is given where the menu goes and the element it is for. */
export function contextMenuProps(open: (at: MenuAt, el: HTMLElement) => void) {
  return {
    onContextMenu: (e: React.MouseEvent<HTMLElement>) => {
      e.preventDefault();
      lift();
      if (!justOpened()) open(menuAtFromContext(e), e.currentTarget);
    },
    onKeyDown: (e: React.KeyboardEvent<HTMLElement>) => {
      if (!isContextKey(e)) return;
      e.preventDefault();
      open({ anchor: e.currentTarget }, e.currentTarget);
    },
    onPointerDown: (e: React.PointerEvent<HTMLElement>) => {
      lift();
      if (e.pointerType !== "touch" || !e.isPrimary) return;
      const el = e.currentTarget;
      resting = { x: e.clientX, y: e.clientY, timer: setTimeout(() => {
        lift();
        openedAt = performance.now();
        open({ anchor: el }, el);
      }, HOLD_MS) };
    },
    onPointerMove: (e: React.PointerEvent<HTMLElement>) => {
      if (resting && Math.hypot(e.clientX - resting.x, e.clientY - resting.y) > STRAY_PX) lift();
    },
    onPointerUp: lift,
    // the list scrolls under the finger
    onPointerCancel: lift,
    onTouchEnd: (e: React.TouchEvent<HTMLElement>) => {
      if (justOpened()) e.preventDefault();
    },
  };
}
