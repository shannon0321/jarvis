// @vitest-environment jsdom
// The height of a box over the message box: from what it was seen with to what it is, once for each change that gives it another, and never a jump.
// The page is laid out by hand: jsdom has no boxes.
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const motion = vi.hoisted(() => ({ reduced: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: query.includes("reduced-motion") && motion.reduced, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

import { growth } from "./growth";
import { DEPTH } from "./motion";

let runs: { el: Element; frames: Keyframe[]; ms: number; cancelled: boolean; done: () => void }[];
/** How high everything is, and where its upper edge stands. */
let tall: Map<Element, number>, tops: Map<Element, number>;
let chat: HTMLElement, dock: HTMLElement, above: HTMLElement, box: HTMLElement;
let place: ReturnType<typeof growth>;
const heights = (el: Element = box) => runs.filter((run) => run.el === el).map(({ frames }) => frames.map(({ height }) => height));
const margins = () => runs.filter(({ el }) => el === dock).map(({ frames }) => frames.map(({ marginTop }) => marginTop));
const div = (attribute = "") => { const el = document.createElement("div"); if (attribute) el.setAttribute(attribute, ""); return el; };
/** Every movement has come to its end, and the box is painted so. */
const still = async () => {
  runs.forEach(({ done }) => done());
  await vi.waitFor(() => expect(box.classList.contains("ck-grows")).toBe(false));
  place.stands(box);
};
/** The box is there now, or as high as this now. */
const draw = (height: number, shape: string) => { tall.set(box, height); if (!box.isConnected) above.append(box); place.grow(box, shape); };
const leave = () => { box.remove(); place.grow(null, ""); };

beforeEach(() => {
  runs = [];
  motion.reduced = false;
  Element.prototype.animate = function (this: Element, frames, options) {
    let done!: () => void;
    const finished = new Promise<void>((resolve) => { done = resolve; });
    const run = { el: this, frames: frames as Keyframe[], ms: Number((options as KeyframeAnimationOptions).duration), cancelled: false, done };
    runs.push(run);
    return { finished, cancel: () => { run.cancelled = true; } } as unknown as Animation;
  };
  tall = new Map();
  tops = new Map();
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) { return new DOMRect(0, tops.get(this) ?? 0, 700, tall.get(this) ?? 0); });
  for (const name of ["offsetHeight", "clientHeight"] as const) vi.spyOn(HTMLElement.prototype, name, "get").mockImplementation(function (this: HTMLElement) { return tall.get(this) ?? 0; });
  const page = document.body.appendChild(div()), words = div(), composer = div();
  [chat, dock, above, box] = [div("data-chat-scroll"), div("data-chat-dock"), div("data-chat-dock-above"), div("data-decision-dock")];
  words.append(div("data-line"));
  chat.append(words);
  dock.append(above, composer);
  page.append(chat, dock);
  // with nothing in it the room over the message box still has the dock's gap and the room for a ring: 10 px
  tall.set(chat, 500); tall.set(words, 800); tops.set(above, 600); tops.set(composer, 610);
  chat.scrollTop = 300;
  place = growth();
});
afterEach(() => {
  document.body.replaceChildren();
  delete (Element.prototype as Partial<Element>).animate;
  vi.restoreAllMocks();
});

it("comes from nothing under words that are being read, with all it brings along, and goes on from there", async () => {
  place.begin(true);
  draw(240, "one");
  // a least height of its own would hold it open from the start
  expect(runs.map(({ frames }) => frames)).toEqual([[{ height: "0px", minHeight: 0 }, { height: "240px", minHeight: 0 }], [{ marginTop: "-10px" }, { marginTop: "0px" }]]);
  expect([new Set(runs.map(({ ms }) => ms)), box.classList.contains("ck-grows")]).toEqual([new Set([DEPTH.duration]), true]);
  // the next question, then its one folded line, then open again
  for (const [height, shape] of [[300, "two"], [36, "folded"], [300, "two"]] as const) {
    await still();
    draw(height, shape);
  }
  expect([heights().slice(1), margins()]).toEqual([[["240px", "300px"], ["300px", "36px"], ["36px", "300px"]], [["-10px", "0px"]]]);
});

it("goes to nothing with all it brought along, which is given back in the frame it is taken away", async () => {
  place.begin(false);
  draw(240, "one");
  draw(0, "");
  expect([heights(), margins()]).toEqual([[["240px", "0px"]], [["0px", "-10px"]]]);
  const [gap] = runs.filter(({ el }) => el === dock);
  await still();
  expect(gap.cancelled).toBe(false);
  leave();
  expect(gap.cancelled).toBe(true);
});

it("comes again from where it had gone to", () => {
  place.begin(false);
  draw(240, "one");
  draw(0, "");
  // half way out
  tall.set(box, 120);
  place.stands(box);
  dock.style.marginTop = "-5px";
  draw(200, "two");
  expect([heights().at(-1), margins().at(-1)]).toEqual([["120px", "200px"], ["-5px", "0px"]]);
});

it("stands where it waited as the chat was opened, and the next one after it comes", () => {
  place.begin(false);
  draw(240, "one");
  expect(runs).toEqual([]);
  leave();
  draw(200, "two");
  expect(heights()).toEqual([["0px", "200px"]]);
});

it("comes from nothing too where the one before it left without the place being drawn anew", () => {
  place.begin(false);
  draw(240, "one");
  leave();
  draw(240, "one");
  expect(heights()).toEqual([["0px", "240px"]]);
});

it("stands where there are no words yet: there is nothing for it to push up", () => {
  chat.querySelector("[data-line]")!.remove();
  place.begin(true);
  draw(240, "one");
  expect(runs).toEqual([]);
});

it("is simply higher with a line more, and glides on from that height", () => {
  place.begin(false);
  draw(240, "one");
  tall.set(box, 260);
  place.stands(box);
  place.grow(box, "one");
  expect(runs).toEqual([]);
  draw(308, "one with its foot");
  expect(heights()).toEqual([["260px", "308px"]]);
  // beside others in the room it brings a gap only as it comes
  expect(margins()).toEqual([]);
});

it("turns on its way from where it was painted last, and only for another shape", () => {
  place.begin(false);
  draw(240, "one");
  draw(300, "two");
  // half way there
  tall.set(box, 270);
  place.stands(box);
  draw(300, "two");
  expect(heights()).toEqual([["240px", "300px"]]);
  // folded, it is another element: the one that was on its way is gone from the page
  box.remove();
  box = div("data-decision-dock");
  draw(36, "folded");
  expect([runs[0].cancelled, heights()]).toEqual([true, [["270px", "36px"]]]);
  // two changes before the page is painted once are one: it was never seen folded
  draw(300, "two");
  expect(heights().at(-1)).toEqual(["270px", "300px"]);
});

it("is as high as it will be at once where a phone's keyboard changes the window under it, and only what is on its way", async () => {
  const view = new EventTarget();
  vi.stubGlobal("visualViewport", view);
  place.begin(false);
  draw(240, "one");
  draw(300, "two");
  view.dispatchEvent(new Event("resize"));
  await still();
  draw(240, "three");
  await still();
  view.dispatchEvent(new Event("resize"));
  vi.unstubAllGlobals();
  expect(runs.map(({ cancelled }) => cancelled)).toEqual([true, false]);
});

it("keeps the chat at its end while the box is measured, and leaves a reader where they are", () => {
  place.begin(false);
  draw(240, "one");
  Object.defineProperty(chat, "scrollHeight", { value: 800 });
  // lower for a moment the box left the chat more room, and the chat went along
  chat.scrollTop = 300;
  draw(192, "two");
  expect(chat.scrollTop).toBe(800);
  chat.scrollTop = 100;
  draw(240, "three");
  expect(chat.scrollTop).toBe(100);
});

it("takes its place in one step where motion is reduced", () => {
  motion.reduced = true;
  place.begin(true);
  draw(240, "one");
  draw(300, "two");
  expect([runs, box.className]).toEqual([[], ""]);
});

it("follows what comes or goes in it by itself only where it is told to, and from its end once it stands still", async () => {
  place.begin(false);
  draw(240, "one");
  // typed: the box is as high as that at once
  tall.set(box, 260);
  place.stands(box);
  expect(heights()).toEqual([]);
  // a line that has been shown long enough
  tall.set(box, 216);
  place.stands(box, true);
  expect([heights(), margins()]).toEqual([[["260px", "216px"]], []]);
  // on its way it has another height with every frame, and another line that goes waits for the end
  tall.set(box, 230);
  place.stands(box, true);
  expect(heights()).toHaveLength(1);
  runs.forEach(({ done }) => done());
  await vi.waitFor(() => expect(box.classList.contains("ck-grows")).toBe(false));
  tall.set(box, 190);
  place.stands(box, true);
  expect(heights()).toEqual([["260px", "216px"], ["230px", "190px"]]);
});
