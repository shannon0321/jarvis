// The dock's tip: one pill for the whole dock. It waits a moment before it comes, then slides to each icon the pointer
// passes in place of closing and opening again. What it says is read as it is drawn, so an Agent's line in it goes on.
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { cx } from "../ui/atoms";
import "./dock.css";

/** The name, what is true of it now, and its keys. */
export interface TipWords { title: string; line?: string; keys?: string }
interface Tip { of: string; y: number; on: boolean; slides: boolean }

const WAITS_MS = 120;
/** From one icon to the next the pointer crosses a gap: the tip outlasts that. */
const LINGERS_MS = 80;

export function useDockTip() {
  const [tip, setTip] = useState<Tip>();
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const after = (ms: number, next: (was: Tip | undefined) => Tip | undefined) => {
    clearTimeout(timer.current);
    if (ms) timer.current = setTimeout(() => setTip(next), ms);
    else setTip(next);
  };
  const show = (of: string, el: HTMLElement) => {
    const { top, height } = el.getBoundingClientRect();
    after(tip?.on ? 0 : WAITS_MS, (was) => ({ of, y: top + height / 2, on: true, slides: Boolean(was?.on) }));
  };
  const hide = (ms: number) => after(ms, (was) => was && { ...was, on: false });
  /** The handlers of the icon `of`; pressed, it has been read. */
  const by = (of: string) => ({
    onPointerEnter: (e: React.PointerEvent<HTMLElement>) => { if (e.pointerType !== "touch") show(of, e.currentTarget); },
    onPointerLeave: () => hide(LINGERS_MS),
    onFocus: (e: React.FocusEvent<HTMLElement>) => { if (e.target.matches(":focus-visible")) show(of, e.currentTarget); },
    onBlur: () => hide(LINGERS_MS),
    onClickCapture: () => hide(0),
  });
  return { tip, by };
}

/** Its icons say the same to a screen reader, so the pill is for the eyes alone. */
export function DockTip({ tip, words }: { tip?: Tip; words?: TipWords }) {
  if (!tip || !words) return null;
  return createPortal(
    <div aria-hidden data-dock-tip={tip.of} data-on={tip.on || undefined} className={cx("dock-tip", tip.slides && "dock-tip-slides")} style={{ transform: `translate(64px, calc(${tip.y}px - 50%))` }}>
      <span className="dock-tip-title">{words.title}</span>{words.keys && <kbd>{words.keys}</kbd>}
      {words.line && <small>{words.line}</small>}
    </div>, document.body);
}
