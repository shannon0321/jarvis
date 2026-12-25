// @vitest-environment jsdom
// The box an Agent's questions stand in over its message box: it comes, changes and goes with its height gliding, what was in it goes out with
// it, and nothing of it is left. How far it goes and what glides along is cockpit/growth.test.ts.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const motion = vi.hoisted(() => ({ reduced: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: query.includes("reduced-motion") && motion.reduced, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

import { DEPTH } from "../cockpit/motion";
import { GrowingBox } from "./GrowingBox";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement, root: Root, glides: (string | number | null | undefined)[][];
/** `asks`: what stands in it, 200 px high; nothing where nothing is asked. */
const draw = (asks: string) => act(async () => root.render(
  <div><div data-chat-scroll><div><p data-line>words</p></div></div><div data-chat-dock><div data-chat-dock-above><GrowingBox shape={asks}>{asks && <p data-asks>{asks}</p>}</GrowingBox></div><div /></div></div>));
const asks = () => host.querySelector("[data-asks]");
const box = () => asks()?.parentElement;

beforeEach(() => {
  vi.useFakeTimers();
  motion.reduced = false;
  glides = [];
  Element.prototype.animate = function (this: Element, frames) {
    if ((frames as Keyframe[])[0].height !== undefined) glides.push((frames as Keyframe[]).map(({ height }) => height));
    return { finished: new Promise(() => {}), cancel() {} } as unknown as Animation;
  };
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) { return new DOMRect(0, 0, 700, this === box() && this.style.height !== "0px" ? 200 : 0); });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.useRealTimers();
  delete (Element.prototype as Partial<Element>).animate;
});

it("comes from nothing, and goes to nothing with what was in it", async () => {
  await draw("");
  expect(box()).toBeUndefined();
  await draw("Which port?");
  expect(glides).toEqual([["0px", "200px"]]);
  await draw("");
  expect([asks()?.textContent, box()?.hasAttribute("inert")]).toEqual(["Which port?", true]);
  await act(async () => { await vi.advanceTimersByTimeAsync(DEPTH.duration); });
  expect(asks()).toBeNull();
});

it("simply stands with what the chat was opened with, and the one after it comes", async () => {
  await draw("Which port?");
  expect(glides).toEqual([]);
  await draw("");
  await act(async () => { await vi.advanceTimersByTimeAsync(DEPTH.duration); });
  glides = [];
  await draw("Which host?");
  expect(glides).toEqual([["0px", "200px"]]);
});

it("is there again at once for one that comes while the last is on its way out", async () => {
  await draw("Which port?");
  await draw("");
  await draw("Which host?");
  expect([asks()?.textContent, box()?.hasAttribute("inert"), box()?.style.height]).toEqual(["Which host?", false, ""]);
  await act(async () => { await vi.advanceTimersByTimeAsync(DEPTH.duration); });
  expect(asks()).not.toBeNull();
});

it("is there and gone in one step for who asked for less motion", async () => {
  motion.reduced = true;
  await draw("");
  await draw("Which port?");
  await draw("");
  expect([glides, asks()]).toEqual([[], null]);
});

it("glides after a line in it that goes by itself, but gives what is typed, a window and a keyboard their room at once", async () => {
  let look: () => void = () => {}, high = 200;
  vi.stubGlobal("ResizeObserver", class { constructor(told: () => void) { look = told; } observe() {} disconnect() {} });
  await draw("Which port?");
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) { return new DOMRect(0, 0, 700, this === box() ? high : 0); });
  const now = (height: number) => { high = height; look(); return glides.splice(0); };
  expect(now(200)).toEqual([]);
  const field = asks()!.appendChild(document.createElement("textarea"));
  field.focus();
  expect(now(220)).toEqual([]);
  field.blur();
  vi.stubGlobal("innerHeight", window.innerHeight - 300);
  expect(now(180)).toEqual([]);
  expect(now(136)).toEqual([["180px", "136px"]]);
  vi.unstubAllGlobals();
});
