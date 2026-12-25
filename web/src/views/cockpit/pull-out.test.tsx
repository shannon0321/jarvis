// @vitest-environment jsdom
// Words on their way from a task's window to the chat: the copy, the bubble it stands for, and when there is no flight.
// The browser's layout and animations are stand-ins; the real ones are looked at in a browser.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pullOut, useInFlight, useLanding } from "./pull-out";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
let reduced = false;
let boxes: Record<string, [number, number, number, number]>;
let rest: number;
let runs: { target: Element; frames: Keyframe[]; done: () => void }[];
function Bubble({ id }: { id: string }) {
  return <div data-user-bubble data-input={id} style={useInFlight(id) ? { opacity: 0 } : undefined}><div data-hit-target><div data-bubble-text>Hold it</div></div></div>;
}
function Page() {
  return <div data-shell><div data-stage data-landing={useLanding()}><div data-chat-scroll><Bubble id="op" /><Bubble id="other" /></div></div><textarea /></div>;
}
const field = () => host.querySelector("textarea")!;
const bubble = (id = "op") => host.querySelector<HTMLElement>(`[data-input="${id}"]`)!;
const copy = () => document.querySelector<HTMLElement>(".ck-pull");
const landing = () => host.querySelector<HTMLElement>("[data-stage]")!.dataset.landing;
const frame = (n = 1) => act(async () => { for (let i = 0; i < n; i++) await new Promise((r) => requestAnimationFrame(r)); });
const land = () => act(async () => { runs.splice(0).forEach((run) => run.done()); await Promise.resolve(); });

beforeEach(async () => {
  reduced = false;
  runs = [];
  rest = 0;
  boxes = { "data-shell": [0, 0, 1000, 800], "data-stage": [0, 0, 1000, 800], "data-hit-target": [500, 600, 200, 66], "data-bubble-text": [516, 632, 168, 24], textarea: [900, 720, 400, 24] };
  vi.stubGlobal("innerHeight", 800);
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduced-motion") && reduced, addEventListener() {}, removeEventListener() {} }));
  const boxOf = (el: Element) => Object.entries(boxes).find(([name]) => el.hasAttribute(name) || el.localName === name)?.[1] ?? [0, 0, 0, 0];
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) { return new DOMRect(...boxOf(this)); });
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) { return this.hasAttribute("data-stage") ? 1000 : boxOf(this)[2]; });
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return boxOf(this)[3]; });
  vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(() => rest);
  Element.prototype.animate = function (this: Element, frames) {
    let done!: () => void;
    const finished = new Promise<void>((r) => { done = r; });
    runs.push({ target: this, frames: frames as Keyframe[], done });
    return { finished } as unknown as Animation;
  };
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => root.render(<Page />));
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  copy()?.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  delete (Element.prototype as Partial<Element>).animate;
});

it("hides the bubble at once, lifts the words in the frame the copy appears, and shows the bubble as the copy goes", async () => {
  const seen: [boolean, string][] = [];
  const lift = vi.fn(() => seen.push([Boolean(copy()), bubble().style.opacity]));
  let over = false;
  act(() => { void pullOut("op", field(), lift, true).then(() => { over = true; }); });
  expect(landing()).toBe("op");
  expect(bubble().style.opacity).toBe("0");
  expect(bubble("other").style.opacity).toBe("");
  await frame(2);
  expect(seen).toEqual([[true, "0"]]);
  expect(copy()!.getAttribute("aria-hidden")).toBe("true");
  expect(copy()!.textContent).toBe("Hold it");
  // it stands where the bubble is, and starts with its words over the words typed
  expect([copy()!.style.left, copy()!.style.top, copy()!.style.width]).toEqual(["500px", "600px", "200px"]);
  expect(runs.slice(0, 2).map((run) => run.frames[0].transform)).toEqual(["translateX(384px)", "translateY(88px)"]);
  expect([...new Set(runs.flatMap((run) => run.frames.flatMap((f) => Object.keys(f))))].filter((name) => name !== "offset").sort()).toEqual(["opacity", "transform"]);
  await land();
  expect(over).toBe(true);
  expect(copy()).toBeNull();
  expect(bubble().style.opacity).toBe("");
  expect(landing()).toBeUndefined();
  expect(lift).toHaveBeenCalledOnce();
});

it("tells the window which way the words go, so that it leaves the other way", async () => {
  const lift = vi.fn();
  act(() => { void pullOut("op", field(), lift, true); });
  await frame(2);
  expect(lift).toHaveBeenLastCalledWith(false);
  await land();
  boxes.textarea = [228, 720, 400, 24];
  act(() => { void pullOut("other", field(), lift, true); });
  await frame(2);
  expect(lift).toHaveBeenLastCalledWith(true);
  expect(runs.find((run) => run.target === copy())!.frames[0].transform).toBe("translateX(-288px)");
  await land();
});

it("aims at where the bubble will be with the chat at its end and the page back at full size", async () => {
  rest = 150;
  boxes["data-stage"] = [10, 20, 980, 784];
  boxes["data-hit-target"] = [500, 706.4, 196, 64.68];
  await act(async () => { void pullOut("op", field(), () => {}, true); });
  await frame(2);
  expect(parseFloat(copy()!.style.left)).toBeCloseTo(500, 5);
  expect(parseFloat(copy()!.style.top)).toBeCloseTo(700.408 - 150, 2);
  await land();
});

it("bends towards where the bubble goes meanwhile, so nothing is left to hop once it lands", async () => {
  act(() => { void pullOut("op", field(), () => {}, true); });
  await frame(2);
  const turns = () => runs.filter((run) => run.target === copy() && run.frames.length === 1).map((run) => run.frames[0]);
  expect(turns()).toEqual([]);
  // a reply comes under it, then a second line of it
  boxes["data-hit-target"] = [500, 546, 200, 66];
  await frame(2);
  boxes["data-hit-target"] = [500, 522, 200, 66];
  await frame(3);
  expect(turns()).toEqual([{ translate: "0 -54px" }, { translate: "0 -78px" }]);
  await land();
  const settled = runs.length;
  await frame(2);
  expect(runs).toHaveLength(settled);
});

it("waits for a bubble that a long chat draws out of sight first", async () => {
  const placed = boxes["data-hit-target"];
  boxes["data-hit-target"] = [500, -700, 200, 66];
  const lift = vi.fn();
  act(() => { void pullOut("op", field(), lift, true); });
  await frame(3);
  expect(lift).not.toHaveBeenCalled();
  expect(bubble().style.opacity).toBe("0");
  boxes["data-hit-target"] = placed;
  await frame(2);
  expect(lift).toHaveBeenCalledOnce();
  expect(copy()!.style.top).toBe("600px");
  await land();
});

it.each<[string, () => boolean]>([
  ["on a phone", () => false],
  ["under reduced motion", () => (reduced = true)],
  ["for a bubble taller than half the window", () => { boxes["data-hit-target"] = [500, 100, 200, 420]; return true; }],
  ["for a bubble that would not be on screen", () => { boxes["data-hit-target"] = [500, 780, 200, 66]; return true; }],
  ["for a message the chat does not draw", () => { bubble().remove(); return true; }],
  ["from a window left meanwhile", () => { queueMicrotask(() => field().remove()); return true; }],
])("does not fly %s: the window closes and the message is there", async (_, given) => {
  const fly = given();
  const lift = vi.fn();
  let over = false;
  act(() => { void pullOut("op", field(), lift, fly).then(() => { over = true; }); });
  await frame(12);
  expect(lift).toHaveBeenCalledOnce();
  expect(over).toBe(true);
  expect(copy()).toBeNull();
  expect(landing()).toBeUndefined();
  expect(host.querySelector<HTMLElement>('[data-input="op"]')?.style.opacity ?? "").toBe("");
});
