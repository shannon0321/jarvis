// The files that show the butler where the page cannot draw him: the browser's tab, the installed app, a phone's home screen, a
// notification. They are made from his drawing (butler-figure.ts) in his own colours (butler.css), and this test holds them to it, pixel by
// pixel. After a change of either: UPDATE_ICONS=1 npx vitest run src/ui/butler/app-icons.test.ts, then look at public/*.png.
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { deflateSync, inflateSync } from "node:zlib";
import { describe, expect, it } from "vitest";
import html from "../../../index.html?raw";
import adminHtml from "../../../admin/index.html?raw";
import type { Drawing } from "../pixels/drawing";
import { FIGURE, HEADS } from "./butler-figure";

const css = readFileSync(join(__dirname, "butler.css"), "utf8");
const block = (selector: string) => {
  const found = css.split("}").find((rule) => rule.split("{")[0].trim().endsWith(selector) && rule.split("{")[0].trim().split("\n").pop() === selector);
  return Object.fromEntries([...(found?.split("{")[1] ?? "").matchAll(/--px-(\w): (#[0-9a-f]{6})/g)].map((m) => [m[1], m[2]]));
};
const LIGHT = block(":root"), DARK = { ...LIGHT, ...block(".dark") };
const GROUND = /\.butler-ground \{ background: (#[0-9a-f]{6})/.exec(css)![1];

type Picture = { side: number; at: Uint8Array };
const rgb = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));

/** `k` screen pixels to one of the drawing, from (x, y) on. */
function draw({ side, at }: Picture, drawing: Drawing, colours: Record<string, string>, k: number, x: number, y: number) {
  drawing.forEach((row, j) => [...row].forEach((letter, i) => {
    if (letter === ".") return;
    const colour = rgb(colours[letter]);
    for (let v = y + j * k; v < y + (j + 1) * k; v++) for (let u = x + i * k; u < x + (i + 1) * k; u++) at.set([...colour, 255], (v * side + u) * 4);
  }));
}
const blank = (side: number): Picture => ({ side, at: new Uint8Array(side * side * 4) });

/** The head as it is drawn, on nothing. */
function tab(k: number, colours: Record<string, string>, head = HEADS.idle): Picture {
  const picture = blank(16 * k);
  draw(picture, head, colours, k, 0, 0);
  return picture;
}

/** The figure rising from the lower edge of a ground, which is `inset` from the picture's edges and round at its corners by `radius`. */
function icon(side: number, k: number, { inset = 0, radius = 0 } = {}): Picture {
  const picture = blank(side), ground = rgb(GROUND), low = inset + radius, high = side - inset - radius;
  for (let y = inset; y < side - inset; y++) {
    for (let x = inset; x < side - inset; x++) {
      const dx = Math.max(low - (x + 0.5), x + 0.5 - high, 0), dy = Math.max(low - (y + 0.5), y + 0.5 - high, 0);
      const cover = radius && dx && dy ? Math.min(1, Math.max(0, radius - Math.hypot(dx, dy) + 0.5)) : 1;
      if (cover) picture.at.set([...ground, Math.round(cover * 255)], (y * side + x) * 4);
    }
  }
  draw(picture, FIGURE, DARK, k, (side - 24 * k) / 2, side - inset - 24 * k);
  return picture;
}

const FILES: Record<string, Picture> = {
  "tab-16.png": tab(1, LIGHT),
  "tab-32.png": tab(2, LIGHT),
  "tab-dark-16.png": tab(1, DARK),
  "tab-dark-32.png": tab(2, DARK),
  // while something waits for the owner (lib/favicon.ts)
  "tab-letter-16.png": tab(1, LIGHT, HEADS.needs_you),
  "tab-letter-32.png": tab(2, LIGHT, HEADS.needs_you),
  "tab-letter-dark-16.png": tab(1, DARK, HEADS.needs_you),
  "tab-letter-dark-32.png": tab(2, DARK, HEADS.needs_you),
  // the system gives these no shape: a tile of their own, with the room round it that a Mac's icons have
  "app-icon-192.png": icon(192, 5, { inset: 18, radius: 35 }),
  "app-icon-512.png": icon(512, 14, { inset: 48, radius: 94 }),
  // and these it cuts itself, on Android to a circle at the worst, four fifths of the side
  "app-icon-maskable-192.png": icon(192, 6),
  "app-icon-maskable-512.png": icon(512, 17),
  "apple-touch-icon.png": icon(180, 6),
};

const TABLE = Uint32Array.from({ length: 256 }, (_, n) => Array.from({ length: 8 }).reduce<number>((c) => (c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1), n));
const crc = (bytes: Uint8Array) => (bytes.reduce((c, b) => TABLE[(c ^ b) & 255] ^ (c >>> 8), 0xffffffff) ^ 0xffffffff) >>> 0;
const u32 = (n: number) => Buffer.from([n >>> 24, (n >>> 16) & 255, (n >>> 8) & 255, n & 255]);

function png({ side, at }: Picture): Buffer {
  const chunk = (name: string, data: Uint8Array) => {
    const body = Buffer.concat([Buffer.from(name), data]);
    return Buffer.concat([u32(data.length), body, u32(crc(body))]);
  };
  const rows = Buffer.concat(Array.from({ length: side }, (_, y) => Buffer.concat([Buffer.from([0]), at.subarray(y * side * 4, (y + 1) * side * 4)])));
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", Buffer.concat([u32(side), u32(side), Buffer.from([8, 6, 0, 0, 0])])), chunk("IDAT", deflateSync(rows, { level: 9 })), chunk("IEND", new Uint8Array())]);
}

/** Reads back what png() writes. */
function pixels(file: Buffer): Picture {
  const side = file.readUInt32BE(16), data: Buffer[] = [];
  for (let i = 8; i < file.length; i += 12 + file.readUInt32BE(i)) if (file.toString("latin1", i + 4, i + 8) === "IDAT") data.push(file.subarray(i + 8, i + 8 + file.readUInt32BE(i)));
  const rows = inflateSync(Buffer.concat(data)), at = new Uint8Array(side * side * 4);
  for (let y = 0; y < side; y++) at.set(rows.subarray(y * (side * 4 + 1) + 1, (y + 1) * (side * 4 + 1)), y * side * 4);
  return { side, at };
}

describe("the butler's icon files", () => {
  const file = (name: string) => join(__dirname, "../../../public", name);

  it.each(Object.keys(FILES))("%s is his drawing", (name) => {
    if (process.env.UPDATE_ICONS) writeFileSync(file(name), png(FILES[name]));
    const { side, at } = pixels(readFileSync(file(name)));
    expect(side).toBe(FILES[name].side);
    expect(Buffer.compare(at, FILES[name].at), "made from the drawing (see the head of this file)").toBe(0);
  });

  it("the page and the admin page name the tab's for both schemes and both screens", () => {
    for (const page of [html, adminHtml]) {
      const links = [...page.matchAll(/<link rel="icon" href="\/?([\w-]+\.png)" sizes="(\d+)x\2" type="image\/png" media="\(prefers-color-scheme: (\w+)\)"/g)].map((m) => m.slice(1, 4));
      expect(links).toEqual([["tab-16.png", "16", "light"], ["tab-32.png", "32", "light"], ["tab-dark-16.png", "16", "dark"], ["tab-dark-32.png", "32", "dark"]]);
    }
  });

  it.each([["app-icon-maskable-192.png", 6], ["app-icon-maskable-512.png", 17]])("%s keeps face and tie inside the circle a phone may cut", (name, k) => {
    const { side, at } = FILES[name], middle = side / 2;
    const left = (side - 24 * k) / 2, top = side - 24 * k;
    FIGURE.forEach((row, j) => [...row].forEach((letter, i) => {
      if (!"dhoq".includes(letter)) return; // eyes, cheek and tie
      for (const [u, v] of [[0, 0], [k, 0], [0, k], [k, k]]) expect(Math.hypot(left + i * k + u - middle, top + j * k + v - middle), `${letter} at ${i},${j}`).toBeLessThanOrEqual(side * 0.4);
    }));
    expect(at.filter((_, i) => i % 4 === 3).every((a) => a === 255)).toBe(true);
  });
});
