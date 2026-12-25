// @vitest-environment jsdom
// The butler of the first screen: his small head moves while Main thinks or works, by the page's clock and on the compositor. It stands in
// every other state, for whoever asked for less motion, and where he is large (his own page has films for that).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { BEAT } from "../../lib/busy-motion";
import { PERSONA_STATES, type PersonaState } from "../../lib/persona";
import { Butler } from "./Butler";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
type Started = { of: Element; keyframes: Keyframe[]; options: KeyframeAnimationOptions; startTime: number | null; over: boolean };
let started: Started[] = [];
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
  Element.prototype.animate = function (this: Element, keyframes: Keyframe[], options: KeyframeAnimationOptions) {
    const animation: Started = { of: this, keyframes, options, startTime: null, over: false };
    started.push(animation);
    return Object.assign(animation, { cancel: () => { animation.over = true; } }) as unknown as Animation;
  } as Element["animate"];
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  delete (Element.prototype as Partial<Element>).animate;
  vi.unstubAllGlobals();
});
const show = (state: PersonaState, size = 32) => act(() => root.render(<Butler size={size} state={state} />));
const running = () => started.filter((a) => !a.over);

it("changes what he does with the state, one film at a time", () => {
  const moves = PERSONA_STATES.map(({ id }) => (show(id), [id, running().length]));
  expect(moves).toEqual([["idle", 0], ["thinking", 1], ["working", 1], ["needs_you", 0], ["offline", 0]]);
  expect(host.querySelector("[data-state]")!.getAttribute("data-state")).toBe("offline");
});

it.each(["thinking", "working"] as const)("%s: round after round with every other mark of work, by transforms in steps alone", (state) => {
  show(state);
  const [{ of, keyframes, options, startTime }] = running();
  expect(of).toBe(host.querySelector("svg"));
  expect(options).toEqual({ duration: BEAT, iterations: Infinity });
  expect(startTime).toBe(0);
  expect(new Set(keyframes.flatMap((k) => Object.keys(k)))).toEqual(new Set(["offset", "transform", "easing"]));
  expect(new Set(keyframes.map((k) => k.easing))).toEqual(new Set(["step-end"]));
  expect(new Set(keyframes.map((k) => k.transform)).size).toBeGreaterThanOrEqual(3);
});

it("stands where less motion is asked for, on the picture that tells the state, and moves again after it", () => {
  reduce = true;
  act(() => asked.forEach((changed) => changed()));
  show("working");
  expect(started).toEqual([]);
  reduce = false;
  act(() => asked.forEach((changed) => changed()));
  expect(running()).toHaveLength(1);
});

it("stands where he is large", () => {
  show("working", 72);
  expect(started).toEqual([]);
  expect(host.querySelector("[data-state]")!.getAttribute("data-state")).toBe("idle");
});
