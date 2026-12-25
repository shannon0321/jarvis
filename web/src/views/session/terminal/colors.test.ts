// @vitest-environment jsdom
// The terminal's colors under its Appearance are the page's own tokens of that scheme (styles.css's blocks, a theme
// color's, an extension theme's), not a palette of their own: a dark terminal on a light page is drawn exactly as
// "Match page" draws it on a dark page.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { terminalPalette } from "../../../lib/terminal";
import { findDecorations, terminalColors } from "./colors";

const css = readFileSync(join(__dirname, "../../../styles.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
/** styles.css's token blocks: the rules whose selectors include a bare `:root` or `.dark`. */
const tokenRules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
  .map((m) => ({ selectors: m[1].split(",").map((s) => s.trim()), body: m[2] }))
  .filter((r) => r.selectors.includes(":root") || r.selectors.includes(".dark"));

/** Every token the terminal is drawn with: its palette, its screen's padding and find marks, xterm's IME box. */
const read = new Set<string>();
terminalPalette((n) => (read.add(n), ""), true);
terminalPalette((n) => (read.add(n), ""), false);
const TOKENS = [...read, "--orange-tint", "--surface", "--line"];

const root = document.documentElement;
const styles: HTMLStyleElement[] = [];
function addStyle(text: string) {
  const el = document.createElement("style");
  el.textContent = text;
  document.head.appendChild(el);
  styles.push(el);
}
function pageScheme(dark: boolean) {
  root.classList.toggle("dark", dark);
}

beforeEach(() => addStyle(tokenRules.map((r) => `${r.selectors.join(", ")} {${r.body}}`).join("\n")));

afterEach(() => {
  styles.splice(0).forEach((el) => el.remove());
  root.className = "";
  root.removeAttribute("style");
  localStorage.clear();
});

describe("the terminal's colors", () => {
  it("has each scheme's block of every token it reads scoped for the terminal too", () => {
    for (const name of TOKENS) {
      const defines = new RegExp(`(^|[\\s;])${name}\\s*:`);
      for (const [page, scope] of [[":root", '[data-terminal-scheme="light"]'], [".dark", '[data-terminal-scheme="dark"]']]) {
        const blocks = tokenRules.filter((r) => r.selectors.includes(page) && defines.test(r.body));
        expect(blocks.length, `${page} ${name}`).toBeGreaterThan(0);
        for (const b of blocks) expect(b.selectors, `${page} ${name}`).toContain(scope);
      }
    }
  });

  it("reads the page's tokens under Match page, following its scheme", () => {
    const light = terminalColors("page");
    pageScheme(true);
    const dark = terminalColors("page");
    expect(light.background).toBe("#faf9f5");
    expect(dark.background).toBe("#1f1e1d");
    expect(dark.black).not.toBe(dark.foreground); // a visible black on dark
  });

  it("draws a dark terminal on a light page with the page's dark tokens, and a light one on a dark page with its light ones", () => {
    pageScheme(true);
    const dark = terminalColors("page");
    const lightOnDark = terminalColors("light");
    pageScheme(false);
    const light = terminalColors("page");
    expect(terminalColors("dark")).toEqual(dark);
    expect(lightOnDark).toEqual(light);
    expect(terminalColors("light")).toEqual(light);
  });

  it("marks find matches in the terminal's scheme", () => {
    pageScheme(true);
    const dark = findDecorations();
    pageScheme(false);
    expect(dark).toBeDefined();
    expect(findDecorations()).not.toEqual(dark);
    localStorage.setItem("persona.terminal.appearance", "dark");
    expect(findDecorations()).toEqual(dark);
  });
});
