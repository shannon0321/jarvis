// A row's context menu opens at a right click or on the row for the menu key, Shift+F10 and a resting finger.
import { isContextKey, menuAtFromContext, type MenuAt } from "./menu-model";

const STRAY_PX = 8;
// The browser can still send its own long press and a click on lifting.
const openedAt = new WeakMap<HTMLElement, number>();
const justOpened = (el: HTMLElement) => performance.now() - (openedAt.get(el) ?? -Infinity) < 1000;

/** A second finger or a scroll that moves the pressed row cancels the hold. */
export function holdProps(onHold: (el: HTMLElement, fingerY: number) => void, ms = 450) {
  return {
    onPointerDown: (e: React.PointerEvent<HTMLElement>) => {
      if (e.pointerType !== "touch" || !e.isPrimary) return;
      const { currentTarget: el, clientX: x, clientY: y } = e;
      openedAt.delete(el);
      const rect = el.getBoundingClientRect();
      el.style.setProperty("--press-x", `${x - rect.left}px`);
      el.style.setProperty("--press-y", `${y - rect.top}px`);
      el.dataset.pressed = "";
      const press = new AbortController();
      const listen = { capture: true, signal: press.signal };
      const lift = () => {
        clearTimeout(timer);
        press.abort();
        delete el.dataset.pressed;
      };
      const timer = setTimeout(() => {
        lift();
        if (!el.isConnected) return;
        openedAt.set(el, performance.now());
        onHold(el, y);
      }, ms);
      window.addEventListener("pointermove", (move) => {
        if (Math.hypot(move.clientX - x, move.clientY - y) > STRAY_PX) lift();
      }, listen);
      window.addEventListener("scroll", (e) => {
        if (e.target instanceof Node && e.target.contains(el)) lift();
      }, listen);
      for (const type of ["pointerdown", "pointerup", "pointercancel", "contextmenu"]) window.addEventListener(type, lift, listen);
    },
    onTouchEnd: (e: React.TouchEvent<HTMLElement>) => {
      if (justOpened(e.currentTarget)) e.preventDefault();
    },
    onContextMenu: (e: React.MouseEvent<HTMLElement>) => {
      if (justOpened(e.currentTarget)) e.preventDefault();
    },
  };
}

/** The handlers a row (or its header) gets. `open` is given where the menu goes and the element it is for. */
export function contextMenuProps(open: (at: MenuAt, el: HTMLElement) => void) {
  return {
    ...holdProps((el) => open({ anchor: el }, el)),
    onContextMenu: (e: React.MouseEvent<HTMLElement>) => {
      e.preventDefault();
      if (!justOpened(e.currentTarget)) open(menuAtFromContext(e), e.currentTarget);
    },
    onKeyDown: (e: React.KeyboardEvent<HTMLElement>) => {
      if (!isContextKey(e)) return;
      e.preventDefault();
      open({ anchor: e.currentTarget }, e.currentTarget);
    },
  };
}
