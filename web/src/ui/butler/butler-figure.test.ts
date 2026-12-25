// What the butler promises: each state is told by its still picture alone, without colour, down to the small head; his body stands
// where it stands; and he moves in whole pictures, by the page's beat.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { PERSONA_STATES, type PersonaState } from "../../lib/persona";
import type { Drawing } from "../pixels/drawing";
import type { Film } from "../pixels/PixelFilm";
import { FIGURE, HEAD_FILMS, HEADS } from "./butler-figure";
import { FILMS, FILM_MS } from "./films";

const css = readFileSync(join(__dirname, "butler.css"), "utf8");
const colours = (selector: string) => Object.fromEntries([...(css.split("}").find((rule) => rule.split("{")[0].trim().split("\n").pop() === selector) ?? "").matchAll(/--px-(\w): ([^;]+);/g)].map((m) => [m[1], m[2]]));
const base = colours(":root"), dark = colours(".dark"), away = colours('.butler[data-state="offline"]'), awayDark = colours('.dark .butler[data-state="offline"]');
const states = PERSONA_STATES.map((s) => s.id);
const still = (state: PersonaState) => FILMS[state].pictures[0];
const heads = Object.entries(HEAD_FILMS) as [PersonaState, Film][];

/** What is seen of a pixel without colour: nothing, or how light it is, for the grounds of the two themes. */
const GREY = { dark: "#1f1e1d", light: "#f4f3ee" };
function light(state: PersonaState, theme: "dark" | "light", letter: string): number {
  const own = { ...base, ...(theme === "dark" ? dark : {}), ...(state === "offline" ? away : {}), ...(state === "offline" && theme === "dark" ? awayDark : {}) };
  const page: Record<string, string> = { "var(--hue-blue)": theme === "dark" ? "#68a8e8" : "#2968aa" };
  const hex = letter === "." ? GREY[theme] : (page[own[letter]] ?? own[letter]);
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
  return 0.3 * r + 0.59 * g + 0.11 * b;
}
/** Pixels that differ by more than a glance lets pass (an eighth of the way from black to white). */
const apart = (a: [PersonaState, Drawing], b: [PersonaState, Drawing], theme: "dark" | "light") =>
  a[1].flatMap((row, y) => [...row].filter((letter, x) => Math.abs(light(a[0], theme, letter) - light(b[0], theme, b[1][y][x])) > 32)).length;

describe("the butler's drawings", () => {
  // on the root, where an exported picture finds them: html-to-image copies no other property into it
  it("are whole squares, 24 pixels for the figure and 16 for the head, in colours that the root has for both themes", () => {
    const all: [Drawing, number][] = [...Object.values(FILMS).flatMap((film) => film.pictures.map((p): [Drawing, number] => [p, 24])), ...[...Object.values(HEADS), ...heads.flatMap(([, film]) => film.pictures)].map((p): [Drawing, number] => [p, 16])];
    for (const [drawing, side] of all) {
      expect([drawing.length, ...drawing.map((row) => row.length)]).toEqual(Array(side + 1).fill(side));
      for (const letter of new Set(drawing.join("").replaceAll(".", ""))) expect(base[letter], letter).toMatch(/^(#[0-9a-f]{6}|var\(--[\w-]+\))$/);
    }
    // what the dark ground, or sleep, changes is a colour he has
    for (const some of [dark, away, awayDark]) for (const letter of Object.keys(some)) expect(base).toHaveProperty(letter);
  });

  it("wear orange on the bow tie alone, and none asleep", () => {
    const orange = (drawing: Drawing) => drawing.flatMap((row, y) => [...row].flatMap((letter, x) => ("oq".includes(letter) ? [[x, y]] : [])));
    for (const state of states) {
      const where = orange(still(state)).filter(([, y]) => y < 16 || y > 18);
      expect(where, state).toEqual(state === "needs_you" ? [[19, 10]] : []); // and the seal of the letter
    }
    for (const letter of "ohq") {
      const [r, , b] = [1, 3, 5].map((i) => parseInt(away[letter].slice(i, i + 2), 16));
      expect(Math.abs(r - b), letter).toBeLessThan(10);
    }
  });

  it.each(["dark", "light"] as const)("tell every state from every other without colour, large and small (%s)", (theme) => {
    states.forEach((a, i) => states.slice(i + 1).forEach((b) => {
      expect(apart([a, still(a)], [b, still(b)], theme), `the figure, ${a} and ${b}`).toBeGreaterThanOrEqual(10);
      expect(apart([a, HEADS[a]], [b, HEADS[b]], theme), `the head, ${a} and ${b}`).toBeGreaterThanOrEqual(5);
    }));
  });

  it("keep the body where it stands: only for the tray he steps aside, once", () => {
    // from the shoulders down, left of the hands: the coat's edge and its lapel
    const body = (drawing: Drawing, aside = 0) => drawing.slice(18, 21).map((row) => (row + "...").slice(3 - aside, 6 - aside));
    for (const state of ["idle", "thinking", "working", "offline"] as const) for (const picture of FILMS[state].pictures) expect(body(picture), state).toEqual(body(FIGURE));
    const aside = [3, 1, 2, 3, 3];
    FILMS.needs_you.pictures.forEach((picture, i) => expect(body(picture, aside[i]), `tray ${i}`).toEqual(body(FIGURE)));
    expect(FILMS.needs_you.cuts.map(([, picture]) => aside[picture]).join("")).toMatch(/^123+$/);
  });
});

describe("the butler's films", () => {
  it.each(states)("%s: whole pictures of an eighth of a second at least, from the start to the end of its round", (state) => {
    const { pictures, cuts, round, loop } = FILMS[state];
    expect(cuts[0][0]).toBe(0);
    [...cuts.map(([at]) => at), round].reduce((before, at) => {
      expect(at - before).toBeGreaterThanOrEqual(125);
      return at;
    });
    for (const [, picture] of cuts) expect(pictures[picture]).toBeDefined();
    // it ends on the picture that stands, so nothing jumps when it stops; a loop keeps the page's beat
    expect(cuts[cuts.length - 1][1]).toBe(0);
    if (loop) expect([round % 1500, 1500 % 125]).toEqual([0, 0]);
    expect(FILM_MS[state] % round === 0 || round > FILM_MS[state]).toBe(true);
  });

  it("calls three times, then stands: nothing waves on for an hour", () => {
    const { cuts, loop, round } = FILMS.needs_you;
    expect(loop).toBe(false);
    expect(cuts.filter(([, picture]) => picture === 0).map(([at]) => at)).toEqual([250, 2175, 3975]);
    expect(round - 3975).toBe(125);
    expect(FILMS.offline.pictures).toHaveLength(1);
  });

  it("types for two thirds of a beat and rests for the last", () => {
    const { cuts } = FILMS.working;
    expect(cuts.map(([at]) => at)).toEqual([0, 125, 250, 375, 500, 625, 750, 875, 1000]);
  });
});

// The owner, 2026-12-25: at the head of the column he stood still while he thought and worked, and on his own page he moved.
describe("the small head", () => {
  it("moves while Main thinks and while it works, as the figure does, and in no other state", () => {
    expect(heads.map(([state]) => state)).toEqual(["thinking", "working"]);
    for (const [state, film] of heads) {
      const { pictures, ...times } = film, { pictures: large, ...figure } = FILMS[state];
      expect(times, state).toEqual(figure);
      expect(pictures, state).toHaveLength(large.length);
      expect(pictures[0], state).toBe(HEADS[state]);
    }
  });

  it.each(["dark", "light"] as const)("is seen moving at 32 px, where a pixel of his is two of the page's (%s)", (theme) => {
    /** Pixels that change with each cut, the one from the end of a round to its start among them. */
    const changes = (state: PersonaState) => {
      const { pictures, cuts } = HEAD_FILMS[state]!;
      return cuts.map(([, picture], i) => apart([state, pictures[cuts.at(i - 1)![1]]], [state, pictures[picture]], theme));
    };
    // the head goes aside with the second dot and comes back as the count begins again; the third dot comes alone
    const [back, aside, dot] = changes("thinking");
    expect(Math.min(back, aside)).toBeGreaterThanOrEqual(30);
    expect(dot).toBe(1);
    // a glove goes up or down with every eighth of a second, and the last picture stands
    expect(Math.min(...changes("working").slice(0, -1))).toBeGreaterThanOrEqual(8);
  });
});
