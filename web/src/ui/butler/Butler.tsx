// The butler as the first screen needs him: his head in a badge, which moves while Main thinks or works, and the figure standing where
// there is room. How the figure moves, and what it holds in each state, comes with the pages that show it (films.ts).
import type { PersonaState } from "../../lib/persona";
import { cx } from "../atoms";
import { PixelFilm } from "../pixels/PixelFilm";
import { Pixels } from "../pixels/Pixels";
import { FIGURE, HEAD_FILMS, HEADS } from "./butler-figure";
import "./butler.css";

/** From here on there is room for the figure, twice as large as it is drawn. */
const FIGURE_FROM = 48;

/** `size`: the square he stands in. `state` is told by the head; the figure stands idle. */
export function Butler({ size, state = "idle", className }: { size: number; state?: PersonaState; className?: string }) {
  const figure = size >= FIGURE_FROM;
  const film = figure ? undefined : HEAD_FILMS[state];
  return (
    <span aria-hidden data-state={figure ? "idle" : state} className={cx("butler inline-flex shrink-0", className)} style={{ width: size, height: size }}>
      {film ? <PixelFilm key={state} film={film} room={size} playing inStep /> : <Pixels drawing={figure ? FIGURE : HEADS[state]} room={size} />}
    </span>
  );
}

/** The app icon, drawn by the page: the figure rising from the lower edge of its ground. */
export function ButlerIcon({ size, className }: { size: number; className?: string }) {
  return (
    <span aria-hidden className={cx("butler-ground dark inline-flex shrink-0 overflow-hidden", className)} style={{ width: size, height: size, borderRadius: "22%" }}>
      <span data-state="idle" className="butler flex">
        <Pixels drawing={FIGURE} room={size} share={0.8} foot />
      </span>
    </span>
  );
}
