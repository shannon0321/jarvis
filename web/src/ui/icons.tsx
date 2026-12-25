// The app's icons: one component over one set of drawings (icons/drawings.ts), in the ink of the words beside them.
import type { CSSProperties } from "react";
import { BUSY_MOTION } from "../lib/busy-motion";
import { DRAWINGS, type Drawing } from "./icons/drawings";
import "./icons/icons.css";

export type IconName = keyof typeof DRAWINGS;
/** Capability checks must not confuse an empty SVG with a supported native icon. */
export const supportsIcon = (name: string): boolean => Object.hasOwn(DRAWINGS, name);

const several = (d: string | readonly string[] = []) => typeof d === "string" ? [d] : d;

/** The line is as heavy as the type beside it: 1.5 px at 16 px, a little less below, where type is lighter too. In units of the grid. */
export const lineWeight = (size: number) => Math.round((size < 16 ? 0.7 + size / 20 : 1.25 + size / 64) * 1600 / size) / 100;

/** `live`: the work it stands for goes on, and the part of it that does the work moves (icons.css). `open`: what a folder holds is shown. */
export function Icon({ name, size = 15, live, open, className, style }: { name: IconName; size?: number; live?: boolean; open?: boolean; className?: string; style?: CSSProperties }) {
  const drawing: string | Drawing = DRAWINGS[name];
  const { line, dot, part, ghost, move, origin }: Drawing = typeof drawing === "string" ? { line: drawing } : drawing;
  const moves = live && move;
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={lineWeight(size)} strokeLinecap="round" strokeLinejoin="round"
      aria-hidden="true" data-icon={name} data-move={moves || undefined} data-folder={open === undefined ? undefined : open ? "open" : "shut"} className={moves ? `${BUSY_MOTION} ${className ?? ""}` : className} style={style}>
      {line && <path className={moves ? "i-line" : undefined} d={line} />}
      {several(dot).map((d) => <path key={d} className="i-dot" d={d} fill="currentColor" stroke="none" />)}
      {several(part).map((d) => <path key={d} className="i-part" style={moves && origin ? { transformOrigin: origin } : undefined} d={d} />)}
      {(moves || open !== undefined) && ghost && <path className="i-ghost" d={ghost} />}
    </svg>
  );
}

/** A place of the app, in the sidebar, the dock and a page's head: 18 px, and its tone fills in under the pointer and stays
 *  while it is the place that is open (styles.css `.nav-icon`). */
export const NavIcon = ({ name, size = 18, className = "" }: { name: IconName; size?: number; className?: string }) => <Icon name={name} size={size} className={`nav-icon ${className}`} />;
