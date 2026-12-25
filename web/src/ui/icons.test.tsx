import { readFileSync } from "node:fs";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { Icon, lineWeight, supportsIcon, type IconName } from "./icons";
import { DRAWINGS, type Drawing } from "./icons/drawings";

const NAMES = Object.keys(DRAWINGS) as IconName[];
const parts = (name: IconName): Drawing => typeof DRAWINGS[name] === "string" ? { line: DRAWINGS[name] as string } : DRAWINGS[name] as Drawing;
const inside = (html: string) => html.slice(html.indexOf(">") + 1, html.lastIndexOf("</svg>"));
const css = readFileSync(new URL("./icons/icons.css", import.meta.url), "utf8");

describe("the set", () => {
  it("draws every icon on the one grid, in the ink of the words beside it, hidden from a screen reader", () => {
    for (const name of NAMES) {
      const html = renderToStaticMarkup(<Icon name={name} className="text-ink-3" />);
      for (const part of ['viewBox="0 0 16 16"', 'stroke="currentColor"', 'stroke-linecap="round"', 'aria-hidden="true"', 'class="text-ink-3"']) expect(html, name).toContain(part);
      expect(inside(html), name).toMatch(/ d="M/);
    }
  });

  it("keeps every line inside the frame of the grid, so that none is cut at any size", () => {
    // the coordinates an absolute command names; relative ones and arcs only curve within them
    for (const name of NAMES) for (const d of Object.values(parts(name)).flat().filter((d) => d.startsWith("M")))
      for (const [, x, y] of d.matchAll(/[ML](-?[\d.]+) (-?[\d.]+)/g)) for (const at of [Number(x), Number(y)]) expect(at >= 1 && at <= 15, `${name}: ${at}`).toBe(true);
  });

  it("gives one meaning one drawing: no two names look alike, but for the arrows that point the same way", () => {
    const same = new Map<string, string[]>();
    for (const name of NAMES) { const key = inside(renderToStaticMarkup(<Icon name={name} />)); same.set(key, [...same.get(key) ?? [], name]); }
    expect([...same.values()].filter((names) => names.length > 1)).toEqual([["up", "arrowUp"], ["redo", "forward"]]);
  });

  it("is as heavy as the type beside it: 1.5 px from 16 px up, less below, and never lighter as it grows", () => {
    const px = (size: number) => lineWeight(size) * size / 16;
    expect(px(16)).toBeCloseTo(1.5, 1);
    const weights = [9, 10, 12, 14, 16, 20, 24, 44].map(px);
    expect(weights).toEqual([...weights].sort((a, b) => a - b));
    expect(weights[0]).toBeGreaterThan(1.1);
  });

  it("knows its names and nothing a plain object has", () => {
    expect(supportsIcon("terminal")).toBe(true);
    for (const name of ["constructor", "toString", "teleport", ""]) expect(supportsIcon(name), name).toBe(false);
  });
});

describe("an icon at work", () => {
  const moving = NAMES.filter((name) => parts(name).move);

  it("moves the one part that does the work, and an icon without one stands still", () => {
    for (const name of NAMES) {
      const rest = renderToStaticMarkup(<Icon name={name} />), live = renderToStaticMarkup(<Icon name={name} live />);
      expect(rest, name).not.toMatch(/data-move|i-ghost|busy-motion/);
      // what works carries the class that breathes where nothing may move (lib/busy-motion.ts)
      if (moving.includes(name)) for (const part of [`data-move="${parts(name).move}"`, 'class="busy-motion ']) expect(live, name).toContain(part); else expect(live, name).toBe(rest);
    }
  });

  it("has a motion for every part that moves, and none that nothing uses", () => {
    const named = [...new Set([...css.matchAll(/\[data-move="(\w+)"\]/g)].map((m) => m[1]))].sort();
    expect(named).toEqual([...new Set(moving.map((name) => parts(name).move!))].sort());
  });

  it("loops by transform and opacity alone, which cost the page nothing: a stroke is drawn once, for what has just come about", () => {
    for (const [, name, body] of css.matchAll(/@keyframes ([\w-]+) \{((?:[^{}]*\{[^}]*\})*)/g))
      for (const [, property] of body.matchAll(/([\w-]+):/g)) expect(name === "state-draw" ? ["stroke-dashoffset"] : ["transform", "opacity"], `${name}: ${property}`).toContain(property);
    for (const [use] of css.matchAll(/animation:[^;]*state-draw[^;]*;/g)) expect(use).not.toContain("infinite");
  });

  it("begins at the drawing at rest, so that work that is over at once never shows half an icon", () => {
    // a ghost is no part of the drawing at rest
    const ghosts = ["i-flip"];
    for (const [, name, first] of css.matchAll(/@keyframes (i-[\w-]+) \{\s*(?:0%|from)[^{]*\{([^}]*)\}/g)) if (!ghosts.includes(name)) expect(first.trim(), name).toMatch(/^transform: none;$/);
  });

  it("never leaves its place empty: what goes out of sight on its way goes past something that stands", () => {
    const gone = new Set([...css.matchAll(/@keyframes ([\w-]+) \{((?:[^{}]*\{[^}]*\})*)/g)].filter(([, , body]) => /opacity: 0;/.test(body)).map((m) => m[1]));
    const leaves = [...css.matchAll(/\[data-move="(\w+)"\] > ([^{]*)\{[^}]*animation-name: ([\w-]+)/g)].filter(([, , on, keyframes]) => /i-part|i-dot/.test(on) && gone.has(keyframes)).map((m) => m[1]);
    expect(leaves).toContain("read");
    for (const name of moving) if (leaves.includes(parts(name).move!)) expect(parts(name).line, name).toBeTruthy();
  });

  it("declares no motion of an icon for people who asked for none", () => {
    const allowed = css.slice(css.indexOf("@media (prefers-reduced-motion: no-preference)"));
    const outside = css.slice(0, css.indexOf("@media (prefers-reduced-motion: no-preference)"));
    expect(outside).not.toMatch(/animation/);
    expect(allowed).toMatch(/\[data-move\] > \* \{[^}]*animation:/);
  });
});

it("draws every state from three inks, the owner's one colour and a failure's", () => {
  expect([...new Set([...css.matchAll(/[^-]color: ([^;]+);/g)].map((m) => m[1]))].sort()).toEqual(["inherit", "var(--amber)", "var(--ink)", "var(--ink-2)", "var(--ink-3)", "var(--red)"]);
});
