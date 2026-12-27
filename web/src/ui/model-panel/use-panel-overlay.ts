import { useEffect, useLayoutEffect, useReducer, useRef, useState, type CSSProperties } from "react";
import { afterBack, useLightLayer } from "../../lib/back-close";
import { keyboardFrame } from "../../lib/viewport";
import { NARROW_QUERY, returnFocus, SHEET_QUERY, useMedia } from "../overlay";

/** The list height with ample room and the cap on the full panel. */
const BODY = 428;
const BODY_MIN = 160;
const PANEL_MAX = 560;
const GAP = 6;
const EDGE = 8;
const COLUMNS_QUERY = "(min-width: 768px)";
const COLUMNS_BODY = 352;
/** Narrower than this it spans the screen, the same edge on each side: under its pill it stood off to one side, with a
 *  sliver of the chat beside it and its models' words cut short. */
const FULL_QUERY = "(max-width: 479px)";

interface Geometry {
  left: number;
  top: number;
  body: number;
  /** The first placement's clip from the pill's shape (the opening animation); set once. */
  from?: string;
  shift?: number;
}

export function usePanelOverlay(
  anchor: HTMLElement,
  onClose: () => void,
  held: boolean | undefined,
  flyAnchor: HTMLElement | undefined,
  closeFly: () => void,
) {
  const panel = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const columns = useMedia(COLUMNS_QUERY);
  const phone = useMedia(SHEET_QUERY);
  const full = useMedia(FULL_QUERY);
  const narrow = useMedia(NARROW_QUERY);

  const [geo, setGeo] = useState<Geometry | null>(null);
  const [width, setWidth] = useState(0);
  // placed again after every render; this asks for one when only the window moved
  const [, replace] = useReducer((n: number) => n + 1, 0);
  useLayoutEffect(() => {
    const el = panel.current;
    const b = body.current;
    if (!el || !b) return;
    // as wide as it has been: a search or another view never makes it narrower while it is open
    if (el.offsetWidth > width) setWidth(el.offsetWidth);
    const a = anchor.getBoundingClientRect();
    const frame = narrow ? keyboardFrame(innerHeight, window.visualViewport) : undefined;
    const lo = (frame?.top ?? 0) + EDGE;
    const hi = frame ? frame.top + frame.height - EDGE : innerHeight - EDGE;
    const chrome = el.offsetHeight - b.offsetHeight;
    const natural = chrome + (columns ? COLUMNS_BODY : BODY);
    const cap = Math.min(PANEL_MAX, innerHeight - 120);
    const above = a.top - GAP - lo;
    const below = hi - (a.bottom + GAP);
    const up = above >= Math.min(natural, cap) || above >= below;
    const room = up ? above : below;
    const bodyH = Math.max(BODY_MIN, Math.min(natural, Math.max(cap, BODY_MIN + chrome), room) - chrome);
    const h = chrome + bodyH;
    const w = Math.max(el.offsetWidth, width);
    const left = full ? EDGE : Math.max(EDGE, Math.min(a.right - w, innerWidth - w - EDGE));
    let top = up ? a.top - GAP - h : a.bottom + GAP;
    top = Math.max(lo, Math.min(top, hi - h));
    setGeo((was) => {
      if (was && was.left === left && was.top === top && was.body === bodyH) return was;
      if (was) return { ...was, left, top, body: bodyH };
      // the first placement: the opening grows out of the pill (its shape at the panel's edge nearest to it)
      const shift = up ? a.bottom - (top + h) : a.top - top;
      const inset = (v: number, max: number) => Math.max(0, Math.min(max, Math.round(v)));
      const it = inset(a.top - (top + shift), h);
      const ib = inset(top + shift + h - a.bottom, h - it);
      const il = inset(a.left - left, w);
      const ir = inset(left + w - a.right, w - il);
      return {
        left,
        top,
        body: bodyH,
        shift,
        from: `inset(${it}px ${ir}px ${ib}px ${il}px round ${Math.round(a.height / 2)}px)`,
      };
    });
  });

  // A disclosure in the header changes the panel height without rendering the panel itself.
  useLayoutEffect(() => {
    const el = panel.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => replace());
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // the keyboard sliding in on a phone, a window that changes height: placed again; one that changes width: closed
  useEffect(() => {
    let w = innerWidth;
    const resize = () => {
      if (innerWidth !== w) {
        w = innerWidth;
        onClose();
      } else replace();
    };
    const vv = window.visualViewport;
    const again = () => replace();
    addEventListener("resize", resize);
    vv?.addEventListener("resize", again);
    vv?.addEventListener("scroll", again);
    return () => {
      removeEventListener("resize", resize);
      vv?.removeEventListener("resize", again);
      vv?.removeEventListener("scroll", again);
    };
  }, [onClose]);

  const latest = useRef({ flyAnchor, closeFly, onClose, held });
  latest.current = { flyAnchor, closeFly, onClose, held };
  // On a narrow screen Back closes it, its flyout with it, and stays where it opened; on a phone a model's setup has taken the
  // list's place, and goes back to that first
  const [entry, setEntry] = useState(0);
  useLightLayer(true, () => {
    if (!phone || !latest.current.flyAnchor) return onClose();
    closeFly();
    setEntry((n) => n + 1);
  }, narrow, entry);
  // Going elsewhere from it (Configure models, a provider's How to fix) waits for its entry to come off first: the caller
  // may also close a sheet under it and navigate, which would otherwise leave the sheet's entry under the new page.
  const leave = (go: () => void) => {
    onClose();
    if (narrow) afterBack(go);
    else go();
  };
  useEffect(() => {
    const inside = (n: Node | null) => Boolean(n && (panel.current?.contains(n) || anchor.contains(n) || (n instanceof Element && n.closest("[data-model-flyout]"))));
    const down = (e: PointerEvent) => {
      if (!latest.current.held && !inside(e.target instanceof Node ? e.target : null)) latest.current.onClose();
    };
    const focus = (e: FocusEvent) => {
      if (!latest.current.held && !inside(e.target instanceof Node ? e.target : null)) latest.current.onClose();
    };
    const key = (e: globalThis.KeyboardEvent) => {
      if (latest.current.held || e.key !== "Escape" || e.isComposing || e.keyCode === 229) return;
      e.preventDefault();
      e.stopPropagation();
      const { flyAnchor: open, closeFly: closeCustomization, onClose: close } = latest.current;
      if (open) {
        closeCustomization();
        if (open.isConnected) open.focus({ preventScroll: true });
        return;
      }
      close();
      if (panel.current) returnFocus(panel.current, anchor);
    };
    addEventListener("pointerdown", down, true);
    document.addEventListener("focusin", focus);
    addEventListener("keydown", key, true);
    return () => {
      removeEventListener("pointerdown", down, true);
      document.removeEventListener("focusin", focus);
      removeEventListener("keydown", key, true);
    };
  }, [anchor]);
  const room = phone ? "calc(100vw - 16px)" : "calc(100vw - 48px)";
  const style: CSSProperties & Record<string, string | number | undefined> = {
    left: geo?.left ?? 0,
    top: geo?.top ?? 0,
    // three columns: wide enough for long launcher + model names without clipping; one column: as wide as it has been, or
    // on a narrow phone the whole width
    ...(columns ? { width: `min(860px, ${room})` } : full ? { width: room } : { minWidth: width ? `max(300px, min(${width}px, ${room}))` : undefined, maxWidth: `min(520px, ${room})` }),
    visibility: geo && !(phone && flyAnchor) ? undefined : "hidden",
    "--model-panel-from": geo?.from,
    "--model-panel-shift": geo?.shift === undefined ? undefined : `${geo.shift}px`,
    animation: geo ? "model-panel-morph var(--model-panel-morph) var(--model-panel-ease) backwards" : undefined,
  };

  return { panel, body, columns, phone, leave, style, placed: Boolean(geo), bodyHeight: geo?.body ?? BODY };
}
