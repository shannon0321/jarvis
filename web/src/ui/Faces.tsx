// A person and an assistant, told apart by shape before anything else: a person is a round picture, an assistant a rounded square, here one of
// the faces the page draws (ui/assistant-faces.ts). The two of one installation are on the owner's colour.
import type { CSSProperties } from "react";
import type { Hue } from "../lib/owner";
import { drawingOf, FACES, type FaceId } from "./assistant-faces";
import { ASSISTANT_SHAPE } from "./AssistantAvatar";
import { cx } from "./atoms";
import { Pixels } from "./pixels/Pixels";
import "./faces.css";

/** The hue as the colour the styles read (`--who`), with the size and, for a face, the colours of its letters. */
const place = (hue: Hue, size: number, ink: Record<string, string> = {}) =>
  ({ width: size, height: size, "--who": `var(--hue-${hue})`, ...Object.fromEntries(Object.entries(ink).map(([letter, colour]) => [`--px-${letter}`, colour])) }) as CSSProperties;

export function AssistantFace({ face, hue, size, asleep, className }: { face: FaceId; hue: Hue; size: number; /** Its assistant is offline. */ asleep?: boolean; className?: string }) {
  return (
    <span aria-hidden data-face={face} data-asleep={asleep || undefined} className={cx("assistant-face", ASSISTANT_SHAPE, className)} style={place(hue, size, FACES[face].ink)}>
      <Pixels drawing={drawingOf(face, asleep)} room={size} foot />
    </span>
  );
}

const graphemes = (text: string) => [...new Intl.Segmenter(undefined, { granularity: "grapheme" }).segment(text)].map((part) => part.segment);

/** Two letters at most, as names often start alike: the first of two words, else of the one; a Chinese name is short, and its last two
 *  characters are what a person is called by. */
export function initials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  if (words.length > 1) return graphemes(words[0])[0] + graphemes(words[1])[0];
  const letters = graphemes(words[0] ?? "");
  return (letters.every((letter) => /\p{Script=Han}/u.test(letter)) ? letters.slice(-2) : letters.slice(0, 2)).join("");
}

/** A person: their photo, or two letters of their name on their colour. */
export function PersonAvatar({ name, photo, hue, size }: { name: string; photo?: string; hue: Hue; size: number }) {
  if (photo) return <img aria-hidden alt="" draggable={false} src={photo} width={size} height={size} data-person className="shrink-0 rounded-full object-cover" style={{ width: size, height: size }} />;
  return <span aria-hidden data-person className="person-avatar" style={{ ...place(hue, size), fontSize: Math.round(size * 0.4) }}>{initials(name)}</span>;
}
