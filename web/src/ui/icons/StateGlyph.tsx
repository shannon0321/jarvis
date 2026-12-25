// Where a piece of work stands, and an Agent, in one drawing each (AGENTS/design/DESIGN_SYSTEM.md 2.8). A ring is a task, a dot is
// somebody: an ink one an Agent, the orange one the owner. It is the same dot in every state, and where it is says how it goes: by
// itself, on its way round, or in the middle. Every state stands apart by shape alone, still and in one ink.
import { useState, type SVGAttributes } from "react";
import { BUSY_MOTION, inStep } from "../../lib/busy-motion";
import { lineWeight } from "../icons";
import "./icons.css";

/** A task: `next`, nobody is on it yet; `quiet`, begun, and waits; `live`; `needs`, it waits for the owner; `unseen`, finished, and
 *  nobody has looked; `claimed`, said to be done, and nobody has checked; `done`; `refused`, checked, and it did not pass; `undone`,
 *  called off; `failed`; `reminder`.
 *  Somebody without a task: `idle`, there; `away`, out of reach. */
export type GlyphState = "live" | "quiet" | "next" | "needs" | "unseen" | "claimed" | "done" | "refused" | "undone" | "failed" | "reminder" | "idle" | "away";

const RING = { cx: 8, cy: 8, r: 5.75 };
const BROKEN = { ...RING, pathLength: 12, strokeDasharray: "1.05 .95", strokeLinecap: "butt", transform: "rotate(-105.75 8 8)" } as const;
/** A tick and a "!" cut out of what is solid, so that they show the ground whatever it is. */
const SEEN = "M1.5 8a6.5 6.5 0 1 0 13 0a6.5 6.5 0 1 0-13 0zM5.72 7.73l1.37 1.37 3.19-3.81a.875.875 0 0 1 1.34 1.12l-3.8 4.55a.875.875 0 0 1-1.29.06L4.48 8.97a.875.875 0 0 1 1.24-1.24z";
const ALERT = "M6.66 2.24a1.9 1.9 0 0 1 2.68 0l4.42 4.42a1.9 1.9 0 0 1 0 2.68l-4.42 4.42a1.9 1.9 0 0 1-2.68 0L2.24 9.34a1.9 1.9 0 0 1 0-2.68zM7.1 4.85v3.4a.9.9 0 0 0 1.8 0v-3.4a.9.9 0 0 0-1.8 0zM6.95 11a1.05 1.05 0 1 0 2.1 0a1.05 1.05 0 1 0-2.1 0z";

const Dot = ({ x = 8, y = 8, r }: { x?: number; y?: number; r: number }) => <circle cx={x} cy={y} r={r} fill="currentColor" stroke="none" />;

/** `line`: how heavy the line is at this size. */
function draw(state: GlyphState, line: number) {
  switch (state) {
    // on its way round, on a line so thin that the dot is what is seen
    case "live": return <><path d="M13.66 7A5.75 5.75 0 1 1 9 2.34" strokeWidth={.75 * line} opacity=".38" /><Dot x={12.07} y={3.93} r={3} /></>;
    // nobody is on it: what is left hangs at the foot of its ring
    case "quiet": return <><path d="M4.46 12.53A5.75 5.75 0 1 1 11.54 12.53" /><Dot y={13.35} r={1.2 * line} /></>;
    case "next": return <circle {...BROKEN} />;
    case "needs": return <><circle {...RING} className="state-call" opacity=".45" /><Dot r={2.9} /></>;
    case "unseen": return <path d={SEEN} fill="currentColor" stroke="none" fillRule="evenodd" />;
    case "failed": return <path d={ALERT} fill="currentColor" stroke="none" fillRule="evenodd" />;
    case "done": return <><circle {...RING} className="state-close" pathLength={1} opacity=".4" transform="rotate(-90 8 8)" /><path className="state-tick" pathLength={1} d="M5.4 8.3l1.95 1.95 3.4-4" /></>;
    case "claimed": return <><circle {...BROKEN} /><path d="M5.4 8.3l1.95 1.95 3.4-4" /></>;
    case "refused": return <><circle {...RING} opacity=".4" /><path d="M5.75 5.75l4.5 4.5M10.25 5.75l-4.5 4.5" /></>;
    case "undone": return <><circle {...RING} opacity=".4" /><path d="M5.5 8h5" /></>;
    case "reminder": return <><circle {...RING} /><path d="M8 5v3l1.9 1.25" /></>;
    case "idle": return <Dot r={3.25} />;
    case "away": return <circle cx={8} cy={8} r={2.75} />;
  }
}

/** A task of several parts: its ring is filled as far as they are done, and who is on it stands in the middle. */
function drawShare(state: GlyphState, share: number) {
  return <>
    <circle {...RING} opacity={share > 0 ? .3 : .65} />
    {share > 0 && <circle {...RING} className="state-share" pathLength={100} strokeDasharray="100 100" strokeDashoffset={100 - 100 * share} transform="rotate(-90 8 8)" />}
    {state === "needs" ? <g className="state-you"><Dot r={2.5} /></g> : state === "live" && <Dot r={2} />}
  </>;
}

/** Every mark stands, but for the one thing on the screen that `turns`: a conversation's line at work, a loader, or whoever has the baton in a
 *  task's tree. `share`: how much of its parts is done, 0 to 1, for a task that has some. `fresh`: it has come about just now, though it
 *  was not looked at before. `alone`: the one wait in its place, which sways. `plain`: in the colour of the words around it. */
export function StateGlyph({ state, size = 14, share, turns, fresh, alone, plain, label, className, ...rest }: SVGAttributes<SVGSVGElement> & {
  state: GlyphState; size?: number; share?: number; turns?: boolean; fresh?: boolean; alone?: boolean; plain?: boolean; label?: string; [data: `data-${string}`]: string | boolean | undefined;
}) {
  // what comes about while it is looked at is shown coming; what was so already just stands there
  const [was, setWas] = useState({ state, fresh: false });
  if (was.state !== state) setWas({ state, fresh: true });
  const parts = share !== undefined && (state === "live" || state === "quiet" || state === "next" || state === "needs");
  const turning = turns && state === "live" && !parts;
  return (
    <svg {...rest} ref={turning ? inStep : undefined} width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={lineWeight(size)} strokeLinecap="round" strokeLinejoin="round"
      {...label ? { role: "img", "aria-label": label } : { "aria-hidden": true }} data-glyph={state} data-share={parts || undefined} data-plain={plain || undefined}
      data-sways={alone && state === "quiet" || undefined} data-fresh={was.fresh || fresh || undefined} className={["state-glyph", turning && `state-turns ${BUSY_MOTION}`, className].filter(Boolean).join(" ")}>
      {parts ? drawShare(state, share) : draw(state, lineWeight(size))}
    </svg>
  );
}
