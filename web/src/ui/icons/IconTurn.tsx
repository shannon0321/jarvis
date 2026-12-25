// An icon that becomes another one when what it stands for changes: the same lines travel from the one drawing to the other, so that a
// press is finished by the icon it was made on (turn.css has the way there; AGENTS/design/DESIGN_SYSTEM.md 2.8).
import { useState } from "react";
import { BUSY_MOTION } from "../../lib/busy-motion";
import { cx } from "../atoms/cx";
import { Icon, lineWeight } from "../icons";
import "./turn.css";

const TURNS = {
  /** One line: against the clock round the front sheet, off its upper corner in a wider bow, and into the tick. */
  "copy-check": <>
    <path className="back" d="M2.95 10.4A1.75 1.75 0 0 1 2 8.85V4.25A2.25 2.25 0 0 1 4.25 2h4.6c.68 0 1.27.39 1.56.95" />
    <path className="line" d="M7.75 5.5a2.25 2.25 0 0 0-2.25 2.25v4a2.25 2.25 0 0 0 2.25 2.25h4a2.25 2.25 0 0 0 2.25-2.25v-4a2.25 2.25 0 0 0-2.25-2.25h-4C4.75 5.5 1.5 7 3 8.5l3.5 3.5 6.5-7.5" />
  </>,
  /** The arrow tips over, its head is two sides of the square, and the shaft goes in. */
  "send-stop": <g>
    <path className="fill" d="M8 2.75l4.5 4.5L8 11.75l-4.5-4.5z" fill="currentColor" stroke="none" />
    <path className="shaft" d="M8 13.25V2.75" />
    <path className="rest" d="M12.5 7.25L8 11.75l-4.5-4.5" />
    <path d="M3.5 7.25L8 2.75l4.5 4.5" />
  </g>,
  /** Fold all, and open all: the two arrows go through each other, and point apart. */
  "fold-unfold": <><path className="down" d="M4.5 2.5L8 6l3.5-3.5" /><path className="up" d="M4.5 13.5L8 10l3.5 3.5" /></>,
};

/** `turn`: the two drawings, the one at rest first; `on`: it is the second. */
export function IconTurn({ turn, on, size = 15, className }: { turn: keyof typeof TURNS; on?: boolean; size?: number; className?: string }) {
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={lineWeight(size)} strokeLinecap="round" strokeLinejoin="round"
      aria-hidden="true" data-turn={turn} data-on={on || undefined} className={className}>
      {TURNS[turn]}
    </svg>
  );
}

/** The mark on a button that copies: a tick for a moment, once it has (lib/clipboard.ts turns it). */
export const CopyMark = ({ size, className }: { size?: number; className?: string }) => <IconTurn turn="copy-check" size={size} className={className} />;

/** The arrow of a button that loads something again: one round for a press, and on while it is `busy`. It stops at the top. */
export function RefreshMark({ busy, size }: { busy?: boolean; size?: number }) {
  const [turns, setTurns] = useState(false);
  if (busy && !turns) setTurns(true);
  return <span className={cx("i-refresh inline-flex shrink-0", turns && `i-round ${BUSY_MOTION}`)} onAnimationIteration={() => { if (!busy) setTurns(false); }}><Icon name="retry" size={size} /></span>;
}

/** The arrow of what opens in place. It points to what is shut and down once it is open; with `from="down"`, after its words, it points
 *  down to open and up to close. It turns with what it opens, at that pace (Collapse). No `open` where the row's own attribute turns it
 *  (`group-aria-expanded:[--turn:180deg]`). */
export const Chevron = ({ open, from = "right", size = 12, className }: { open?: boolean; from?: "right" | "down"; size?: number; className?: string }) => (
  <Icon name={from === "right" ? "chevronRight" : "chevron"} size={size} className={cx("i-chevron shrink-0", open && (from === "right" ? "[--turn:90deg]" : "[--turn:180deg]"), className)} />
);
