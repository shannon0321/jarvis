// @vitest-environment jsdom
// A card on its way between the tray and Main: one thing at any moment, never the card and its likeness, whichever way it goes. The page is laid
// out by hand: jsdom has no boxes.
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const motion = vi.hoisted(() => ({ reduced: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: query.includes("reduced-motion") && motion.reduced, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

import { clearEchoes, sendEcho } from "../../lib/decision-echo";
import { arrivalOf, arrive } from "../chat/receipt-arrival";
import { carrying, look, move, useDockMoves } from "./carry";

interface Run { el: HTMLElement; frames: Keyframe[]; on?: string; ms: number; done: () => void; cancelled: boolean }
let runs: Run[];
/** Where everything stands: left, top, width, height. */
let boxes: Map<Element, [number, number, number, number]>;
const box = (el: Element, ...at: [number, number, number, number]) => { boxes.set(el, at); return el as HTMLElement; };
const html = (text: string) => { const el = document.createElement("div"); el.innerHTML = text; return el.firstElementChild as HTMLElement; };

const TRAY = `<section class="ck-tray" data-decision-dock="one"><header><span data-lead></span>To decide</header>
  <div class="ck-need" data-open-need><div data-card-frame><button aria-pressed="true" data-testid="yes">Friday</button><textarea></textarea></div></div></section>`;
const RECEIPT = '<section class="dr" data-decision-receipt="sending" data-echo="a"><header><span data-lead></span></header><p>Friday</p><span data-light></span></section>';

let page: HTMLElement, chat: HTMLElement, words: HTMLElement, dock: HTMLElement, tray: HTMLElement;
const plate = () => document.querySelector<HTMLElement>(".ck-fly");
const of = (el: Element | null | undefined) => runs.filter((run) => run.el === el && !run.cancelled);
const unseen = (el: Element) => of(el).some(({ frames }) => frames.every(({ opacity }) => opacity === 0));
const land = () => vi.waitFor(() => { runs.forEach(({ done }) => done()); expect(plate()).toBeNull(); });

beforeEach(() => {
  runs = [];
  boxes = new Map();
  motion.reduced = false;
  Element.prototype.animate = function (this: HTMLElement, frames, options) {
    let done!: () => void;
    const finished = new Promise<void>((resolve) => { done = resolve; }), { duration, pseudoElement, id } = options as KeyframeAnimationOptions;
    const run: Run = { el: this, frames: frames as Keyframe[], on: pseudoElement ?? undefined, ms: Number(duration), done, cancelled: false };
    runs.push(run);
    return Object.assign(run, { finished, id, cancel: () => { run.cancelled = true; } }) as unknown as Animation;
  };
  Element.prototype.getAnimations = function (this: HTMLElement, options) { return runs.filter(({ el, cancelled }) => !cancelled && (el === this || options?.subtree && this.contains(el))) as unknown as Animation[]; };
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) { return new DOMRect(...boxes.get(this) ?? [0, 0, 0, 0]); });
  for (const [name, at] of [["offsetHeight", 3], ["clientHeight", 3]] as const) vi.spyOn(HTMLElement.prototype, name, "get").mockImplementation(function (this: HTMLElement) { return boxes.get(this)?.[at] ?? 0; });
  // a chat of 500 px whose words are longer, at its end, over a tray of 200 px and a message box
  page = document.body.appendChild(html("<div><div data-chat-scroll><div></div></div><div data-chat-dock></div></div>"));
  [chat, dock] = page.children as unknown as [HTMLElement, HTMLElement];
  words = chat.firstElementChild as HTMLElement;
  box(chat, 0, 0, 800, 500); box(words, 0, -300, 800, 800); box(dock, 0, 500, 800, 300);
  chat.scrollTop = 300;
  tray = box(html(TRAY), 20, 500, 720, 200);
  box(tray.querySelector("[data-lead]")!, 34, 517, 7, 7);
  box(tray.querySelector("[data-open-need]")!, 20, 540, 720, 160);
  dock.append(tray);
});
afterEach(() => {
  clearEchoes();
  document.body.replaceChildren();
  delete (Element.prototype as Partial<Element>).animate;
  delete (Element.prototype as Partial<Element>).getAnimations;
  vi.restoreAllMocks();
});

/** The answer sets off: the tray is gone, its receipt stands at the end of Main, and the chat has the tray's room. */
function answered() {
  const card = box(html(RECEIPT), 460, 200, 280, 90);
  box(card.querySelector("[data-lead]")!, 474, 215, 6, 6);
  box(chat, 0, 0, 800, 700); box(words, 0, -300, 800, 910); box(dock, 0, 700, 800, 100);
  words.append(card);
  sendEcho([{ id: "a", version: "1", tells: [{ id: "a", question: "Which day?", answer: "Friday" }] }]);
  arrivalOf(["a"])!.card = card;
  return card;
}

it("takes the tray to its receipt as one thing, which is out of the tray at once and not in Main before it has landed", async () => {
  tray.querySelector("textarea")!.value = "After lunch";
  look("goes", dock, tray, tray);
  expect(carrying()).toBe(true);
  tray.remove();
  const card = answered();
  move(null);
  // one plate, which is for nobody to press, read or find
  expect(document.querySelectorAll(".ck-fly")).toHaveLength(1);
  expect([plate()!.inert, plate()!.getAttribute("aria-hidden"), plate()!.querySelectorAll("[data-decision-dock], [data-open-need], [data-decision-receipt], [data-echo], [data-testid]").length]).toEqual([true, "true", 0]);
  // from where the tray stood to where the receipt will: Main still has 90 px to go to its end
  expect(of(plate())[0].frames).toEqual([{ transform: "translate(-440px, 210px)", width: "720px", height: "200px" }, { transform: "none", width: "280px", height: "90px" }]);
  expect(unseen(card)).toBe(true);
  // the look it had goes as the one it will have comes, both as wide as the plate, what was written in it too
  const [next, last] = plate()!.children;
  expect([last.classList.contains("ck-tray"), last.querySelector("textarea")!.value, next.classList.contains("dr")]).toEqual([true, "After lunch", true]);
  expect(of(last).map(({ frames }) => frames.at(-1))).toEqual([{ transform: `scale(${280 / 720})` }, { opacity: 0 }]);
  expect(of(next).map(({ frames }) => frames[0])).toEqual([{ transform: `scale(${1 / (280 / 720)})` }, { opacity: 0 }]);
  // the tray's dot goes along as the one dot of both
  expect([last, next].map((el) => el.querySelector<HTMLElement>("[data-lead]")!.style.visibility)).toEqual(["hidden", "hidden"]);
  expect(plate()!.querySelectorAll(".ck-lead")).toHaveLength(1);
  // the words over the dock glide to their place on the same spring
  expect(of(dock)[0].frames).toEqual([{ marginTop: "90px" }, { marginTop: "0px" }]);
  expect(new Set([...of(dock), ...of(plate())].map(({ ms }) => ms)).size).toBe(1);
  await land();
  // as the plate goes the receipt is there
  expect(unseen(card)).toBe(false);
  expect(dock.classList.contains("ck-over")).toBe(false);
});

it("hands over to the hub's own card while it is still on its way, and lands on that one", async () => {
  look("goes", dock, tray, tray);
  tray.remove();
  const echo = answered();
  move(null);
  const own = box(html(RECEIPT), 460, 380, 280, 90);
  echo.replaceWith(own);
  const arrival = arrivalOf(["a"])!, flying = plate();
  arrival.card = own;
  arrive(own, arrival);
  expect(unseen(own)).toBe(true);
  await land();
  expect(unseen(own)).toBe(false);
  // the chat moved it meanwhile: the plate goes the rest of the way, never the receipt, which would make the chat longer
  expect(of(flying).at(-1)!.frames).toEqual([{ translate: "0 0" }, { translate: "0px 90px" }]);
  expect(of(own).filter(({ frames }) => frames.some((frame) => "translate" in frame))).toEqual([]);
});

it("lets the open card out of a tray that stays, and the tray takes its new height with it", async () => {
  const open = tray.querySelector<HTMLElement>("[data-open-need]")!;
  look("goes", dock, tray, open);
  box(tray, 20, 540, 720, 160);
  const card = answered();
  move(tray);
  expect(of(plate())[0].frames[0]).toMatchObject({ width: "720px", height: "160px" });
  // in the tray's colours, with no dot of its own to lead
  expect([plate()!.children[1].className, plate()!.querySelector(".ck-lead")]).toEqual(["ck-tray", null]);
  expect(of(tray)[0].frames).toMatchObject([{ height: "200px" }, { height: "160px" }]);
  expect(unseen(card)).toBe(true);
  await land();
});

it("comes out from behind the tray where the card answered is not the one that shows", async () => {
  look("goes", dock, tray);
  expect(carrying()).toBe(false);
  const card = answered();
  move(tray);
  // the receipt alone, under the dock, from the tray's upper edge
  expect([plate()!.nextElementSibling, plate()!.style.zIndex, plate()!.children.length, dock.classList.contains("ck-over")]).toEqual([dock, "0", 1, true]);
  expect(of(plate())[0].frames).toEqual([{ transform: "translate(0px, 210px)", width: "280px", height: "90px" }, { transform: "none", width: "280px", height: "90px" }]);
  expect(unseen(card)).toBe(true);
  await land();
});

it("comes back into the tray from Main where the answer was refused", async () => {
  tray.remove();
  const card = answered();
  chat.scrollTop = 210;
  look("comes", dock, null, card);
  card.remove();
  box(chat, 0, 0, 800, 500); box(words, 0, -300, 800, 800); box(dock, 0, 500, 800, 300);
  dock.append(tray);
  move(tray);
  expect(document.querySelectorAll(".ck-fly")).toHaveLength(1);
  expect(of(plate())[0].frames).toEqual([{ transform: "translate(440px, -300px)", width: "280px", height: "90px" }, { transform: "none", width: "720px", height: "200px" }]);
  expect(unseen(tray)).toBe(true);
  // the dock stands over the words until they have made room
  expect(of(dock)[0].frames[0]).toEqual({ marginTop: "-90px" });
  expect(dock.classList.contains("ck-over")).toBe(true);
  await land();
  expect(unseen(tray)).toBe(false);
  expect(dock.classList.contains("ck-over")).toBe(false);
});

it("says for as long as a card is on its way that the dock moves, and one that comes meanwhile waits for it", async () => {
  const seen: boolean[] = [], host = document.body.appendChild(document.createElement("div")), root = createRoot(host);
  const Says = () => { seen.push(useDockMoves()); return null; };
  await act(async () => root.render(createElement(Says)));
  look("goes", dock, tray, tray);
  tray.remove();
  answered();
  await act(async () => move(null));
  expect(seen).toEqual([false, true]);
  await act(async () => { await land(); });
  expect(seen).toEqual([false, true, false]);
  act(() => root.unmount());
});

it("lifts off and is gone where its receipt is nowhere in sight", async () => {
  look("goes", dock, tray, tray);
  tray.remove();
  move(null);
  expect(of(plate())[0].frames.at(-1)).toEqual({ opacity: 0, transform: "translateY(-16px) scale(.96)" });
  await land();
});

it("lifts off where the list took the question away, whatever was answered a moment ago, and Main stays where it is", async () => {
  // the receipt of the answer before it stands in Main
  const card = answered();
  dock.append(tray);
  box(chat, 0, 0, 800, 500); box(dock, 0, 500, 800, 300);
  chat.scrollTop = 410;
  look("leaves", dock, tray, tray);
  // the tray's own component is gone with it: the page is moved all the same, before it is painted
  tray.remove();
  box(chat, 0, 0, 800, 700); box(dock, 0, 700, 800, 100);
  await vi.waitFor(() => expect(plate()).not.toBeNull());
  expect(of(plate())[0].frames.at(-1)).toEqual({ opacity: 0, transform: "translateY(-16px) scale(.96)" });
  expect(unseen(card)).toBe(false);
  // the words over the dock go down with it as it closes
  expect(of(dock)[0].frames).toEqual([{ marginTop: "200px" }, { marginTop: "0px" }]);
  await land();
  // one that is still in the page was not taken away
  dock.append(tray);
  look("leaves", dock, tray, tray);
  await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
  expect(plate()).toBeNull();
});

it("moves nothing where motion is reduced, or the page is behind another", () => {
  motion.reduced = true;
  look("goes", dock, tray, tray);
  tray.remove();
  answered();
  move(null);
  expect([carrying(), runs, plate()]).toEqual([false, [], null]);
  motion.reduced = false;
  page.setAttribute("inert", "");
  dock.append(tray);
  look("goes", dock, tray, tray);
  expect(carrying()).toBe(false);
});
