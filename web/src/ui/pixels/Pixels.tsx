// A drawing in whole pixels (drawing.ts), as large as it fits into its room and never between two sizes: each of its pixels covers the
// same whole number of the screen's, so no edge is ever soft, at any zoom and on any screen.
import { cx } from "../atoms";
import { paths, wholePixels, type Drawing } from "./drawing";
import { usePixelRatio } from "./use-pixel-ratio";

const drawn = new WeakMap<Drawing, ReturnType<typeof paths>>();
function pathsOf(drawing: Drawing) {
  let made = drawn.get(drawing);
  if (!made) drawn.set(drawing, (made = paths(drawing)));
  return made;
}

/** What fills an <svg> of the drawing: a colour's letter is the custom property `--px-<letter>` of the figure's stylesheet. */
export const PixelPaths = ({ drawing }: { drawing: Drawing }) => <>{pathsOf(drawing).map(([colour, d]) => <path key={colour} d={d} fill={`var(--px-${colour})`} />)}</>;

/** The square a drawing stands in, in CSS pixels. */
export interface Room {
  room: number;
  /** On its lower edge, not in its middle. */
  foot?: boolean;
  /** At most this much of it, 1 unless said. */
  share?: number;
}

/** How large a drawing of `side` pixels is shown in its room, and the margin that is left, in whole pixels of the screen too. */
export function usePlace(side: number, { room, foot, share = 1 }: Room): { shown: number; margin: string } {
  const ratio = usePixelRatio();
  const shown = (wholePixels(room * share, side, ratio) * side) / ratio;
  const rest = room - shown, before = Math.floor((rest * ratio) / 2) / ratio;
  return { shown, margin: `${foot ? rest : before}px ${rest - before}px ${foot ? 0 : rest - before}px ${before}px` };
}

export function Pixels({ drawing, className, ...room }: { drawing: Drawing; className?: string } & Room) {
  const side = drawing.length;
  const { shown, margin } = usePlace(side, room);
  return (
    <svg aria-hidden viewBox={`0 0 ${side} ${side}`} width={shown} height={shown} shapeRendering="crispEdges" className={cx("block shrink-0 overflow-visible", className)} style={{ margin }}>
      <PixelPaths drawing={drawing} />
    </svg>
  );
}
