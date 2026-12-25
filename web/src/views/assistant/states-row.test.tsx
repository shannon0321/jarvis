// @vitest-environment jsdom
// The row of the look's five states: one plays at a time. All of them once when the row comes into sight, then the one a pointer or a
// finger comes to, for its time, and nothing goes on by itself.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { FILM_MS } from "../../ui/butler/films";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
vi.mock("../../lib/api", async (original) => ({ ...(await original<typeof import("../../lib/api")>()), api: () => new Promise(() => undefined) }));
const playing = vi.hoisted(() => new Map<string, boolean>());
vi.mock("../../ui/butler/ButlerFilm", () => ({ ButlerFilm: ({ state, playing: on }: { state: string; playing: boolean }) => (playing.set(state, on), <i data-film={state} />) }));
import { PersonaPicker } from "./PersonaPicker";

let host: HTMLDivElement;
let root: Root;
let sight: (seen: boolean) => void;
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(tell: (entries: { isIntersecting: boolean }[]) => void) {
      sight = (seen) => act(() => tell([{ isIntersecting: seen }]));
    }
    observe() {}
    disconnect() {}
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root.render(<PersonaPicker />));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
const on = () => [...playing].filter(([, plays]) => plays).map(([state]) => state);
const after = (ms: number) => act(() => void vi.advanceTimersByTime(ms));
/** React hears enter and leave from the over and out of the page. */
const pointer = (type: "pointerover" | "pointerout", state: string, pointerType: "mouse" | "touch") =>
  act(() => void host.querySelector(`[data-film="${state}"]`)!.dispatchEvent(Object.assign(new MouseEvent(type, { bubbles: true, relatedTarget: document.body }), { pointerType })));

it("plays the five once, one after another, when they come into sight", () => {
  sight(false);
  expect(on()).toEqual([]);
  sight(true);
  for (const state of ["idle", "thinking", "working", "needs_you", "offline"] as const) {
    expect(on()).toEqual([state]);
    after(FILM_MS[state]);
  }
  expect(on()).toEqual([]);
  after(60_000);
  expect(on()).toEqual([]);
});

it("plays the one a pointer comes to instead, and stops as it leaves", () => {
  sight(true);
  pointer("pointerover", "working", "mouse");
  expect(on()).toEqual(["working"]);
  pointer("pointerout", "working", "mouse");
  expect(on()).toEqual([]);
  pointer("pointerover", "thinking", "mouse");
  after(FILM_MS.thinking);
  expect(on()).toEqual([]);
});

it("plays to its end under a finger that has gone already", () => {
  pointer("pointerover", "needs_you", "touch");
  pointer("pointerout", "needs_you", "touch");
  expect(on()).toEqual(["needs_you"]);
  after(FILM_MS.needs_you);
  expect(on()).toEqual([]);
});
