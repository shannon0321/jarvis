// @vitest-environment jsdom
// What was just answered, at the end of Main: on its way, confirmed, replaced by the hub's own card, or gone back to its question.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const motion = vi.hoisted(() => ({ reduced: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: query.includes("reduced-motion") && motion.reduced, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { clearEchoes, sendEcho, settleEcho, type Answered } from "../../lib/decision-echo";
import { ResumedDecisions } from "../chat/Messages";
import { SEEN_MS } from "../chat/receipt-arrival";
import { DecisionEchoes } from "./DecisionEchoes";

const answer = (id: string, question: string, answer: string): Answered => ({ id, version: "v1", tells: [{ id, question, answer }] });
const two = [answer("a", "Which date?", "Friday"), answer("b", "Which site?", "North")], both = two.flatMap(({ tells }) => tells);
let host: HTMLDivElement;
let root: Root;
let moves: { el: HTMLElement; frames: Keyframe[]; options: KeyframeAnimationOptions; run: { currentTime: number } }[];
const draw = (tail = 1, own?: typeof both) => act(async () => root.render(<>{own && <ResumedDecisions notice={{ line: "Decided", decisions: own }} />}<DecisionEchoes tail={tail} /></>));
const send = async (answers = two) => { let key = 0; await act(async () => { key = sendEcho(answers); }); return key; };
const pass = (ms: number) => act(async () => { vi.advanceTimersByTime(ms); });
const cards = () => [...host.querySelectorAll<HTMLElement>("[data-decision-receipt]")], echo = () => host.querySelector<HTMLElement>("[data-echo]");
const state = () => echo()!.querySelector('[role=status] [aria-hidden="false"]')!.textContent;
const lines = () => [...echo()!.querySelectorAll("[data-decision-lines] li")].map((li) => li.textContent);

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance", "Date"] });
  motion.reduced = false;
  moves = [];
  Element.prototype.animate = function (this: HTMLElement, frames, options) {
    const run = { currentTime: 0 };
    moves.push({ el: this, frames: frames as Keyframe[], options: options as KeyframeAnimationOptions, run });
    return run as unknown as Animation;
  };
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => { root.unmount(); clearEchoes(); });
  document.body.replaceChildren();
  delete (Element.prototype as Partial<Element>).animate;
  vi.useRealTimers();
});

it("comes in as one card, a line for each answer, on its way and then confirmed, with one light along its edge", async () => {
  await draw();
  const key = await send();
  expect(cards()).toHaveLength(1);
  expect([lines(), state()]).toEqual([["Which date?Friday", "Which site?North"], t("decisions.echo_sending")]);
  // it rises, by transform and opacity alone, and once it is there the light runs along its edge a single time
  const [rise, light] = moves;
  expect([rise.el, light.el]).toEqual([echo(), echo()!.querySelector(".dr-rim > [data-light]")]);
  expect(new Set(moves.flatMap(({ frames }) => frames.flatMap((frame) => Object.keys(frame))))).toEqual(new Set(["transform", "opacity", "offset"]));
  expect([rise.options.duration, light.options.delay, light.options.duration, light.options.iterations]).toEqual([280, 280, 750, undefined]);
  await act(async () => settleEcho(key, new Set()));
  await pass(SEEN_MS);
  expect([state(), moves.length]).toEqual([t("decisions.echo_sent"), 2]);
});

it("loses the answers that were refused, and is gone where all of them were", async () => {
  await draw();
  await act(async () => settleEcho(await send(), new Set(["a"])));
  expect(echo()!.textContent).toContain("Which site?");
  expect(echo()!.textContent).not.toContain("Which date?");
  await act(async () => settleEcho(await send([answer("c", "Which name?", "A")]), new Set(["c"])));
  expect(cards()).toHaveLength(1);
});

it("gives way to the hub's own card in the same frame, which goes on with the arrival where it was", async () => {
  await draw();
  const key = await send();
  await pass(100);
  moves = [];
  await draw(2, both);
  expect([cards().length, echo()]).toEqual([1, null]);
  expect(moves.map(({ run }) => run.currentTime)).toEqual([100, 100]);
  // it says that it is on its way for as long as the first one would have
  const word = () => cards()[0].querySelector('[role=status] [aria-hidden="false"]')!.textContent;
  expect(word()).toBe(t("decisions.echo_sending"));
  await act(async () => settleEcho(key, new Set()));
  await pass(SEEN_MS - 100);
  expect(word()).toBe(t("decisions.echo_sent"));
});

it("keeps what the hub's own card does not tell, and moves nothing once the arrival is over", async () => {
  await draw();
  await act(async () => settleEcho(await send(), new Set()));
  await pass(1500);
  moves = [];
  await draw(2, both.slice(0, 1));
  expect([cards().length, echo()!.textContent!.includes("Which site?"), echo()!.textContent!.includes("Which date?")]).toEqual([2, true, false]);
  expect(moves).toEqual([]);
});

it("stays while Main says nothing more, and leaves the end to what it says next", async () => {
  await draw();
  await act(async () => settleEcho(await send(), new Set()));
  await pass(60_000);
  expect(echo()).not.toBeNull();
  await draw(2);
  await pass(4_000);
  expect(echo()).toBeNull();
});

it("is simply there where motion is reduced", async () => {
  motion.reduced = true;
  await draw();
  await send();
  expect([cards().length, moves]).toEqual([1, []]);
});
