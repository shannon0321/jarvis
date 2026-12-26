import { Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ComponentType } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n";
import { exitsPlay } from "../../lib/busy-motion";
import { dropToast, getToasts, pauseToasts, removeToast, subscribeToasts, TOAST_EXIT_MS } from "../../lib/toast";
import { keyboardFrame } from "../../lib/viewport";
import { cx } from "./cx";
import { EASE } from "./easing";
import { Icon } from "../icons";
import { EXIT_MS } from "./overlay-exit";
import type { ToastLiftProps } from "../toast-lift";

const TOAST_OUT: Keyframe[] = [{ opacity: 1, transform: "none" }, { opacity: 0, transform: "translateY(8px) scale(0.985)" }];

const keyboardUp = () => keyboardFrame(window.innerHeight, window.visualViewport) !== undefined;

/** The toasts. `lift` places them over the message box (ui/toast-lift.tsx), from a chunk of its own the app hands in;
 *  until it is in, they sit at the bottom of the page, then move. */
export function Toasts({ lift: Lift }: { lift?: ComponentType<ToastLiftProps> }) {
  const box = useRef<HTMLDivElement>(null);
  const rows = useRef(new Map<number, HTMLDivElement>());
  // where each row was on screen just before the list changed, and the glides and exits that are running
  const before = useRef(new Map<number, number>());
  const glides = useRef(new Map<number, Animation>());
  const exiting = useRef(new Set<number>());
  const [hovered, setHovered] = useState<number | null>(null);
  const [focused, setFocused] = useState<number | null>(null);
  const subscribe = useCallback((notify: () => void) =>
    subscribeToasts(() => {
      // measured before React moves anything: the F of FLIP
      before.current.clear();
      if (exitsPlay()) for (const [id, el] of rows.current) before.current.set(id, el.getBoundingClientRect().top);
      notify();
    }), []);
  const toasts = useSyncExternalStore(subscribe, getToasts);
  const lifting = toasts.length > 0 && Lift !== undefined;
  useLayoutEffect(() => {
    // a row the list change moved slides from where it was to its new place, by transform only
    for (const item of toasts) {
      const el = rows.current.get(item.id);
      const first = before.current.get(item.id);
      if (!el || first === undefined || item.leaving) continue;
      glides.current.get(item.id)?.cancel();
      const dy = first - el.getBoundingClientRect().top;
      if (Math.abs(dy) < 0.5) continue;
      const glide = el.animate([{ transform: `translateY(${dy}px)` }, { transform: "none" }], { duration: EXIT_MS.glide, easing: EASE });
      glides.current.set(item.id, glide);
    }
    before.current.clear();
    // one that is leaving plays its exit once, then goes
    for (const item of toasts) {
      const el = rows.current.get(item.id);
      if (!item.leaving || !el || exiting.current.has(item.id)) continue;
      exiting.current.add(item.id);
      glides.current.get(item.id)?.cancel();
      el.animate(TOAST_OUT, { duration: TOAST_EXIT_MS, easing: EASE, fill: "forwards" }).finished.then(() => removeToast(item.id), () => {});
    }
    for (const id of [...glides.current.keys(), ...exiting.current]) {
      if (toasts.some((t) => t.id === id)) continue;
      glides.current.delete(id);
      exiting.current.delete(id);
    }
  });
  // held while the pointer or the focus is on a toast that is still there (one that went takes its hold with it)
  const live = (id: number | null) => id !== null && toasts.some((t) => t.id === id && !t.leaving);
  const paused = live(hovered) || live(focused);
  useEffect(() => pauseToasts(paused), [paused]);
  useEffect(() => () => pauseToasts(false), []);
  return createPortal(
    // `lift` places it in the visible frame (above a phone's keyboard), over what sits at the frame's bottom
    <div ref={box} aria-live="polite" className="pointer-events-none fixed inset-x-0 bottom-5 z-[70] flex flex-col items-center gap-2 px-4">
      {toasts.map((item) => item.unseen ? <span key={item.id} className="sr-only">{item.text}</span> : (
        <div
          key={item.id}
          ref={(el) => {
            if (el) rows.current.set(item.id, el);
            else rows.current.delete(item.id);
          }}
          data-closing={item.leaving || undefined}
          data-toast-tone={item.tone}
          inert={item.leaving || undefined}
          // a mouse only: a tap's compatibility mouseenter gets no mouseleave, and would hold the toast for good
          onPointerEnter={(e) => e.pointerType === "mouse" && setHovered(item.id)}
          onPointerLeave={(e) => e.pointerType === "mouse" && setHovered((h) => (h === item.id ? null : h))}
          onFocus={() => setFocused(item.id)}
          onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setFocused((f) => (f === item.id ? null : f))}
          className="pointer-events-auto flex max-w-md items-center gap-2.5 rounded-card border border-tooltip-border/80 bg-tooltip-bg px-3.5 py-2.5 text-meta leading-snug text-tooltip-fg shadow-overlay"
          style={{ animation: `slide-up var(--dur-state) ${EASE} both` }}
        >
          {item.tone === "error" && <Icon name="warning" size={13} className="shrink-0 text-red" />}
          {item.tone === "ok" && <Icon name="check" size={13} className="shrink-0 text-green" />}
          <span className="min-w-0">{item.text}</span>
          {/* On a touch screen the button's target (touch-hit) reaches at least 8 px past its word on either side and
              44 px high, and the close button moves over so their targets meet there instead of the close button's
              covering the gap: a tap just past the word still runs it. */}
          {item.action && (
            <button type="button" className="touch-hit ml-1 shrink-0 whitespace-nowrap font-semibold text-accent hover:underline [@media(pointer:coarse)]:before:inset-x-[min(--spacing(-2),calc(50%-22px))]"
              onClick={() => { item.action?.run(); dropToast(item.id); }}>
              {item.action.label}
            </button>
          )}
          <button
            type="button"
            aria-label={t("ui-atoms.close")}
            title={t("ui-atoms.close")}
            onClick={() => dropToast(item.id)}
            className={cx("touch-hit -mr-1.5 ml-0.5 flex size-5 shrink-0 items-center justify-center rounded-chip text-tooltip-muted transition-[background-color,color,scale] duration-150 ease-out-strong hover:bg-tooltip-border hover:text-tooltip-fg motion-safe:active:scale-90", item.action && "[@media(pointer:coarse)]:ml-3")}
          >
            <Icon name="x" size={12} />
          </button>
        </div>
      ))}
      {/* after the rows: their refs are set before it measures them */}
      {lifting && Lift && (
        <Suspense fallback={null}>
          <Lift box={box} rows={rows} keyboardUp={keyboardUp} />
        </Suspense>
      )}
    </div>,
    document.body,
  );
}
