// @vitest-environment jsdom
// The strip of a turn's pictures: the row that scrolls keeps room for its tiles' focus rings and gives it back, a tile
// focused from the keyboard comes whole into it, and only a tile wide enough for its name shows it over the picture.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { TurnImage } from "../../lib/turn-images";
import { TurnImages } from "./TurnImages";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

/** A picture of this shape, on addresses of its own. */
const picture = (name: string, width = 100, height = 100): TurnImage => ({ key: name, path: `/tmp/${name}`, label: name, source: "screenshot", width, height });
const square = picture("square.png"), wide = picture("wide.png", 1600, 900);

let host: HTMLDivElement, root: Root;
beforeEach(() => {
  vi.stubGlobal("fetch", async () => new Response("{}"));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const draw = (images: TurnImage[], tileHeight?: number) => act(() => root.render(<TurnImages images={images} mid="box" sid="main" tileHeight={tileHeight} />));
const row = () => host.querySelector<HTMLElement>("[data-turn-images] > div")!;
const tiles = () => [...row().querySelectorAll("button")];
/** Whether each tile has its name over the picture. */
const named = () => tiles().map((tile) => [...tile.querySelectorAll("span")].some((span) => span.textContent === tile.getAttribute("aria-label")));

it("keeps room for its tiles' focus rings on every side of the row that scrolls, and gives it back", () => {
  for (const [images, tileHeight, tile] of [[[square], undefined, 88], [[square, wide], undefined, 60], [[square, wide], 44, 44]] as const) {
    draw([...images], tileHeight);
    // 4 px around the tiles (p-ring), taken back out of the flow (-m-ring), and what a tile is scrolled to clears the fades
    expect(row().className.split(" ")).toEqual(expect.arrayContaining(["overflow-x-auto", "p-ring", "-m-ring", "scroll-px-12"]));
    expect([row().style.height, tiles()[0].style.height]).toEqual([`${tile + 8}px`, `${tile}px`]);
  }
});

it("names a tile over its picture only where it is as wide as a turn's tiles are high", () => {
  // the card's small tiles: a square one would cut its name to two letters over half the picture
  draw([square, wide], 44);
  expect([tiles().map((tile) => tile.style.width), named()]).toEqual([["44px", "78px"], [false, true]]);
  draw([square, wide]);
  expect(named()).toEqual([true, true]);
  // without it the name is still on the tile's line: name, what it came from, size
  draw([square, wide], 44);
  expect(tiles()[0].title).toBe(["square.png", t("chat-turnimages.source_screenshot"), "100 × 100"].join(" · "));
});

it("brings a tile focused from the keyboard whole into the row, and leaves it where it is on a click", () => {
  draw([square, wide]);
  const tile = tiles()[1], matches = tile.matches.bind(tile), scrolled = vi.fn();
  let keyboard = true;
  tile.matches = ((selector: string) => (selector === ":focus-visible" ? keyboard : matches(selector))) as typeof tile.matches;
  tile.scrollIntoView = scrolled;
  act(() => tile.focus());
  expect(scrolled.mock.calls).toEqual([[{ block: "nearest" }]]);
  keyboard = false;
  act(() => tile.blur());
  act(() => tile.focus());
  expect(scrolled).toHaveBeenCalledTimes(1);
});
