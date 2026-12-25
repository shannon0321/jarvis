/// <reference types="node" />
// The stylesheet and the script draw the line between a narrow and a wide page at the same pixel, whatever the
// browser's font size: a rem in a media query follows that setting, and the script's queries do not.
import { globSync, readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { RAIL_FITS } from "../lib/cockpit";
import { NARROW, PHONE } from "../lib/viewport";

const src = new URL("../", import.meta.url).pathname;
const sheets = globSync("**/*.css", { cwd: src }).map((file) => [file, readFileSync(src + file, "utf8")] as const);
const breakpoint = (name: string) => new RegExp(`--breakpoint-${name}: ([^;]+);`).exec(sheets.find(([file]) => file === "styles.css")![1])?.[1];
/** The first width a query is about, from its whole pixels: under 1023px and below ends where 1024px begins. */
const edge = (query: string) => {
  const [, side, px] = /^\((min|max)-width: (\d+)px\)$/.exec(query)!;
  return `${Number(px) + (side === "max" ? 1 : 0)}px`;
};

it("the breakpoints of the stylesheet are the script's", () => {
  expect(breakpoint("sm")).toBe(edge(PHONE));
  expect(breakpoint("lg")).toBe(edge(NARROW));
  expect(breakpoint("xl")).toBe(edge(RAIL_FITS));
});

it("no breakpoint or media query depends on the browser's font size", () => {
  const relative = sheets.flatMap(([file, css]) => [...css.matchAll(/--breakpoint-[\w-]+: *[^;]*r?em|@media[^{]*\d(?:\.\d+)?r?em[^{]*/g)].map(([rule]) => `${file}: ${rule}`));
  expect(relative).toEqual([]);
});
