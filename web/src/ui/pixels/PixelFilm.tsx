// Drawings shown one after the other, like the pictures of a film. They stand side by side on one strip that jumps behind a window from
// picture to picture: a transform in steps, which the compositor runs while the page does nothing. No picture is ever between two places.
import { useLayoutEffect, useMemo, useRef } from "react";
import { REDUCE_MOTION_QUERY } from "../../lib/busy-motion";
import { useMedia } from "../../lib/viewport";
import { strip, type Drawing } from "./drawing";
import { PixelPaths, usePlace, type Room } from "./Pixels";

export interface Film {
  /** The first one stands while nothing plays. */
  pictures: readonly Drawing[];
  /** From when on which picture is shown, in ms of the round; the last one stays to its end. */
  cuts: readonly (readonly [at: number, picture: number])[];
  /** How long it lasts, in ms. */
  round: number;
  /** Over and over, or once. */
  loop: boolean;
}

/** `inStep`: a loop goes by the page's clock, with every other mark of work, instead of beginning when it is shown. */
export function PixelFilm({ film, playing, inStep, ...room }: { film: Film; playing: boolean; inStep?: boolean } & Room) {
  const { pictures, cuts, round, loop } = film;
  const side = pictures[0].length;
  const { shown, margin } = usePlace(side, room);
  const pixel = shown / side, step = shown + pixel;
  const all = useMemo(() => strip(pictures), [pictures]);
  const reduce = useMedia(REDUCE_MOTION_QUERY);
  const ref = useRef<SVGSVGElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !playing || reduce || pictures.length < 2 || typeof el.animate !== "function") return;
    const at = (offset: number, picture: number): Keyframe => ({ offset, transform: `translateX(${-picture * step}px)`, easing: "step-end" });
    const animation = el.animate([...cuts.map(([ms, picture]) => at(ms / round, picture)), at(1, cuts[cuts.length - 1][1])], { duration: round, iterations: loop ? Infinity : 1 });
    if (loop && inStep) animation.startTime = 0;
    return () => animation.cancel();
  }, [pictures, cuts, round, loop, step, playing, reduce, inStep]);
  return (
    // the window lies a pixel wider than the picture, and the drawing has none of its own: where they stand between two pixels of the
    // screen they would cut the last row
    <span aria-hidden className="block shrink-0 overflow-clip" style={{ width: shown, height: shown, margin, overflowClipMargin: 1 }}>
      <svg ref={ref} viewBox={`0 0 ${all[0].length} ${side}`} width={all[0].length * pixel} height={shown} shapeRendering="crispEdges" className="block max-w-none overflow-visible">
        <PixelPaths drawing={all} />
      </svg>
    </span>
  );
}
