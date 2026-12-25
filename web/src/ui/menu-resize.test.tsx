// @vitest-environment jsdom
// An open menu is placed again when the window or the visual viewport resizes, so it never keeps stale coordinates.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// jsdom has no matchMedia (useMedia reads it); `media.narrow` turns on the phone-width query a test needs
const media = vi.hoisted(() => {
  const state = { narrow: false };
  window.matchMedia ??= ((query: string) => ({
    get matches() {
      return state.narrow && query === "(max-width: 1023px)";
    },
    media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
  return state;
});
import { Menu } from "./atoms/Menu";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const WIDTH = 208;
let host: HTMLDivElement;
let root: Root;
let anchor: HTMLButtonElement;
const startWidth = window.innerWidth;
const startHeight = window.innerHeight;
const jsdomOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight")!;

function setInnerWidth(w: number) {
  Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: w });
}
function setInnerHeight(h: number) {
  Object.defineProperty(window, "innerHeight", { configurable: true, writable: true, value: h });
}

beforeEach(() => {
  setInnerWidth(1024);
  host = document.createElement("div");
  document.body.append(host);
  anchor = document.createElement("button");
  document.body.append(anchor);
  anchor.getBoundingClientRect = () => ({ left: 960, right: 1000, top: 40, bottom: 64, width: 40, height: 24, x: 960, y: 40, toJSON: () => ({}) });
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  anchor.remove();
  setInnerWidth(startWidth);
  setInnerHeight(startHeight);
  media.narrow = false;
  delete (window as { visualViewport?: unknown }).visualViewport;
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", jsdomOffsetHeight);
  vi.restoreAllMocks();
});

const panel = () => document.querySelector<HTMLElement>("[data-menu]")!;
const render = () =>
  act(() => root.render(<Menu anchor={anchor} align="right" width={WIDTH} onClose={() => {}} items={[{ key: "a", label: "Alpha", onSelect: () => {} }]} />));

describe("Menu placement on resize", () => {
  it("moves inside a narrowed window and unregisters the resize handler on close", () => {
    const add = vi.spyOn(window, "addEventListener");
    const remove = vi.spyOn(window, "removeEventListener");
    render();
    expect(panel().style.left).toBe(`${1000 - WIDTH}px`);
    setInnerWidth(400);
    act(() => window.dispatchEvent(new Event("resize")));
    expect(parseFloat(panel().style.left)).toBeLessThanOrEqual(400 - WIDTH - 8);
    const resize = add.mock.calls.find(([type]) => type === "resize")!;
    act(() => root.render(null));
    expect(remove.mock.calls.some(([type, listener]) => type === "resize" && listener === resize[1])).toBe(true);
  });
});

// A phone: a visual viewport jsdom lacks, and a menu whose height honors its inline max-height the way a browser's does.
const NATURAL = 450;
function phone() {
  media.narrow = true;
  setInnerHeight(800);
  const vv = Object.assign(new EventTarget(), { height: 800, offsetTop: 0, scale: 1 });
  Object.defineProperty(window, "visualViewport", { configurable: true, value: vv });
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get(this: HTMLElement) {
      if (!this.hasAttribute("data-menu")) return 0;
      const caps = [...this.style.maxHeight.matchAll(/(\d+(?:\.\d+)?)px/g)].map((m) => parseFloat(m[1]));
      return Math.min(NATURAL, ...caps);
    },
  });
  anchor.getBoundingClientRect = () => ({ left: 960, right: 1000, top: 376, bottom: 400, width: 40, height: 24, x: 960, y: 376, toJSON: () => ({}) });
  return vv;
}
const keyboard = (vv: EventTarget & { height: number }, height: number) => {
  vv.height = height;
  act(() => vv.dispatchEvent(new Event("resize")));
};

describe("Menu placement on a visual viewport resize (a phone keyboard)", () => {
  it("fits above the keyboard and recovers its full height when the keyboard closes", () => {
    const vv = phone();
    render();
    expect(panel().style.maxHeight).toBe("");
    keyboard(vv, 300); // only the visual viewport changes: window 'resize' does not fire
    expect(panel().style.top).toBe("8px");
    expect(panel().style.maxHeight).toContain("284px");
    keyboard(vv, 800);
    expect(panel().style.maxHeight).toBe("");
    expect(parseFloat(panel().style.top) + NATURAL).toBeLessThanOrEqual(800 - 8);
  });
});

// #5584: rows that wrap are taller in a narrower panel. Without a width yet the panel is as wide as its text, so a menu
// measured that way above its anchor came out too short and its bottom covered the chip that opened it.
describe("Menu placement with wrapping rows", () => {
  it("measures its height at the width it will have, so a menu above its anchor ends above it", () => {
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
      configurable: true,
      get(this: HTMLElement) {
        if (!this.hasAttribute("data-menu")) return 0;
        return this.style.width === `${WIDTH}px` ? 240 : 120; // wrapped at its width, one line each without one
      },
    });
    anchor.getBoundingClientRect = () => ({ left: 400, right: 440, top: 600, bottom: 624, width: 40, height: 24, x: 400, y: 600, toJSON: () => ({}) });
    act(() => root.render(<Menu anchor={anchor} side="top" width={WIDTH} onClose={() => {}} items={[{ key: "a", label: "Alpha", detail: "A sentence that wraps", onSelect: () => {} }]} />));
    expect(panel().style.top).toBe(`${600 - 240 - 6}px`);
  });
});
