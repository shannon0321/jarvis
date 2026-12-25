import { useLayoutEffect, useRef } from "react";
import { play, ROLL_MS, useRoll } from "./motion";

/** A count that rolls to its new value once, in tabular figures. */
export function RollCount({ value, className }: { value: number; className?: string }) {
  const from = useRoll(value);
  const old = useRef<HTMLSpanElement>(null);
  const now = useRef<HTMLSpanElement>(null);
  const up = from === undefined || value >= from ? 1 : -1;
  useLayoutEffect(() => {
    if (from === undefined) return;
    play(old.current, [{ transform: "none", opacity: 1 }, { transform: `translateY(${-90 * up}%)`, opacity: 0 }], { duration: ROLL_MS, fill: "forwards" });
    play(now.current, [{ transform: `translateY(${90 * up}%)`, opacity: 0 }, { transform: "none", opacity: 1 }], { duration: ROLL_MS });
  }, [from, up, value]);
  return (
    <span className={`inline-grid overflow-hidden align-bottom tabular-nums ${className ?? ""}`}>
      {from !== undefined && <span ref={old} aria-hidden className="[grid-area:1/1] text-right">{from}</span>}
      <span ref={now} className="[grid-area:1/1] text-right">{value}</span>
    </span>
  );
}
