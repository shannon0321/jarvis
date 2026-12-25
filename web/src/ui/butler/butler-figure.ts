// The butler, the product's face: the owner's choice of 2026-12-25 (odc_0173e1cfb9dd). He is drawn twice by hand, his head alone on
// 16 pixels and the figure from the waist up on 24, and shown at whole multiples of those only (ui/pixels). His one sign is the bow
// tie: nothing else on him is orange. What a letter's colour is, butler.css says:
//   c coat and hair   r their rim, where the light falls   p face, shirt, gloves   s one step of shade   e the face's edge, which only a
//   light ground shows   d eyes   h cheek   o bow tie   q its knot   l the dots of a thought   k desk   w its lamps   a b the letter
//   z asleep
import { BEAT } from "../../lib/busy-motion";
import type { PersonaState } from "../../lib/persona";
import { compose, type Drawing, type Part } from "../pixels/drawing";
import type { Film } from "../pixels/PixelFilm";

const SUIT: Part = [3, 15, [
  "....cpp....ppc....",
  "..rccpp....ppccc..",
  ".rccccp....pccccc.",
  "rccccccppppcccccc.",
  "rcccccrppppsrccccc",
  "rcccccrppppsrccccc",
  "rccccccrppsrcccccc",
  "rccccccrppsrcccccc",
  "rcccccccrscccccccc",
]];
const TIE: Part = [8, 16, ["ooossooo", ".ooqqoo.", "ooo..ooo"]];
// With the mouth, two pixels of it and one corner a pixel up: awake, and a little dry.
const FACE: Part = [6, 6, [
  ".pppppppppp.",
  ".pppppppppp.",
  ".pppppppppp.",
  "epppppppppps",
  "epppppppppps",
  ".epppppppps.",
  ".ehppppspps.",
  "..eppsspps..",
  "...epppps...",
  "....ssss....",
]];
const HAIR: Part = [5, 1, [
  ".......rrrrr..",
  "....rrrccccccc",
  "..rrcccccccccc",
  ".rcccccccccccc",
  ".rcccrrrcccccc",
  ".rccrcccccccc.",
  ".rccccccccccc.",
  ".rccccpppppcc.",
  ".cc.........c.",
  ".c............",
]];
export const EYES = {
  open: [9, 10, ["d....d", "d....d"]],
  shut: [9, 11, ["dd..dd"]],
  /** Lids and pupils: they look at the hands. */
  down: [9, 10, ["s....s", "d....d"]],
  up: [10, 9, ["d....d", "d....d"]],
} satisfies Record<string, Part>;

/** How the figure stands: `aside` moves all of him to the left, `tilt` and `drop` the head alone. */
export interface Stance { aside?: number; tilt?: number; drop?: number }

/** The figure with these eyes, and what he holds or what stands over him laid on top. */
export function figure(eyes: Part, { aside = 0, tilt = 0, drop = 0 }: Stance = {}, ...held: readonly Part[]): Drawing {
  const body = ([x, y, rows]: Part): Part => [x - aside, y, rows];
  const head = ([x, y, rows]: Part): Part => [x - aside + tilt, y + drop, rows];
  return compose(24, body(SUIT), head(FACE), body(TIE), head(eyes), head(HAIR), ...held);
}

/** The figure as he stands when nothing is the matter. */
export const FIGURE = figure(EYES.open);

const HEAD = [
  "......rrrr......",
  "....rrccccccc...",
  "...rcccccccccc..",
  "...rccrrcccccc..",
  "...rcccccccccc..",
  "...rccccccccc...",
  "...ccccppppcc...",
  "...cepppppppc...",
  "...epppppppps...",
  "...epppppppps...",
  "....hpppppps....",
  "....eppsspps....",
  ".....epppps.....",
];
const COAT: Part = [0, 12, [
  "..c..........c..",
  ".rccoocsscoocc..",
  ".rccoooqqooocc..",
  ".rccoocppcoocc..",
]];
/** The small drawing: the head a `tilt` to the side, and what is laid over it. */
const head = (tilt: number, ...parts: readonly Part[]) => compose(16, COAT, [tilt, 0, HEAD], ...parts);

/** How long a picture of a film stands at least, in ms. */
export const PICTURE = 125;
/** One picture after another from `from` on. */
export const run = (from: number, ...pictures: number[]) => pictures.map((picture, i): [number, number] => [from + i * PICTURE, picture]);
/** When which picture of a thought is shown, by head and figure alike: one dot, two, and three for half the beat. */
export const THINKS: Omit<Film, "pictures"> = { cuts: [[0, 1], [BEAT / 4, 2], [BEAT / 2, 0]], round: BEAT, loop: true };
/** He types for two thirds of a beat and rests for the last. */
export const TYPES: Omit<Film, "pictures"> = { cuts: run(0, 1, 0, 2, 3, 1, 0, 2, 3, 0), round: BEAT, loop: true };
/** His four pictures at the desk: which glove is in the air, and which lamps are lit. */
export const atDesk = (draw: (lamps: string, up?: "left" | "right") => Drawing) =>
  [draw("....s.....w....."), draw("..w.....s....w..", "left"), draw(".w....s....w....", "right"), draw("...s.....w....s.")];

/** Eyes up, the fringe out of their way, and the dots over him. With the second one his head goes aside: they alone are too small to
 *  be seen moving. */
const thought = (dots: number, tilt: number) => head(tilt, [5 + tilt, 6, ["pppppppc"]], [6 + tilt, 7, ["d....d", "d....d"]],
  [10, 0, [`_${"l_l_l".slice(0, 2 * dots - 1).padEnd(5, "_")}`, "______"]]);
/** Black sleeves all round the gloves: on a light ground the gloves alone could not be seen. */
const ARMS: Part = [0, 12, [".rcc........ccc.", "rccc........cccc", "rccc........cccc", "rrrrrrrrrrrrrrrr"]];
const glove = (x: number, up: boolean): Part => [x, up ? 12 : 13, ["ppp", "pps"]];

/** How the head moves while Main is at it. In every other state it stands. */
export const HEAD_FILMS: { [state in PersonaState]?: Film } = {
  thinking: { pictures: [thought(3, 1), thought(1, 0), thought(2, 1)], ...THINKS },
  working: { pictures: atDesk((lamps, up) => head(0, [5, 9, ["d....d"]], ARMS, glove(1, up === "left"), glove(12, up === "right"), [0, 15, [lamps]])), ...TYPES },
};

/** The head in each state, for a badge, a tab or a line of a list: the eyes and one mark beside them tell the state. */
export const HEADS: Record<PersonaState, Drawing> = {
  idle: head(0, [5, 8, ["d....d", "d....d"]]),
  thinking: HEAD_FILMS.thinking!.pictures[0],
  working: HEAD_FILMS.working!.pictures[0],
  needs_you: head(0, [5, 8, ["d....d", "d....d"]], [8, 0, ["_baaaaab", "_abaaaba", "_aabbbaa", "_aaaaaaa", "________"]]),
  offline: head(0, [5, 9, ["dd..dd"]], [11, 0, ["_zzzz", "___z_", "__z__", "_zzzz", "_____"]]),
};
