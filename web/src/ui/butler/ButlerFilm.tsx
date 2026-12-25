// The butler moving: only the pages that show him large bring this along.
import type { PersonaState } from "../../lib/persona";
import { PixelFilm } from "../pixels/PixelFilm";
import { FILMS } from "./films";
import "./butler.css";

/** `size`: the square he stands in. `playing`: the state's film runs, else its first picture stands. `inStep`: by the page's clock. */
export function ButlerFilm({ state, size, playing, inStep }: { state: PersonaState; size: number; playing: boolean; inStep?: boolean }) {
  return (
    <span aria-hidden data-state={state} className="butler inline-flex shrink-0" style={{ width: size, height: size }}>
      <PixelFilm key={state} film={FILMS[state]} room={size} playing={playing} inStep={inStep} />
    </span>
  );
}
