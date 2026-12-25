import { readFileSync } from "node:fs";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { DRAWINGS } from "./drawings";
import { Chevron, IconTurn } from "./IconTurn";

const css = readFileSync(new URL("./turn.css", import.meta.url), "utf8").replace(/\/\*[^]*?\*\//g, "");
const PAIRS = ["copy-check", "send-stop", "fold-unfold"] as const;
const lines = (html: string) => [...html.matchAll(/ d="([^"]+)"/g)].map((m) => m[1]);

/** Where the lines of a drawing go: every point they name, absolute, so that one line drawn the other way round is the same line. */
function points(d: string): string[] {
  let x = 0, y = 0, sx = 0, sy = 0;
  const out: string[] = [], at = (nx: number, ny: number) => { x = nx; y = ny; out.push(`${+x.toFixed(2)},${+y.toFixed(2)}`); };
  for (const [, command, rest] of d.matchAll(/([a-zA-Z])([^a-zA-Z]*)/g)) {
    const n = (rest.match(/-?(?:\d+\.?\d*|\.\d+)/g) ?? []).map(Number), rel = command === command.toLowerCase(), to = (dx: number, dy: number) => at(rel ? x + dx : dx, rel ? y + dy : dy);
    switch (command.toUpperCase()) {
      case "M": to(n[0], n[1]); sx = x; sy = y; break;
      case "L": for (let i = 0; i < n.length; i += 2) to(n[i], n[i + 1]); break;
      case "H": for (const v of n) at(rel ? x + v : v, y); break;
      case "V": for (const v of n) at(x, rel ? y + v : v); break;
      case "A": for (let i = 0; i < n.length; i += 7) to(n[i + 5], n[i + 6]); break;
      case "C": for (let i = 0; i < n.length; i += 6) to(n[i + 4], n[i + 5]); break;
      case "Z": at(sx, sy); break;
    }
  }
  return out;
}
const drawn = (...ds: string[]) => [...new Set(ds.flatMap(points))].sort();

describe("an icon that becomes another", () => {
  it("is, at rest, the drawing of the set: whoever redraws one of them redraws it here too", () => {
    const at = (turn: (typeof PAIRS)[number]) => lines(renderToStaticMarkup(<IconTurn turn={turn} on={false} />));
    expect(at("fold-unfold").join("")).toBe(DRAWINGS.foldToggle);
    const [, shaft, , head] = at("send-stop");
    expect(`${shaft}${head}`).toBe(DRAWINGS.arrowUp);
    // the sheet is the line's beginning, and the tick its end
    const [back, line] = at("copy-check");
    expect(drawn(line.split("C")[0], back)).toEqual(drawn(DRAWINGS.copy));
    expect(line.endsWith(DRAWINGS.check.slice(1)), line).toBe(true);
  });

  it("arrives at the other one: the two arrows of fold all stand where those of open all stand", () => {
    const [down, up] = lines(renderToStaticMarkup(<IconTurn turn="fold-unfold" on />)), moved = (name: string) => Number(css.match(new RegExp(`\\[data-on\\] > \\.${name} \\{ transform: translateY\\((-?[\\d.]+)px\\)`))![1]);
    const shift = (d: string, by: number) => points(d).map((p) => { const [x, y] = p.split(",").map(Number); return `${x},${+(y + by).toFixed(2)}`; });
    expect([...shift(up, moved("up")), ...shift(down, moved("down"))].sort()).toEqual(points(DRAWINGS.unfoldToggle).sort());
  });

  it("knows a way for every pair, and says which of the two it is", () => {
    for (const turn of PAIRS) {
      expect(css, turn).toContain(`[data-turn="${turn}"][data-on]`);
      expect(renderToStaticMarkup(<IconTurn turn={turn} on />)).toContain('data-on="true"');
      expect(renderToStaticMarkup(<IconTurn turn={turn} on={false} />)).not.toContain("data-on");
    }
  });

  // page-turn.ts puts data-turn on <html>: an icon rule without its svg would restyle the whole page while it turns
  it("takes only a drawing for an icon, whatever else carries data-turn", () => {
    expect(css).not.toMatch(/\[data-turn\](?!\)|:where\(svg\))/);
  });

  it("moves for nobody who asked for less motion, by nothing that lays the page out, and never in a loop but for what loads", () => {
    // outside the two blocks for those who did not, only the round of what loads, which slows down for the others (lib/busy-motion.ts)
    const [before, ...blocks] = css.split("@media (prefers-reduced-motion: no-preference) {"), rest = before + blocks.map((block) => block.slice(block.indexOf("\n}"))).join("");
    expect(blocks).toHaveLength(2);
    // (keyframes by themselves start nothing)
    expect(rest.replace(/\.i-round \{[^}]*\}/, "").replace(/^@keyframes .*$/gm, "")).not.toMatch(/transition|animation/);
    expect(css.match(/transition-property: ([^;]+);/)![1].split(", ")).toEqual(["transform", "opacity", "stroke-dasharray", "stroke-dashoffset"]);
    expect([...css.matchAll(/([^{}]+)\{[^}]*animation:[^}]*infinite/g)].map((m) => m[1].trim())).toEqual([".i-round"]);
  });
});

describe("the arrow of what opens in place", () => {
  const html = (props: Parameters<typeof Chevron>[0]) => renderToStaticMarkup(<Chevron {...props} />);
  it("points to what is shut and down once it is open; after its words, down and then up", () => {
    expect(lines(html({ open: false }))).toEqual([DRAWINGS.chevronRight]);
    expect(html({ open: false })).not.toContain("--turn");
    expect(html({ open: true })).toContain("i-chevron shrink-0 [--turn:90deg]");
    expect(lines(html({ open: true, from: "down" }))).toEqual([DRAWINGS.chevron]);
    expect(html({ open: true, from: "down" })).toContain("[--turn:180deg]");
  });
});
