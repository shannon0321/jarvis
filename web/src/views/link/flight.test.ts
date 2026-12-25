// @vitest-environment jsdom
// The way of an Agent from its row to Main's message box: once, from logo to logo, with nothing left of it, and none where there is no way to see.
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const page = vi.hoisted(() => ({ narrow: false, reduced: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: query.includes("reduced-motion") ? page.reduced : query.includes("max-width") && page.narrow, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

import type { Session } from "../../lib/types";
import { takeOff } from "./flight";

const agent = { machine_id: "m1", session_id: "s1" } as Session, KEY = "m1/main";
const parts = '<span data-agent-mark></span><span class="truncate">Release worker</span>';
let plays: { el: Element; frames: Keyframe[]; done: () => void }[];
const plate = () => document.querySelector("[data-flight]"), chip = () => document.querySelector<HTMLElement>("[data-context-agent]");
const moves = (el: Element | null) => plays.filter((x) => x.el === el).map((x) => x.frames.map((f) => f.transform ?? f.backgroundColor ?? ""));
const put = () => { document.querySelector("[data-context-room]")!.innerHTML = `<span data-context-agent="m1/s1" class="chip">${parts}<button></button></span>`; };
const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((done) => { setTimeout(done, 20); }); };

beforeEach(() => {
  Object.assign(page, { narrow: false, reduced: false });
  plays = [];
  Element.prototype.animate = function (this: Element, frames) {
    let done!: () => void;
    const finished = new Promise<void>((resolve) => { done = resolve; });
    plays.push({ el: this, frames: frames as Keyframe[], done });
    return { finished, cancel() {} } as unknown as Animation;
  };
  document.body.innerHTML = `<a data-sidebar-session-key="m1/s1">${parts}</a><div data-composer-box data-draft="${KEY}"><div data-context-room></div></div>`;
  // the row's logo at 20, 300 and its name 40 px on; over the box at 420, 800 and 20 px on
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const row = Boolean(this.closest("a")), x = row ? 20 : 420, y = row ? 300 : 800;
    return this.matches("[data-agent-mark]") ? new DOMRect(x, y, 14, 14) : this.matches(".truncate") ? new DOMRect(x + (row ? 40 : 20), y, 90, 14) : new DOMRect(x - 10, y - 7, 160, 28);
  });
});
afterEach(() => { vi.restoreAllMocks(); delete (Element.prototype as Partial<Element>).animate; });

it("goes from logo to logo and is the reference over the box when it is there, not before", async () => {
  const go = takeOff(agent);
  go(KEY, false);
  put();
  await settle();
  expect(chip()!.style.visibility).toBe("hidden");
  expect(moves(plate())).toEqual([["translate(-400px, -500px)", "none"]]);
  // the name comes nearer to the logo, for what stood between them stays in the row, and the bow stays low
  expect(moves(plate()!.querySelector(".truncate"))).toEqual([["translateX(20px)", "none"]]);
  expect(Number(moves(plate()!.firstElementChild)[0][1].toString().match(/-([\d.]+)px/)![1])).toBeLessThan(40);
  expect([plate()!.getAttribute("aria-hidden"), document.querySelectorAll("[data-context-agent]").length]).toEqual(["true", 1]);
  plays.forEach(({ done }) => done());
  await settle();
  expect([plate(), chip()!.style.visibility]).toEqual([null, ""]);
});

it("ends on the one that stands there already, which answers", async () => {
  put();
  takeOff(agent)(KEY, true);
  await settle();
  expect(chip()!.style.visibility).toBe("");
  expect(plate()).not.toBeNull();
  plays.forEach(({ done }) => done());
  await settle();
  expect([plate(), moves(chip())]).toEqual([null, [["", "var(--line-strong)", ""]]]);
});

it("comes down into its place on a phone, and where the Agent is nowhere to be seen", async () => {
  page.narrow = true;
  takeOff(agent)(KEY, false);
  put();
  await settle();
  expect([plate(), chip()!.style.visibility, moves(chip())]).toEqual([null, "", [["translateY(-10px)", "none"]]]);
  page.narrow = false;
  document.querySelector("a")!.remove();
  takeOff(agent)(KEY, false);
  await settle();
  expect([plate(), moves(chip()).length]).toEqual([null, 2]);
});

it("is simply there for who asked for less motion", async () => {
  page.reduced = true;
  takeOff(agent)(KEY, false);
  put();
  await settle();
  expect([plays, plate(), chip()!.style.visibility]).toEqual([[], null, ""]);
});
