// The butler in his five states, and how he moves in them: a few whole drawings each, shown one after the other like the pictures of a
// film, 8 a second (125 ms each). Work goes by the page's beat of 1.5 s. The first picture of each is the one that stands: it tells the
// state by itself. His body never moves but once, a step aside to make room for the tray. The times of his thought and of his work are
// butler-figure.ts's, for the head has them too.
import { BEAT } from "../../lib/busy-motion";
import type { PersonaState } from "../../lib/persona";
import type { Part } from "../pixels/drawing";
import type { Film } from "../pixels/PixelFilm";
import { atDesk, EYES, FIGURE, figure, PICTURE, run, THINKS, TYPES } from "./butler-figure";

const idle: Film = { pictures: [FIGURE, figure(EYES.shut)], cuts: [[0, 0], ...run(1000, 1, 0)], round: 4 * BEAT, loop: true };

/** His head a pixel to the side, the fringe out of the way of the eyes that look up, and one, two, three dots over him. */
const thought = (dots: number) => figure(EYES.up, { tilt: 1 }, [7, 7, ["cccccccpppcc", "ccccppppppp"]], [19, 0, ["l.l.l".slice(0, 2 * dots - 1)]]);
const thinking: Film = { pictures: [thought(3), thought(1), thought(2)], ...THINKS };

const DESK: Part = [3, 21, [".rrrrrrrrrrrrrrrr.", "rkkkkkkkkkkkkkkkkr", "rkkkkkkkkkkkkkkkkr"]];
const glove = (x: number, up: boolean): Part => (up ? [x, 18, ["ppp", "pps", "ccc"]] : [x, 19, ["ppp", "pps"]]);
const working: Film = { pictures: atDesk((lamps, up) => figure(EYES.down, {}, DESK, glove(6, up === "left"), glove(15, up === "right"), [4, 22, [lamps]])), ...TYPES };

/** The letter on the tray, `low` pixels under where he holds it out, and he `aside` to make room for it. */
const tray = (low: number, aside: number) => figure(EYES.open, { aside },
  [14, 18 + low, ["....rr", "..rccc", ".ccccc", "ccccc."]], [18, 14 + low, ["eps", ".rc", "rcc", "rcc"]],
  [15, 13 + low, ["sssssssss"]], [16, 8 + low, ["baaaaab", "abaaaba", "aabobaa", "aaaaaaa", "aaaaaaa"]]);
const CALL = 1800;
/** Three calls, as the mark of a task that waits (ui/icons): he brings it, holds it out, and lifts it twice again. Then he stands. */
const needsYou: Film = {
  pictures: [tray(0, 3), tray(4, 1), tray(2, 2), tray(2, 3), tray(4, 3)],
  cuts: [...run(0, 1, 2, 0), ...run(CALL, 3, 4, 3, 0), ...run(2 * CALL, 3, 4, 3, 0)], round: 2 * CALL + 4 * PICTURE, loop: false,
};

const offline: Film = { pictures: [figure(EYES.shut, { drop: 1 }, [20, 0, ["zzzz", "..z.", ".z..", "zzzz"]])], cuts: [[0, 0]], round: BEAT, loop: false };

export const FILMS: Record<PersonaState, Film> = { idle, thinking, working, needs_you: needsYou, offline };
/** How long a state is shown where the five take turns: what plays once goes to its end, a loop for two beats. */
export const FILM_MS: Record<PersonaState, number> = { idle: 2 * BEAT, thinking: 2 * BEAT, working: 2 * BEAT, needs_you: needsYou.round, offline: BEAT };
