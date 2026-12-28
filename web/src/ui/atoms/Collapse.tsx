import { useEffect, useState } from "react";
import { collapseMounted } from "../../lib/disclosure";
import { EASE } from "./easing";

/** One sidebar group's content and chevron take the same direction-specific timing from the web motion tokens. */
export function sidebarFoldMotion(open: boolean) {
  return {
    transitionDuration: open ? "var(--sidebar-fold-open)" : "var(--sidebar-fold-close)",
    transitionTimingFunction: open ? "var(--sidebar-fold-open-ease)" : "var(--sidebar-fold-close-ease)",
  } as const;
}

/** How a fold clips while it moves or is closed: tightly, at its box, and never with `hidden`: that makes it the box its sticky
 *  headings stick to, and they fall onto the rows for as long as it moves. */
const COLLAPSE_CLIP = "overflow-clip [contain:layout_paint]";
/** Open and still: still clipped (no scroll container, so sticky content needs `unclipped`), but its content's focus rings
 *  and shadows may reach `--spacing-ring` past the box. */
const COLLAPSE_CLIP_OPEN = "overflow-clip [overflow-clip-margin:var(--spacing-ring)] [contain:layout_paint]";

// Height-animating disclosure (grid 0fr → 1fr), the expand grammar every Beautiful UI trace uses.
/** Folds its children up and down: the grid's row runs between 0fr and 1fr in CSS (no heights measured in JS), with
 *  a fade. `lazy`: the children mount when it opens and stay while it closes, so they go down with the height instead of
 *  vanishing, then unmount (a long trace costs nothing while folded). Once closed, the content is inert. A chat list holds
 *  the clicked row still while the height runs (views/chat/use-chat-scroll.ts, #1124). The grid itself clips, never the box in its row:
 *  half open, a browser gives the grid half the height and the row half of that, and a gap would open under what is shown. Once open and
 *  still, it lets its content draw focus rings and shadows `--spacing-ring` past it (AGENTS/07 rule 12); while it moves or
 *  is closed it clips tightly, so a folded row never shows a sliver.
 *  `min-w-0`: the grid's implicit column's `auto` minimum is the item's content-based minimum, so one child that cannot
 *  break (a long URL) would widen the whole grid past its column — the Inbox list then scrolls sideways (#3262).
 *  A sidebar fold is lazy unless it says otherwise: a folded group holds no rows, so the sidebar costs what is open,
 *  not every Agent (with 400 Agents its folded groups kept about 8,800 elements, laid out on every page switch). */
export function Collapse({ open, children, className = "", lazy: lazyProp, unclipped = false, sidebarFold = false }: { open: boolean; children: React.ReactNode; className?: string; lazy?: boolean; /** Once open and still, the content isn't clipped: sticky headers inside it stick to the scroller, not to this box. */ unclipped?: boolean; /** Sidebar groups fold by clipping fully visible content, with the shared sidebar timing; lazy by default. */ sidebarFold?: boolean }) {
  const lazy = lazyProp ?? sidebarFold;
  const [closing, setClosing] = useState(false);
  const [moving, setMoving] = useState(false);
  const mounted = collapseMounted(lazy, open, closing);
  // A lazy one's new content is laid out at 0fr first and the row opens a frame later: a long trace's first layout
  // would otherwise land inside the transition, which then starts most of the way open.
  const [laidOut, setLaidOut] = useState(open || !lazy);
  const [was, setWas] = useState(open);
  if (was !== open) {
    // adjusted while rendering: the first frame of the change already has the content (opening) or keeps it (closing)
    setWas(open);
    setMoving(true);
    setClosing(!open);
    if (open && lazy && !closing) setLaidOut(false);
  }
  const settle = () => {
    setMoving(false);
    setClosing(false);
  };
  useEffect(() => {
    if (!moving) return;
    const t = setTimeout(settle, 450); // transitionend may not come (hidden tab, interrupted, no change in height)
    return () => clearTimeout(t);
  }, [moving, open]);
  useEffect(() => {
    if (!open || laidOut) return;
    const f = requestAnimationFrame(() => setLaidOut(true));
    return () => cancelAnimationFrame(f);
  }, [open, laidOut]);
  const shown = open && laidOut;
  const still = shown && !moving;
  const clip = unclipped && still ? "" : still ? COLLAPSE_CLIP_OPEN : COLLAPSE_CLIP;
  return (
    <div
      className={`grid ${clip} ${sidebarFold ? "transition-[grid-template-rows]" : "transition-[grid-template-rows,opacity] duration-(--dur-layout)"} ${className}`}
      style={{
        gridTemplateRows: shown ? "1fr" : "0fr",
        opacity: sidebarFold || shown ? 1 : 0,
        ...(sidebarFold ? sidebarFoldMotion(open) : { transitionTimingFunction: EASE }),
        willChange: moving ? (sidebarFold ? "grid-template-rows" : "opacity") : undefined,
      }}
      onTransitionEnd={(e) => e.target === e.currentTarget && e.propertyName === "grid-template-rows" && settle()}
      // A closing sidebar group leaves keyboard navigation immediately. Long chat traces become inert after the animation.
      inert={(!open && (sidebarFold || !moving)) || undefined}
    >
      <div className="min-h-0 min-w-0">{mounted && children}</div>
    </div>
  );
}
