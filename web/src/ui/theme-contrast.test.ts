/// <reference types="node" />
import { readFileSync } from "node:fs";
import { describe, expect, it, vi } from "vitest";
vi.mock("../styles.css?raw", () => ({ default: "" }));
import { COLORS } from "../lib/extension-ui-v6";

// WCAG contrast of two #rrggbb (or #rgb) colors, for the tests that keep the page's palette readable.
const MIN_ROLE_CONTRAST = 3;

function rgb(hex: string): number[] {
  const s = hex.length === 4 ? hex.slice(1).split("").map((x) => x + x).join("") : hex.slice(1);
  return [0, 2, 4].map((i) => parseInt(s.slice(i, i + 2), 16));
}
function luminance(hex: string): number {
  return rgb(hex).map((c) => c / 255).map((v) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
    .reduce((n, c, i) => n + c * [0.2126, 0.7152, 0.0722][i], 0);
}
function contrast(a: string, b: string): number {
  const x = luminance(a), y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

// The default palette's text tokens must stay readable as small text (WCAG AA 4.5:1) on every background token
// (#2804).
const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
const BACKGROUNDS = ["page", "canvas", "surface", "inset", "hover", "hover-2", "field", "card", "plate", "side-well", "side-hover", "side-on"];
const TEXT = ["ink", "ink-2", "ink-3", "accent-ink", "attention", "green", "orange", "red", "ai", "source-terminal", "source-desktop"];

// `color-mix(in srgb, a (1 - p), b p)`, as the browser paints it.
const channels = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
const toHex = (c: number[]) => `#${c.map((v) => Math.round(v).toString(16).padStart(2, "0")).join("")}`;
function mix(a: string, b: string, p: number): string {
  const y = channels(b);
  return toHex(channels(a).map((v, i) => v * (1 - p) + y[i] * p));
}
function tokens(scheme: "light" | "dark"): Record<string, string> {
  const block = (scheme === "light" ? /:root\s*\{([^}]+)\}/ : /\.dark\s*\{([^}]+)\}/).exec(css)?.[1] ?? "";
  return Object.fromEntries([...block.matchAll(/--([\w-]+):\s*(#[0-9a-f]{3,8})\s*;/gi)].map((m) => [m[1], m[2]]));
}

it("tells the browser which scheme its own controls are in, whatever the system's is", () => {
  const block = (selector: RegExp) => new RegExp(selector.source + "\\s*\\{([^}]+)\\}").exec(css)![1];
  expect(block(/:root/)).toMatch(/^\s*color-scheme:\s*light;/);
  expect(block(/\.dark/)).toMatch(/^\s*color-scheme:\s*dark;/);
});

it("tells a goal's parts apart by colour: over is green, at work blue, yours amber, failed red", () => {
  const cockpit = readFileSync(new URL("../views/cockpit/cockpit.css", import.meta.url), "utf8");
  const colour = (part = "") => new RegExp(`\\.ck-parts > i${part && `\\[data-part="${part}"\\]`} \\{[^}]*background: var\\(--([\\w-]+)\\)`).exec(cockpit)?.[1];
  expect([colour(), colour("live"), colour("needs"), colour("failed")]).toEqual(["hue-green", "status-working", "amber", "red"]);
});

describe("default palette contrast", () => {
  for (const scheme of ["light", "dark"] as const) {
    const t = tokens(scheme);
    it(`${scheme}: text tokens reach 4.5:1 on every background`, () => {
      const short = TEXT.flatMap((fg) => BACKGROUNDS.map((bg) => {
        expect(t[fg], `--${fg}`).toMatch(/^#[0-9a-f]{6}$/i);
        expect(t[bg], `--${bg}`).toMatch(/^#[0-9a-f]{3,6}$/i);
        const ratio = contrast(t[fg], t[bg]);
        return ratio < 4.5 ? `--${fg} on --${bg}: ${ratio.toFixed(2)}` : "";
      })).filter(Boolean);
      expect(short).toEqual([]);
    });
    // a person's circle is on their hue (ui/faces.css), and their two letters on it are white
    it(`${scheme}: a person's letters read on every hue's circle`, () => {
      const faces = readFileSync(new URL("./faces.css", import.meta.url), "utf8");
      const share = Number(new RegExp(`^${scheme === "dark" ? "\\.dark " : ""}\\.person-avatar \\{[^}]*var\\(--who\\) (\\d+)%`, "m").exec(faces)![1]) / 100;
      const hues = new RegExp(`^${scheme === "light" ? ":root" : "\\.dark"} \\{ (--hue-red[^}]+)\\}`, "m").exec(css)![1];
      const short = ["red", "orange", "amber", "green", "teal", "blue", "purple", "pink", "gray"].flatMap((hue) => {
        const ratio = contrast("#ffffff", mix(new RegExp(`--hue-${hue}: (#[0-9a-f]{6})`).exec(hues)![1], "#000000", 1 - share));
        return ratio < 4.5 ? [`--hue-${hue}: ${ratio.toFixed(2)}`] : [];
      });
      expect(short).toEqual([]);
    });
    // the owner, 2026-12-25: back to the black and grey of before, a brown ground and an orange open row are ugly
    it(`${scheme}: no ground has a hue of its own, the entry that is open neither`, () => {
      const most = scheme === "light" ? 13 : 4;
      for (const bg of [...BACKGROUNDS, "accent-tint"]) { const [r, g, b] = channels(t[bg]); expect(Math.max(r, g, b) - Math.min(r, g, b), `--${bg} ${t[bg]}`).toBeLessThanOrEqual(most); }
    });
    it(`${scheme}: a button's and a thumb's faces keep their words at 4.5:1, and in dark stand above their card`, () => {
      for (const face of ["btn-bg", "btn-bg-hover", "btn-bg-active", "seg-thumb-bg"]) expect(contrast(t.ink, t[face]), `--ink on --${face}`).toBeGreaterThanOrEqual(4.5);
      // the primary button writes in --page on --ink, and on the two steps it answers a press with
      for (const face of ["ink", "ink-hover", "ink-active"]) expect(contrast(t.page, t[face]), `--page on --${face}`).toBeGreaterThanOrEqual(4.5);
      if (scheme === "dark") for (const face of ["btn-bg", "seg-thumb-bg"]) expect(luminance(t[face]), `--${face} above --surface`).toBeGreaterThan(luminance(t.surface));
    });
    it(`${scheme}: on the card and the plate, the ring is a line, the seal and a dock's number read`, () => {
      for (const bg of ["card", "plate"]) expect(contrast(t.accent, t[bg]), `ring on --${bg}`).toBeGreaterThanOrEqual(MIN_ROLE_CONTRAST);
      expect(contrast(t.seal, t.plate)).toBeGreaterThanOrEqual(4.5);
      expect(contrast(t.canvas, t.badge)).toBeGreaterThanOrEqual(4.5);
      // the tray's one colour is a dot, a line and the disc under a tick; the open question's piece of the line and the ring of the keyboard are grey
      for (const mark of ["accent", "ink-2", "ink-3"]) expect(contrast(t[mark], t.card), `--${mark} in the tray`).toBeGreaterThanOrEqual(3);
      expect(contrast(t["ink-3"], t.field), "recommended").toBeGreaterThanOrEqual(4.5);
    });
    // ruled 2026-12-25: red says that an answer did not go through, or that a choice destroys, in the tray too
    it(`${scheme}: whatever a card brings into the tray is drawn in grey or the theme's orange, but what failed or destroys is red`, () => {
      const cockpit = readFileSync(new URL("../views/cockpit/cockpit.css", import.meta.url), "utf8");
      const own = /\.ck-tray \{([^}]*)\}/.exec(cockpit)![1];
      const role = (name: string) => new RegExp(`--${name}: ([^;]+);`).exec(own)?.[1];
      expect(role("amber")).toBe("var(--accent)");
      for (const name of ["green", "orange", "attention", "accent-ink", "red-tint", "green-tint", "orange-tint", "accent-tint", "danger-wash"]) expect(role(name), name).toMatch(/^var\(--(?:ink|ink-2|ink-3|field)\)$/);
      expect([role("red"), role("danger-fill")]).toEqual([undefined, undefined]);
      // a chosen answer's tick is the tray's orange, unless the choice destroys
      expect(cockpit).toContain("> [data-choice-mark][data-danger] { background: var(--danger-fill); color: white; }");
      expect(own).not.toMatch(/#(?!000\b)[0-9a-f]{3,8}/i);
    });
    it(`${scheme}: semantic tints are pale while error and selection fills stay neutral`, () => {
      const expected = scheme === "light"
        ? { green: "#e8f3ec", orange: "#fbf0e6", ai: "#f2effb" }
        : { green: "#3dbb7224", orange: "#d9775724", ai: "#9c94ff24" };
      for (const [role, value] of Object.entries(expected)) expect(t[`${role}-tint`]).toBe(value);
      expect(t["red-tint"]).toBe(t.inset);
      expect(t["accent-tint"]).toBe(t["hover-2"]);
      expect(contrast(t["danger-fill"], "#ffffff")).toBeGreaterThanOrEqual(4.5);
      expect(contrast(t["accent-ink"], t.surface)).toBeGreaterThanOrEqual(4.5);
    });
    it(`${scheme}: neutral and user bubbles keep body, quote, attachment and focus contrast at 4.5:1`, () => {
      for (const token of ["neutral-bubble", "user-bubble"]) {
        const bubble = [...css.matchAll(new RegExp(`--${token}:\\s*(#[0-9a-f]{6})`, "gi"))][scheme === "light" ? 0 : 1]?.[1] ?? "";
        expect(bubble).toMatch(/^#[0-9a-f]{6}$/i);
        if (token === "user-bubble") expect(bubble).toBe(scheme === "light" ? "#f0eee6" : "#30302e");
        for (const role of ["ink", "ink-2", "ink-3"]) {
          // The dark blue bubble locally strengthens muted labels without changing page text.
          const fg = token === "user-bubble" && scheme === "dark" && role === "ink-3" ? t["ink-2"] : t[role];
          expect(contrast(fg, bubble), `${role} on ${token}`).toBeGreaterThanOrEqual(4.5);
        }
        if (token === "user-bubble") expect(contrast(t.ink, bubble)).toBeGreaterThanOrEqual(4.5);
      }
      expect(css).toContain(".dark .bg-user-bubble { --ink-3: var(--ink-2); }");
      // the focus ring in your own bubble is --ink: the colour token the one focus rule reads (styles.css)
      expect(css).toContain(".bg-user-bubble :is(button, a, summary):focus-visible { --focus-ring-color: var(--ink); --tw-ring-color: var(--ink); }");
      expect(css).toContain("outline: var(--focus-ring-width) solid var(--focus-ring-color, var(--accent));");
    });
    it(`${scheme}: the task a message is about reads at 4.7:1 in the bubble, also under the pointer`, () => {
      const bubble = [...css.matchAll(/--user-bubble:\s*(#[0-9a-f]{6})/gi)][scheme === "light" ? 0 : 1][1];
      const ink = scheme === "light" ? t["ink-3"] : t["ink-2"];
      expect(contrast(ink, bubble)).toBeGreaterThanOrEqual(4.7);
      expect(contrast(t.ink, mix(bubble, t.ink, 0.06))).toBeGreaterThanOrEqual(4.7);
      const cockpit = readFileSync(new URL("../views/cockpit/cockpit.css", import.meta.url), "utf8");
      expect(cockpit).toContain("button.ck-ref:hover { background: color-mix(in srgb, var(--ink) 6%, transparent); color: var(--ink); }");
    });
    it(`${scheme}: --danger-wash (red at 12%) keeps --ink readable on the canvas and the tray's surface (words on it are --ink; --red only colours icons)`, () => {
      expect(css).toContain("--danger-wash: color-mix(in srgb, var(--red) 12%, transparent)");
      const over = (full: string) => {
        const bg = full.length === 4 ? `#${[...full.slice(1)].map((c) => c + c).join("")}` : full;
        const [r, g, b] = [1, 3, 5].map((i) => Math.round(parseInt(t.red.slice(i, i + 2), 16) * 0.12 + parseInt(bg.slice(i, i + 2), 16) * 0.88));
        return `#${[r, g, b].map((v) => v.toString(16).padStart(2, "0")).join("")}`;
      };
      for (const bg of ["canvas", "surface"]) expect(contrast(t.ink, over(t[bg])), `ink on the wash over ${bg}`).toBeGreaterThanOrEqual(4.5);
    });
    it(`${scheme}: inline code's ink (--ink and --ink-2 mixed, #9477) reads on every background, between the two`, () => {
      expect(css).toContain("color: color-mix(in srgb, var(--ink) 55%, var(--ink-2))");
      const ink = mix(t.ink, t["ink-2"], 0.45);
      for (const bg of BACKGROUNDS) expect(contrast(ink, t[bg]), `on --${bg}`).toBeGreaterThanOrEqual(4.5);
      expect(contrast(ink, t.surface)).toBeLessThan(contrast(t.ink, t.surface));
      expect(contrast(ink, t.surface)).toBeGreaterThan(contrast(t["ink-2"], t.surface));
    });
    // A named color (--hue-*) drawn as a sidebar page's icon (an extension's nav_page may name any of them) lies on the
    // sidebar's --canvas, and on --hover under the pointer; the open page's icon is --ink on --hover-2. An icon is a graphic, so 3:1.
    const hueOf = (name: string) => [...css.matchAll(new RegExp(`--hue-${name}:\\s*(#[0-9a-f]{6})\\b`, "gi"))][scheme === "light" ? 0 : 1]?.[1] ?? "";
    it(`${scheme}: every named color reads at 3:1 as a sidebar page's icon on the canvas and the hover fill`, () => {
      const short = COLORS.flatMap((name) => ["canvas", "hover"].map((bg) => {
        expect(hueOf(name), `--hue-${name}`).toMatch(/^#[0-9a-f]{6}$/i);
        const ratio = contrast(hueOf(name), t[bg]);
        return ratio < MIN_ROLE_CONTRAST ? `--hue-${name} on --${bg}: ${ratio.toFixed(2)}` : "";
      })).filter(Boolean);
      expect(short).toEqual([]);
      expect(contrast(t.ink, t["hover-2"])).toBeGreaterThanOrEqual(4.5);
    });
    it(`${scheme}: --status-working uses --hue-blue and stays clearly distinct from warm attention/red on every surface`, () => {
      expect(css).toContain("--status-working: var(--hue-blue);");
      const working = hueOf("blue");
      expect(working).toMatch(/^#[0-9a-f]{6}$/i);
      // 6-9px status dots/arcs need >= 3:1 non-text contrast on every surface, and >= 4.5:1 on primary reading surfaces.
      for (const bg of BACKGROUNDS) {
        expect(contrast(working, t[bg]), `--status-working on --${bg}`).toBeGreaterThanOrEqual(MIN_ROLE_CONTRAST);
      }
      for (const bg of ["page", "canvas", "surface", "inset", "field"] as const) {
        expect(contrast(working, t[bg]), `--status-working on --${bg}`).toBeGreaterThanOrEqual(4.5);
      }
      const waiting = mix(working, t["ink-3"], 0.45);
      for (const bg of BACKGROUNDS) {
        expect(contrast(waiting, t[bg]), `--status-waiting on --${bg}`).toBeGreaterThanOrEqual(4.5);
      }
      // Cool blue channel dominates red so working is unmistakable from warm attention/red.
      const [wr, , wb] = channels(working);
      const [ar, , ab] = channels(t.attention);
      const [rr, , rb] = channels(t.red);
      expect(wb).toBeGreaterThan(wr);
      expect(ar).toBeGreaterThan(ab);
      expect(rr).toBeGreaterThan(rb);
    });
    it(`${scheme}: what waits for the owner has one amber on every page, and it reads as a mark on every surface`, () => {
      expect(css).toContain("--status-needs: var(--amber);");
      for (const bg of BACKGROUNDS) expect(contrast(t.amber, t[bg]), `--amber on --${bg}`).toBeGreaterThanOrEqual(MIN_ROLE_CONTRAST);
    });
    it(`${scheme}: --ink-3 stays a step quieter than --ink-2, far enough apart to tell them apart`, () => {
      expect(contrast(t["ink-3"], t.surface)).toBeLessThan(contrast(t["ink-2"], t.surface));
      expect(contrast(t["ink-2"], t["ink-3"])).toBeGreaterThanOrEqual(1.5);
    });
  }
});
