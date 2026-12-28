// The faces an owner can give their assistant: the butler and seven more, one family of sixteen pixels each, told apart by outline first and
// colour second, so that they stay apart at 16 px, in grey, and for whoever sees colours differently. A letter's colour is the face's own:
//   c hair   r its light   p skin   s shade   e the butler's edge   d eyes   h cheek   o clothes or gear   q its dark   w white
import { BUILTIN_PERSONA, type FacePersona } from "../lib/persona";
import { HEADS } from "./butler/butler-figure";
import type { Drawing } from "./pixels/drawing";

export type FaceId = typeof BUILTIN_PERSONA | FacePersona;
export interface Face { drawing: Drawing; ink: Record<string, string> }

const SKIN = { p: "#f6e3d2", s: "#d9b79c", h: "#f0a58f", d: "#1d1c1b", w: "#ffffff" };
const face = (ink: Record<string, string>, drawing: string[]): Face => ({ ink: { ...SKIN, ...ink }, drawing });

export const FACES: Record<FaceId, Face> = {
  // the butler himself, his head as he stands (butler.css has the same colours)
  persona: { drawing: HEADS.idle, ink: { c: "#161617", r: "#5c5c60", p: "#f5f4ee", s: "#b9b8b2", e: "#b9b8b2", d: "#161617", h: "#f4b295", o: "#f2703c", q: "#b84a1c" } },
  // a long bob and a blue scarf
  "persona-bob": face({ c: "#33386b", r: "#7f88d6", o: "#3b82d8", q: "#1f5aa3" }, [
    "................",
    "....cccccccc....",
    "...crrcccccccc..",
    "..crrccccccccc..",
    "..crccccccccccc.",
    "..ccccccccccccc.",
    "..cccppppppcccc.",
    "..ccppppppppccc.",
    "..ccpdppppdpccc.",
    "..ccpdppppdpccc.",
    "..cchpppppphccc.",
    "..cccpppsspcccc.",
    "..cccsppppscccc.",
    "..cooooooooooc..",
    "...ooqqoooooo...",
    "..oooqqooooooo..",
  ]),
  // short hair, a full beard, a green collar
  "persona-beard": face({ c: "#7a4a24", r: "#b98350", o: "#2f9e6b", q: "#1f6d49", p: "#eac7a4", s: "#c4966c" }, [
    "................",
    ".....cccccc.....",
    "...ccccccccccc..",
    "...crrccccccccc.",
    "...cccccccccccc.",
    "...ccppppppppcc.",
    "...cppppppppppc.",
    "...pppppppppppp.",
    "...ppdppppppdpp.",
    "...ppdppppppdpp.",
    "...cppppsspppcc.",
    "...ccccccccccccc",
    "....cccwwwwcccc.",
    "....cccccccccc..",
    "..oooccccccccooo",
    ".oooooocccooooo.",
  ]),
  // silver hair under big violet headphones
  "persona-headphones": face({ c: "#c9c6d6", r: "#ffffff", o: "#8a63d2", q: "#5c3da0" }, [
    "....oooooooo....",
    "...oo......oo...",
    "..oocccccccoo...",
    "..ocrrcccccccoo.",
    "..occccccccccco.",
    ".qoccccccccccoq.",
    "qqocccppppcccoqq",
    "qqocppppppppcoqq",
    "qqoppdppppdppoqq",
    "qqoppdppppdppoqq",
    ".qohppppppppho..",
    "....pppssppp....",
    ".....spppps.....",
    "...oooooooooo...",
    "..oooooqqooooo..",
    "..oooooqqooooo..",
  ]),
  // a pink hood with two ears
  "persona-hood": face({ c: "#5a3a33", r: "#8f665c", o: "#e0679b", q: "#a93f6e" }, [
    "..oo........oo..",
    ".oqqo......oqqo.",
    ".oqqoooooooooqo.",
    ".oooooooooooooo.",
    "..ooooooooooooo.",
    ".oooocccccccooo.",
    ".ooocccccccccoo.",
    ".oocppppppppcoo.",
    ".ooppdppppdppoo.",
    ".ooppdppppdppoo.",
    ".oohpppppppphoo.",
    ".ooopppsspppooo.",
    "..ooosppppsooo..",
    "..oooooooooooo..",
    "..ooooqooqoooo..",
    "..ooooqooqoooo..",
  ]),
  // round glasses, a teal bun
  "persona-glasses": face({ c: "#1f6f78", r: "#58b3bb", o: "#c9a227", q: "#2b2a28" }, [
    "......ccc.......",
    ".....crccc......",
    "......ccc.......",
    "....cccccccc....",
    "...crrccccccc...",
    "...ccccccccccc..",
    "...cccppppppcc..",
    "...ccppppppppc..",
    "...qqqqppqqqqq..",
    "...qwdqqqqwdqq..",
    "...qqqqppqqqqs..",
    "....pppssppp....",
    ".....spppps.....",
    "...ooooooooooo..",
    "..oooooooooooo..",
    "..oooooooooooo..",
  ]),
  // a small robot with an antenna
  "persona-robot": face({ c: "#d08a1d", r: "#f4c56a", o: "#5a5852", q: "#3a3936", p: "#2b2a28", d: "#ffd27a" }, [
    ".......r........",
    "......rrr.......",
    ".......c........",
    "..cccccccccccc..",
    ".crrccccccccccc.",
    ".cccccccccccccc.",
    ".ccpppppppppppc.",
    "cccpppppppppppcc",
    "cccppddpppddppcc",
    "cccppddpppddppcc",
    ".ccpppppppppppc.",
    ".ccpppddddddppc.",
    ".cccccccccccccc.",
    "...oo.oooo.oo...",
    "..oooooooooooo..",
    "..ooqqooooqqoo..",
  ]),
  // a red cap
  "persona-cap": face({ c: "#2c2a28", r: "#5b5753", o: "#cf4b3e", q: "#8f2d24" }, [
    "................",
    "....oooooooo....",
    "...oooooooooo...",
    "..ooooowwooooo..",
    "..ooooowwooooo..",
    "..qqqqqqqqqqqqqq",
    "...qqqqqqqqqqqqq",
    "...cpppppppppc..",
    "...cpdppppdppc..",
    "...cpdppppdppc..",
    "....hppppppph...",
    "....ppppsspp....",
    ".....spppps.....",
    "...ccccccccccc..",
    "..cccccrrccccc..",
    "..cccccrrccccc..",
  ]),
};

/** The same face with its eyes shut: the upper row of the eyes is skin, the lower one a lid, two pixels wide. */
export function shut(drawing: Drawing): Drawing {
  const eyes = drawing.flatMap((row, y) => row.includes("d") ? [y] : []), last = eyes.at(-1);
  return drawing.map((row, y) => {
    if (!eyes.includes(y)) return row;
    const closed = [...row].map((c) => c === "d" ? "p" : c);
    // the robot's mouth is lit like its eyes: asleep its screen is dark, with no lid on it
    if (y !== last || eyes.length > 2) return closed.join("");
    const first = row.indexOf("d"), end = row.lastIndexOf("d");
    for (const x of [first, first + 1, end - 1, end]) if (/[pwds]/.test(closed[x])) closed[x] = "s";
    return closed.join("");
  });
}

const asleep = new Map<FaceId, Drawing>();
/** The drawing of a face, awake or with its eyes shut (each made once, so what draws it can keep what it made). */
export function drawingOf(id: FaceId, shutEyes?: boolean): Drawing {
  if (!shutEyes) return FACES[id].drawing;
  let made = asleep.get(id);
  if (!made) asleep.set(id, (made = shut(FACES[id].drawing)));
  return made;
}
