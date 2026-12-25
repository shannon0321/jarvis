import type { CSSProperties, ReactNode } from "react";
import { stateColor } from "../lib/format";
import { BUSY_MOTION } from "../lib/busy-motion";
import { Icon } from "./icons";
import { StateGlyph } from "./icons/StateGlyph";
import type { AgentState } from "../lib/types";
import { STATE_LABEL, stateName } from "../lib/state-labels";

/** How a state is drawn (#3559, after Moshi). The shapes differ, so a state never rests on color alone:
 *  - arc: working, a short arc that turns;
 *  - alert: needs you, a glowing dot with a thin ring around it;
 *  - tick: finished, and nobody has looked: a solid disc with its tick cut out, whether it is unread, Just finished (#9751) or, past its
 *    three hours, Finished, not opened (#14447). A green dot would say that somebody is there;
 *  - dot: idle or unknown, a plain dot; seen and awaiting the user's reply (Awaiting Reply, #5096), one in the unread tint;
 *  - ring: offline, a hollow ring;
 *  - wait: working, but only waiting on background commands (#6045): a clock in the faded working color. */
export type MarkShape = "arc" | "alert" | "tick" | "dot" | "ring" | "wait";

const SHAPE: Record<AgentState, MarkShape> = { working: "arc", needs_you: "alert", unread: "tick", idle: "dot", unknown: "dot", offline: "ring" };

/** The shape and the color token a state is drawn with. */
export function markOf(state: AgentState): { shape: MarkShape; color: string } {
  return { shape: SHAPE[state], color: stateColor(state) };
}

/** The one place an agent's state is drawn: sidebar rows, the session header, the terminal tree, the palette, pane
 *  tabs, subagent cards. Sizes, glow and the arc's speed are tokens (styles.css, "status marks"); `sm` is for the
 *  dense rows. Reduced motion slows the arc (the busy-motion class, lib/busy-motion.ts), it does not stop it. */
export function StatusMark({ state, size = "md", label = true, awaiting = false, finished = false, unopened = false, waiting = false }: { state: AgentState; size?: "sm" | "md"; label?: boolean; /** Seen and awaiting the user's reply (lib/agent-groups.ts awaitsReply); only drawn on an idle state. */ awaiting?: boolean; /** Just finished (lib/agent-groups.ts justFinished); only drawn on an idle state. */ finished?: boolean; /** Finished, not opened (lib/agent-groups.ts finishedUnopened): the same mark under its own word; only drawn on an idle state, and Just finished's word wins while it lasts. */ unopened?: boolean; /** Working only because background commands wait (lib/format.ts backgroundWaiting); only drawn on a working state. */ waiting?: boolean }) {
  const reply = awaiting && state === "idle";
  const done = (finished || unopened) && state === "idle" && !reply;
  const doneState = finished ? "just_finished" : "unopened";
  const bg = waiting && (state === "working" || state === "idle");
  const { shape, color } = reply || done ? { shape: done ? "tick" as const : "dot" as const, color: stateColor("unread") } : bg ? { shape: "wait" as const, color: "var(--status-waiting)" } : markOf(state);
  const style = { "--mark-color": color } as CSSProperties;
  const name = reply ? stateName("awaits_reply") : done ? stateName(doneState) : bg ? stateName("bg_waiting") : STATE_LABEL[state];
  const a11y = label ? ({ role: "img", "aria-label": name } as const) : ({ "aria-hidden": true } as const);
  if (shape === "wait") {
    return (
      <span {...a11y} className="status-mark" data-shape={shape} data-state="bg_waiting" data-size={size} style={style}>
        <Icon name="clock" size={size === "sm" ? 11 : 12} className="m-auto block shrink-0" />
      </span>
    );
  }
  if (shape === "arc") {
    // Precision ring loader: a faint full-circle track behind a 30 of 100 arc, round caps, turning once in 0.9 s.
    return (
      <svg {...a11y} className={`status-mark ${BUSY_MOTION}`} data-shape={shape} data-state={state} data-size={size} style={style} viewBox="0 0 18 18" shapeRendering="geometricPrecision">
        <circle cx="9" cy="9" r="7" fill="none" stroke="currentColor" strokeOpacity="0.2" strokeWidth="2.2" />
        <circle cx="9" cy="9" r="7" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" pathLength={100} strokeDasharray="30 70" />
      </svg>
    );
  }
  const shown = reply ? "awaits_reply" : done ? doneState : state;
  if (shape === "tick") return <StateGlyph state="unseen" label={label ? name : undefined} className="status-mark" data-shape={shape} data-state={shown} data-size={size} style={style} />;
  return <span {...a11y} className="status-mark" data-shape={shape} data-state={shown} data-size={size} style={style} />;
}

/** An Agent that ended abnormally with all alert gates met (lib/session-list-state.ts sessionAlertState === "alert"):
 *  a red dot, never faded like a stopped one's ring nor hidden like a seen one's, worded by whether its task is done. */
export function EndedMark({ size = "md", taskDone = false }: { size?: "sm" | "md"; taskDone?: boolean }) {
  const name = stateName(taskDone ? "ended_unexpectedly_done" : "ended_unexpectedly");
  return <span role="img" aria-label={name} title={name} className="status-mark" data-shape="dot" data-state="ended_unexpectedly" data-size={size} style={{ "--mark-color": "var(--red)" } as CSSProperties} />;
}

/** A computer or a service that is out of reach: an empty ring. */
export const Away = () => <StateGlyph state="away" size={12} data-away />;
/** One that is there: the dot, in green. */
export const Here = () => <StateGlyph state="idle" size={12} className="text-green" data-here />;
/** Whether it is there, in a word on its tint, with its mark. */
export const Presence = ({ there, children }: { there: boolean; children: ReactNode }) => (
  <span className={`inline-flex h-5 shrink-0 items-center gap-1 rounded-full px-1.5 text-submeta font-medium whitespace-nowrap ${there ? "bg-green-tint text-green" : "bg-field text-ink-3"}`}>
    <StateGlyph state={there ? "idle" : "away"} size={11} plain />{children}
  </span>
);
