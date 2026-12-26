// @vitest-environment jsdom
// A goal's parts on one line: a dot for each while the line holds them, and past that one bar for what is over and a number for
// the rest. jsdom lays nothing out, so each test says how wide the line is.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import type { PartCounts } from "../../lib/baton";
import { PartsStrip, partWords } from "./BatonLine";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

/** The line's width, the strip's own box where the styles set it, and the natural width of the words beside it; 0: not laid out. */
let line = 0, box = 0, words = 0;
let resized: (() => void)[] = [];
let host: HTMLDivElement, root: Root;

beforeEach(() => {
  line = box = words = 0;
  resized = [];
  vi.stubGlobal("ResizeObserver", class { constructor(private back: () => void) {} observe() { resized.push(this.back); } unobserve() {} disconnect() { resized = resized.filter((back) => back !== this.back); } });
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (this: HTMLElement) { return this.matches(".ck-parts") ? box : this.querySelector(":scope > .ck-parts") ? line : 0; });
  vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(function (this: HTMLElement) { return this.matches(".ck-words") ? words : 0; });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  document.body.replaceChildren();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const counts = (some: Partial<PartCounts>): PartCounts => ({ done: 0, live: 0, needs: 0, failed: 0, waits: 0, ...some });

/** The strip as drawn: its parts in order, the bar's width, the number of those left out and how much of the line it takes. */
function drawn() {
  const all = host.querySelector<HTMLElement>(".ck-parts")!;
  const bar = all.querySelector<HTMLElement>('[data-part="bar"]'), rest = all.querySelector("span")?.textContent ?? "";
  const marks = [...all.querySelectorAll<HTMLElement>("i:not([data-part='bar'])")].map((mark) => mark.dataset.part!);
  const tally = (state: string) => marks.filter((mark) => mark === state).length;
  const width = bar ? parseInt(bar.style.width, 10) : undefined;
  // as cockpit.css draws it: 5 px a dot, 3 px between two things, 1 px more after the bar, and the number at its widest
  const things = [width === undefined ? 0 : width + 1, ...marks.map(() => 5), rest ? (rest.length) * 8 : 0].filter(Boolean);
  return {
    all, marks, width, rest, over: rest ? Number(rest) : 0, takes: things.reduce((sum, w) => sum + w, 0) + 3 * Math.max(0, things.length - 1),
    done: tally("done"), live: tally("live"), needs: tally("needs"), failed: tally("failed"), waits: tally("rest"),
  };
}

function strip(some: Partial<PartCounts>, width = 0) {
  line = width;
  act(() => root.render(<PartsStrip counts={counts(some)} />));
  return drawn();
}

/** A goal with far more parts than a line holds: the owner's own, 36 at work and 186 over. */
const CROWD: Partial<PartCounts> = { done: 186, live: 36, needs: 6, failed: 1, waits: 2 };

describe("PartsStrip", () => {
  it("draws a dot for each part up to 36 where nothing says the line is narrower, and one bar past that", () => {
    expect(strip({ done: 33, live: 2, needs: 1 })).toMatchObject({ done: 33, live: 2, needs: 1, width: undefined, rest: "" });
    const folded = strip({ done: 34, live: 2, needs: 1 });
    expect(folded).toMatchObject({ done: 0, live: 2, needs: 1, width: 72, rest: "" });
    expect([folded.all.getAttribute("data-parts"), folded.all.getAttribute("aria-label")]).toEqual(["37", partWords(counts({ done: 34, live: 2, needs: 1 }))]);
  });

  it("folds sooner on a line that does not hold them all", () => {
    expect(strip({ done: 20, live: 4, waits: 6 }, 240)).toMatchObject({ done: 20, width: undefined });
    expect(strip({ done: 20, live: 4, waits: 6 }, 236)).toMatchObject({ done: 0, live: 4, waits: 6, rest: "", width: 59 });
  });

  it("takes as many dots as its line holds, says the rest as a number, and never takes more than the line", () => {
    const at = [120, 176, 216, 288, 356, 476].map((width) => {
      const s = strip(CROWD, width);
      // the number and the dots make up what is not over, whole, at every width
      expect([width, s.marks.length + s.over]).toEqual([width, 45]);
      expect([width, s.takes <= width]).toEqual([width, true]);
      // what asks and what failed are the last to be left out
      expect([width, s.needs, s.failed]).toEqual([width, 6, 1]);
      expect(s.width).toBeLessThanOrEqual(72);
      return s.marks.length;
    });
    expect(at).toEqual([...at].sort((a, b) => a - b));
    expect([at[0], at[at.length - 1]]).toEqual([7, 36]);
  });

  it("keeps what asks first and then what failed on a line that holds few", () => {
    expect(strip({ done: 40, live: 5, needs: 10, failed: 10, waits: 5 }, 176)).toMatchObject({ needs: 10, failed: 3, live: 0, waits: 0, rest: "+17" });
  });

  it("gives the number the room before the bar on a line too narrow for both", () => {
    const s = strip(CROWD, 40);
    expect([s.width, s.marks.length, s.rest]).toEqual([undefined, 2, "+43"]);
    expect(strip(CROWD, 24)).toMatchObject({ marks: [], rest: "+45" });
  });

  it("draws no bar while nothing is over", () => {
    // a green bar would say some were
    expect(strip({ live: 6, waits: 34 }, 216)).toMatchObject({ width: undefined, live: 6, waits: 18, rest: "+16" });
    expect(strip({ done: 1, waits: 39 }, 216)).toMatchObject({ width: 24 });
  });

  it("measures again as its line is resized", () => {
    expect(strip(CROWD, 476).marks).toHaveLength(36);
    line = 216;
    act(() => resized.forEach((back) => back()));
    expect(drawn().marks).toHaveLength(16);
    line = 476;
    act(() => resized.forEach((back) => back()));
    expect(drawn().marks).toHaveLength(36);
  });

  it("draws again and leaves the page where nothing watches sizes", () => {
    vi.stubGlobal("ResizeObserver", undefined);
    expect(strip(CROWD, 288).marks.length).toBeGreaterThan(0);
    expect(strip(CROWD, 176).marks.length).toBeGreaterThan(0);
    act(() => root.render(null));
    expect(host.childElementCount).toBe(0);
  });

  it("leaves the words beside it their width, up to half the line", () => {
    const beside = (width: number) => {
      words = width;
      line = 288;
      act(() => root.render(<><PartsStrip counts={counts(CROWD)} /><span className="ck-words" /></>));
      return drawn().takes;
    };
    expect(beside(60)).toBeLessThanOrEqual(228);
    expect(beside(60)).toBeGreaterThan(228 - 16);
    expect(beside(400)).toBeLessThanOrEqual(144);
    expect(beside(400)).toBeGreaterThan(144 - 16);
  });

  it("draws to its own box in a goal's row, clear of who checks its parts", () => {
    const style = document.head.appendChild(document.createElement("style"));
    style.textContent = readFileSync(join(__dirname, "cockpit.css"), "utf8");
    box = 218;
    line = 284;
    act(() => root.render(<div className="ck-row"><PartsStrip counts={counts(CROWD)} /><span className="ck-checks" /></div>));
    const s = drawn(), css = getComputedStyle(s.all);
    expect([css.position, css.overflow, parseFloat(css.minWidth)]).toEqual(["absolute", "hidden", 0]);
    expect(s.takes).toBeLessThanOrEqual(box);
    expect(s.takes).toBeGreaterThan(box - 16);
    style.remove();
  });
});
