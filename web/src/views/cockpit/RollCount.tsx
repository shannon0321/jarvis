import { useLayoutEffect, useRef } from "react";
import { play, ROLL_MS, useRoll } from "./motion";

/** A count that rolls to its new value once, in tabular figures. `delay`: wait before rolling (e.g. shut branch head at 220 ms). */
export function RollCount({ value, delay = 0, className }: { value: number; delay?: number; className?: string }) {
  const from = useRoll(value, delay);
  const old = useRef<HTMLSpanElement>(null);
  const now = useRef<HTMLSpanElement>(null);
  const up = from === undefined || value >= from ? 1 : -1;
  useLayoutEffect(() => {
    if (from === undefined) return;
    play(old.current, [{ transform: "none", opacity: 1 }, { transform: `translateY(${-90 * up}%)`, opacity: 0 }], { duration: ROLL_MS, delay, fill: "both" });
    play(now.current, [{ transform: `translateY(${90 * up}%)`, opacity: 0 }, { transform: "none", opacity: 1 }], { duration: ROLL_MS, delay, fill: "backwards" });
  }, [from, up, value, delay]);
  return (
    <span className={`inline-grid overflow-hidden align-bottom tabular-nums ${className ?? ""}`}>
      {from !== undefined && <span ref={old} aria-hidden className="[grid-area:1/1] text-right">{from}</span>}
      <span ref={now} className="[grid-area:1/1] text-right">{value}</span>
    </span>
  );
}
