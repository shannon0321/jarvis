// @vitest-environment jsdom
// A film jumps from picture to picture by whole pictures, on the compositor (a transform in steps, no frame between two places), and
// stands on its first picture while it does not play and for whoever asked for less motion.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PixelFilm, type Film } from "./PixelFilm";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const film: Film = { pictures: [["a"], ["b"], ["c"]], cuts: [[0, 1], [250, 2], [500, 0]], round: 1000, loop: true };
type Started = { keyframes: Keyframe[]; options: KeyframeAnimationOptions; startTime: number | null; cancel: ReturnType<typeof vi.fn> };
let started: Started[] = [];
// lib/viewport.ts keeps one list for a query, so this one answers with what holds now
let reduce = false;
const asked = new Set<() => void>();
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  started = [];
  reduce = false;
  vi.stubGlobal("matchMedia", (query: string) => ({
    get matches() {
      return query.includes("reduce") && reduce;
    },
    addEventListener: (_: string, changed: () => void) => asked.add(changed),
    removeEventListener: (_: string, changed: () => void) => asked.delete(changed),
  }));
  Element.prototype.animate = function (keyframes: Keyframe[], options: KeyframeAnimationOptions) {
    const animation = { keyframes, options, startTime: null, cancel: vi.fn() };
    started.push(animation);
    return animation as unknown as Animation;
  } as Element["animate"];
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  delete (Element.prototype as Partial<Element>).animate;
  vi.unstubAllGlobals();
});
const show = (props: Partial<Parameters<typeof PixelFilm>[0]> = {}) => act(() => root.render(<PixelFilm film={film} room={30} playing {...props} />));
const running = () => started.filter((a) => !a.cancel.mock.calls.length);

describe("a film of drawings", () => {
  it("cuts from picture to picture and holds each one, over and over", () => {
    show();
    const [{ keyframes, options }] = running();
    expect(keyframes.map((k) => [k.offset, k.transform])).toEqual([[0, "translateX(-60px)"], [0.25, "translateX(-120px)"], [0.5, "translateX(0px)"], [1, "translateX(0px)"]]);
    expect(keyframes.every((k) => k.easing === "step-end")).toBe(true);
    expect(options).toEqual({ duration: 1000, iterations: Infinity });
    // three pictures side by side, a pixel (30 px here) between them, behind a window as wide as one
    expect(host.querySelector("svg")!.getAttribute("width")).toBe("150");
    expect(host.querySelector("span")!.style.width).toBe("30px");
  });

  it("goes by the page's clock when it is told to, and one that plays once never does", () => {
    show({ inStep: true });
    expect(running()[0].startTime).toBe(0);
    show({ inStep: true, film: { ...film, loop: false } });
    expect(running()).toHaveLength(1);
    expect(running()[0]).toMatchObject({ startTime: null, options: { duration: 1000, iterations: 1 } });
  });

  it("stands on its first picture while it does not play, and for whoever asks for less motion, at once", () => {
    show({ playing: false });
    expect(started).toEqual([]);
    show();
    expect(running()).toHaveLength(1);
    reduce = true;
    act(() => asked.forEach((changed) => changed()));
    expect(running()).toEqual([]);
    show({ film: { ...film } });
    expect(running()).toEqual([]);
    expect(host.querySelector("svg")!.style.transform).toBe("");
  });

  it("starts nothing for a film of one picture, and stops when it goes", () => {
    show({ film: { ...film, pictures: [["a"]], cuts: [[0, 0]] } });
    expect(started).toEqual([]);
    show();
    show({ playing: false });
    expect(running()).toEqual([]);
  });
});
