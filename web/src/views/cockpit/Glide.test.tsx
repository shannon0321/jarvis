// @vitest-environment jsdom
// How a list moves when what it holds changes: at every moment no line lies over another or past the ground it stands on, and a
// change that comes halfway goes on from what is seen. The browser's layout and its animations are stand-ins: rows are stacked by
// their heights, and an animation stands at `progress`.
import { act, type CSSProperties } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Glide } from "./Glide";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface Run { target: HTMLElement; frames: Keyframe[]; pseudo?: string }
type Zones = Record<string, Record<string, number>>;
let host: HTMLDivElement;
let root: Root;
let running: Run[];
let progress = 0;
let reduced = false;

const height = (row: Element) => Number((row as HTMLElement).dataset.h ?? 0);
const rows = () => [...host.querySelectorAll<HTMLElement>(".glide > :not([data-leaving]) [data-flip]")];
const natural = (row: Element) => rows().slice(0, rows().indexOf(row as HTMLElement)).reduce((sum, el) => sum + height(el), 0);
const number = (text: unknown, pattern: RegExp, none: number) => Number(pattern.exec(String(text ?? ""))?.[1] ?? none);
const between = (from: number, to: number) => from + (to - from) * progress;
const moved = (el: Element, pseudo?: string) => {
  const run = running.findLast((r) => r.target === el && r.pseudo === pseudo);
  const read = (pattern: RegExp, key: "transform" | "clipPath", none: number) => run ? between(number(run.frames[0][key], pattern, none), number(run.frames.at(-1)![key], pattern, none)) : none;
  return { down: read(/translateY\((-?[\d.]+)px\)/, "transform", 0), cut: read(/inset\(0px 0px ([\d.]+)px\)/, "clipPath", 0), scale: read(/scaleY\(([\d.]+)\)/, "transform", 1) };
};
const cut = (el: Element) => moved(el).cut;
/** Where a line is laid out and drawn; one on its way out has a box of its own. */
const topOf = (row: Element) => {
  const box = row.closest<HTMLElement>("[data-leaving]");
  return box ? parseFloat(box.style.top) + moved(box).down : natural(row) + moved(row).down;
};
/** The part of the page each line is seen on, from the top; one on its way out too. */
const seen = () => [...host.querySelectorAll<HTMLElement>("[data-flip]")].map((row) => {
  const box = row.closest("[data-leaving]"), top = topOf(row);
  return { key: (box ? "gone:" : "") + row.dataset.flip!, top, bottom: top + height(row) - cut(box ?? row) };
}).filter((span) => span.bottom - span.top > .01).sort((a, b) => a.top - b.top);
const groundAt = (ground: HTMLElement) => {
  const own = [...ground.querySelectorAll("[data-flip]")], { down, scale } = moved(ground, "::before");
  const top = natural(own[0]), full = own.reduce((sum, row) => sum + height(row), 0);
  return { top: top + down, bottom: top + down + full * scale };
};
const show = (zones: Zones) => act(() => root.render(
  <Glide order={JSON.stringify(zones)} className="glide">
    <div>{Object.entries(zones).map(([zone, list]) => <section key={zone}>
      <h2 data-flip={`heading:${zone}`} data-flip-home={zone === "done" || undefined} data-h={28}>{zone}</h2>
      <ul className="ck-ground">{Object.entries(list).map(([id, h]) => <li key={id} data-flip={id} data-h={h}>{id}</li>)}</ul>
    </section>)}</div>
  </Glide>));

beforeEach(() => {
  running = [];
  reduced = false;
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduced-motion") && reduced, addEventListener() {}, removeEventListener() {} }));
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const row = this.matches("[data-leaving]") ? this.querySelector("[data-flip]")! : this;
    return row.hasAttribute("data-flip") ? new DOMRect(0, topOf(row), 300, height(row)) : new DOMRect(0, 0, 300, 800);
  });
  const computed = window.getComputedStyle;
  vi.stubGlobal("getComputedStyle", (el: Element, pseudo?: string) => Object.assign(Object.create(computed(el, pseudo)) as CSSStyleDeclaration, {}, { clipPath: moved(el).cut ? `inset(0px 0px ${moved(el).cut}px)` : "none", opacity: "1" }));
  Element.prototype.animate = function (this: HTMLElement, frames, options) {
    const run: Run = { target: this, frames: frames as Keyframe[], pseudo: (options as KeyframeAnimationOptions).pseudoElement ?? undefined };
    running.push(run);
    return { finished: new Promise(() => {}), cancel: () => { running = running.filter((r) => r !== run); } } as unknown as Animation;
  };
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  delete (Element.prototype as Partial<Element>).animate;
});

/** From here to the end no line lies over another, or past the ground it stands on. */
const calm = () => {
  for (progress = 0; progress <= 1; progress += .125) {
    const spans = seen();
    spans.slice(1).forEach((span, i) => expect(span.top, `${spans[i].key} over ${span.key} at ${progress}`).toBeGreaterThanOrEqual(spans[i].bottom - .01));
    for (const ground of host.querySelectorAll<HTMLElement>("ul.ck-ground")) {
      const box = groundAt(ground), keys = new Set([...ground.querySelectorAll<HTMLElement>("[data-flip]")].map((row) => row.dataset.flip));
      for (const span of spans) if (keys.has(span.key)) {
        expect(span.top, `${span.key} at ${progress}`).toBeGreaterThanOrEqual(box.top - .01);
        expect(span.bottom, `${span.key} at ${progress}`).toBeLessThanOrEqual(box.bottom + .01);
      }
    }
  }
};

const BUSY: Zones = { first: { a: 180, b: 32, c: 32, d: 32 }, active: { x: 56, y: 56 } };
it.each<[string, Zones, Zones]>([
  ["the tall one at the top leaves and the next grows", BUSY, { first: { b: 170, c: 32, d: 32 }, active: { x: 56, y: 56 } }],
  ["it goes on in the next group", BUSY, { first: { b: 170, c: 32, d: 32 }, active: { a2: 56, x: 56, y: 56 } }],
  ["another grows, further down", BUSY, { first: { a: 32, b: 32, c: 240, d: 32 }, active: { x: 56, y: 56 } }],
  ["a new one comes in at the top", BUSY, { first: { new: 32, a: 180, b: 32, c: 32, d: 32 }, active: { x: 56, y: 56 } }],
  ["the last one of a group leaves", { first: { a: 180 }, active: { x: 56, y: 56 } }, { active: { x: 56, y: 56 } }],
  ["another takes its place", BUSY, { first: { new: 120, b: 32, c: 32, d: 32 }, active: { x: 56, y: 56 } }],
  ["one goes past the others", { active: { x: 56, y: 56, z: 56 } }, { active: { z: 56, x: 56, y: 56 } }],
  ["one goes to the end, and to another zone", { active: { x: 56, y: 56 }, outside: { z: 32 } }, { active: { y: 56 }, outside: { z: 32, x: 32 } }],
  ["the first one comes in", { active: { x: 56 } }, { first: { a: 180 }, active: { x: 56 } }],
])("%s: nothing lies over anything else, or past its ground, on the way", (_, before, after) => {
  progress = 1;
  show(before);
  show(after);
  expect(rows().length).toBe(Object.values(after).flatMap((list) => Object.keys(list)).length + Object.keys(after).length);
  expect(running.length).toBeGreaterThan(0);
  expect([...new Set(running.flatMap((run) => run.frames.flatMap((frame) => Object.keys(frame))))].sort()).toEqual(expect.arrayContaining(["transform"]));
  expect(running.flatMap((run) => run.frames).some((frame) => "height" in frame || "top" in frame)).toBe(false);
  calm();
});

it.each<[string, Zones, Zones]>([
  ["other work still runs", { active: { "fresh:a": 52, x: 52 }, done: { d: 32 } }, { active: { x: 52 }, done: { a: 32, d: 32 } }],
  ["it was the only one", { active: { "fresh:a": 52 }, done: { d: 32 } }, { done: { a: 32, d: 32 } }],
])("finished work folds into its heading where that comes to stand: %s", (_, before, after) => {
  progress = 1;
  show(before);
  // the browser starts an animation at its first frame: whatever is measured from then on is on its way
  progress = 0;
  show(after);
  const fold = running.find((run) => run.target.matches("[data-leaving]") && run.frames.some((frame) => String(frame.transform).includes("scale(")))!;
  const row = fold.target, home = host.querySelector("[data-flip-home]")!;
  const middle = parseFloat(row.style.top) + 26 + number(fold.frames.at(-1)!.transform, /translateY\((-?[\d.]+)px\)/, 0);
  expect(middle).toBeCloseTo(natural(home) + 14, 1);
});

it("a change halfway goes on from what is seen: nothing jumps", () => {
  progress = 1;
  show(BUSY);
  progress = 0;
  show({ first: { b: 170, c: 32, d: 32 }, active: { x: 56, y: 56 } });
  progress = .4;
  const before = new Map(seen().map((span) => [span.key, span]));
  expect(before.get("c")).toMatchObject({ top: expect.closeTo(28 + 212 - .4 * 42, 1) });
  // the new animations stand at their first frame
  const animate = Element.prototype.animate;
  Element.prototype.animate = function (...args) { progress = 0; return animate.apply(this, args); };
  show({ first: { c: 170, d: 32 }, active: { x: 56, y: 56 } });
  for (const span of seen().filter((s) => !s.key.startsWith("gone:"))) {
    expect(span.top, span.key).toBeCloseTo(before.get(span.key)!.top, 1);
    expect(span.bottom, span.key).toBeCloseTo(before.get(span.key)!.bottom, 1);
  }
});

it("the next change comes halfway: what was closing up goes on doing so in its own place", () => {
  progress = 1;
  show({ first: { a: 180, b: 32 }, active: { x: 56, y: 56, z: 56 } });
  // it leaves here; a moment later the hub says where the work itself goes, and whom it moves
  show({ first: { b: 96 }, active: { a2: 56, x: 56, y: 56 } });
  for (const at of [.1, .6]) {
    progress = at;
    const closing = seen().find((span) => span.key === "gone:a");
    show(at === .1 ? { first: { b: 96 }, active: { x: 56, y: 56, z: 56 } } : { first: { b: 96 }, active: { y: 56, z: 56 } });
    progress = 0;
    expect(seen().find((span) => span.key === "gone:a")).toEqual({ key: "gone:a", top: expect.closeTo(closing!.top, 1), bottom: expect.closeTo(closing!.bottom, 1) });
    calm();
  }
  progress = 1;
  expect(seen().map((span) => span.key)).toEqual(["heading:first", "b", "heading:active", "y", "z"]);
});

it("measures nothing while the list is the same, and moves nothing where motion is reduced", () => {
  progress = 1;
  show(BUSY);
  const measured = vi.mocked(Element.prototype.getBoundingClientRect);
  measured.mockClear();
  show({ ...BUSY });
  expect(measured).not.toHaveBeenCalled();
  reduced = true;
  show({ first: { b: 170 }, active: { x: 56 } });
  expect(running).toEqual([]);
  expect(host.querySelector("[data-leaving]")).toBeNull();
});

it("leaves nothing running or lying about once it is gone", () => {
  progress = 1;
  show(BUSY);
  progress = 0;
  show({ first: { b: 170, c: 32, d: 32 }, active: { x: 56, y: 56 } });
  expect(host.querySelectorAll("[data-leaving]")).toHaveLength(1);
  act(() => root.unmount());
  expect(running).toEqual([]);
  expect(document.querySelector("[data-leaving]")).toBeNull();
  root = createRoot(host);
});

it("tree mode: travels on opaque plates (max 3), draws per-parent solid trunks, clips rounded ground, slips into shut heads and settles cleanly", async () => {
  interface TreeState { run: string[]; wait: string[]; done: string[]; waitOpen: boolean; doneOpen: boolean }
  const resolvers: (() => void)[] = [];
  let fakeNow = 1000;
  vi.stubGlobal("performance", { ...performance, now: () => fakeNow });
  Element.prototype.animate = function (this: HTMLElement, frames, options) {
    const run: Run = { target: this, frames: frames as Keyframe[], pseudo: (options as KeyframeAnimationOptions).pseudoElement ?? undefined };
    running.push(run);
    let done!: () => void;
    const finished = new Promise<void>((r) => { done = r; });
    resolvers.push(done);
    return { finished, startTime: null, cancel: () => { running = running.filter((r) => r !== run); } } as unknown as Animation;
  };

  let settled = 0;
  const renderTree = (s: TreeState) => {
    const order = JSON.stringify(s);
    act(() => root.render(
      <Glide tree order={order} onSettled={() => { settled++; }} className="tree-test">
        <div className="relative">
          <div data-ground="run" />
          <div data-flip="root" data-zone="run" data-trunk-x="15.5" data-trunk-start="34" data-h={48}><span data-flip-title>Supervisor</span></div>
          {s.run.map((id) => <div key={id} data-flip={id} data-up="root" data-zone="run" data-elbow-y="16" data-h={44}><span data-flip-mark /><span data-flip-title>{id}</span><span data-flip-sub>meta</span></div>)}
        </div>
        <div data-flip="wait" data-up="root" data-trunk-x="35.5" data-trunk-start="26" data-elbow-y="16" data-holds={s.waitOpen ? undefined : s.wait.join(" ")} data-h={32}>
          Waiting owner<button type="button" data-fold-dots="x:wait"><span data-head-lit />{s.wait.length}</button>
        </div>
        {s.waitOpen && <div data-sheet="wait" data-h={s.wait.length * 40}>
          {s.wait.map((id) => <div key={id} data-flip={id} data-up="wait" data-elbow-y="16" data-h={40}><span data-flip-title>{id}</span></div>)}
        </div>}
        <div data-flip="done" data-up="root" data-trunk-x="35.5" data-trunk-start="26" data-elbow-y="16" data-holds={s.doneOpen ? undefined : s.done.join(" ")} data-h={32}>
          Done owner<button type="button" data-fold-dots="x:done"><span data-head-lit />{s.done.length}</button>
        </div>
        {s.doneOpen && <div data-sheet="done" data-h={s.done.length * 34}>
          {s.done.map((id) => <div key={id} data-flip={id} data-up="done" data-elbow-y="16" data-h={34}><span data-flip-title>{id}</span></div>)}
        </div>}
      </Glide>,
    ));
  };

  // Override getBoundingClientRect to stack tree units in DOM order (excluding [data-plates])
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    if (this.matches(".tree-test") || this.hasAttribute("data-ground")) return new DOMRect(0, 0, 360, 600);
    if (this.hasAttribute("data-flip-title")) return new DOMRect(40, 0, 200, 20);
    const units = [...host.querySelectorAll<HTMLElement>(".tree-test [data-flip], .tree-test [data-sheet]")].filter((el) => !el.closest("[data-plates]") && !el.parentElement?.closest("[data-sheet]"));
    let y = 0;
    for (const el of units) {
      const h = Number(el.dataset.h ?? 0);
      if (el === this) return new DOMRect(0, y, 360, h);
      if (el.hasAttribute("data-sheet") && el.contains(this)) {
        let sy = y;
        for (const child of el.querySelectorAll<HTMLElement>("[data-flip]")) {
          const ch = Number(child.dataset.h ?? 0);
          if (child === this) return new DOMRect(0, sy, 360, ch);
          sy += ch;
        }
      }
      y += h;
    }
    return new DOMRect(0, 0, 360, 0);
  });

  // 1. Running -> shut Waiting: slips under head on an opaque plate, trunk line active, head lit answer scheduled
  renderTree({ run: ["r1", "r2", "r3", "r4", "r5"], wait: ["w1"], done: ["d1"], waitOpen: false, doneOpen: false });
  running = [];
  renderTree({ run: ["r2", "r3", "r4", "r5"], wait: ["r1", "w1"], done: ["d1"], waitOpen: false, doneOpen: false });
  expect(host.querySelector(".tree-test")!.hasAttribute("data-moving")).toBe(true);
  expect(host.querySelectorAll("[data-plates] .ck-plate:not(.ck-plate-closing)")).toHaveLength(1);
  expect(host.querySelectorAll("[data-plates] .ck-trunk-line")).toHaveLength(1);
  // the owner it slipped under answers on its dots
  expect(running.some((r) => r.target.hasAttribute("data-head-lit") && r.target.closest('[data-fold-dots="x:wait"]'))).toBe(true);
  expect(running.some((r) => r.target.hasAttribute("data-ground") && String(r.frames[0].clipPath).includes("round 14px"))).toBe(true);

  // 2. Interrupted sheet toggle (open -> shut -> open mid-flight) must treat sheet as one unit and spawn zero plates
  renderTree({ run: ["r1", "r2"], wait: ["w1", "w2", "w3"], done: ["d1"], waitOpen: true, doneOpen: false });
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });
  running = [];
  renderTree({ run: ["r1", "r2"], wait: ["w1", "w2", "w3"], done: ["d1"], waitOpen: false, doneOpen: false });
  fakeNow += 60;
  renderTree({ run: ["r1", "r2"], wait: ["w1", "w2", "w3"], done: ["d1"], waitOpen: true, doneOpen: false });
  expect(host.querySelectorAll("[data-plates] .ck-plate:not(.ck-plate-closing)")).toHaveLength(0);
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });

  // 3. Cap at 3 plates when 6 rows cross into an open branch at once (Scene 13) — branch head stays in place (kept), never ejected by LIS!
  renderTree({ run: ["r1", "r2", "r3", "r4", "r5", "r6"], wait: ["w1"], done: ["d1"], waitOpen: true, doneOpen: false });
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });
  fakeNow += 120;
  running = [];
  renderTree({ run: [], wait: ["r1", "r2", "r3", "r4", "r5", "r6", "w1"], done: ["d1"], waitOpen: true, doneOpen: false });
  expect(host.querySelectorAll("[data-plates] .ck-plate:not(.ck-plate-closing)")).toHaveLength(3);
  expect(host.querySelector('[data-plates] .ck-plate[data-of="wait"]')).toBeNull();

  // 3b. Interruption mid-cap (13i): capped rows keep their live destination entries separate from closing boxes
  fakeNow += 90;
  renderTree({ run: [], wait: ["d1", "r1", "r2", "r3", "r4", "r5", "r6", "w1"], done: [], waitOpen: true, doneOpen: false });
  expect(host.querySelectorAll('[data-plates] .ck-plate[data-of="r1"]')).toHaveLength(0);
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });

  // 3c. Reversing a row half-slipped into a shut head (14b) never ejects a staying sibling onto a plate
  renderTree({ run: ["r1", "r2", "r3"], wait: ["w1"], done: ["d1"], waitOpen: false, doneOpen: false });
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });
  renderTree({ run: ["r1", "r3"], wait: ["r2", "w1"], done: ["d1"], waitOpen: false, doneOpen: false });
  fakeNow += 180;
  renderTree({ run: ["r1", "r3", "r2"], wait: ["w1"], done: ["d1"], waitOpen: false, doneOpen: false });
  expect([...host.querySelectorAll<HTMLElement>("[data-plates] .ck-plate:not(.ck-plate-closing)")].map((p) => p.dataset.of)).toEqual(["r2"]);
  await act(async () => { for (const resolve of resolvers.splice(0)) resolve(); await Promise.resolve(); });

  // 4. Clean settlement (G12): no plates, no lines, no data-moving
  expect(host.querySelector(".tree-test")!.hasAttribute("data-moving")).toBe(false);
  expect(host.querySelectorAll("[data-plates] > *")).toHaveLength(0);
  expect(settled).toBeGreaterThan(0);

  // 5. Reduced motion still fires onSettled immediately (G11 / S1-reduced-46)
  reduced = true;
  const beforeReducedSettled = settled;
  renderTree({ run: ["r1", "r3", "r2"], wait: ["w1"], done: ["d1"], waitOpen: false, doneOpen: true });
  expect(settled).toBe(beforeReducedSettled + 1);
  expect(host.querySelector(".tree-test")!.hasAttribute("data-moving")).toBe(false);
});

it("tree mode: gives the keyboard back to a fold's dots, not to its row, where a change drew their unit anew", () => {
  const draw = (wrapped: boolean) => {
    const unit = <div data-flip="o" data-h={44}><button type="button">row</button><button type="button" data-fold-dots="x:o">dots</button></div>;
    act(() => root.render(<Glide tree order={String(wrapped)} className="tree-test">{wrapped ? <section>{unit}</section> : unit}</Glide>));
  };
  draw(false);
  const dots = () => host.querySelector<HTMLButtonElement>("[data-fold-dots]")!;
  dots().focus();
  const before = dots();
  draw(true);
  expect([dots() === before, document.activeElement === dots()]).toEqual([false, true]);
});

it("tree mode: ends a moving trunk where the stylesheet turns it into its row (--ut-elbow-top), else at the row's data-elbow-y", () => {
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const units = [...host.querySelectorAll<HTMLElement>("[data-flip]")];
    const top = units.slice(0, units.indexOf(this as HTMLElement)).reduce((sum, el) => sum + height(el), 0);
    return this.hasAttribute("data-flip") ? new DOMRect(0, top, 360, height(this)) : new DOMRect(0, 0, 360, 400);
  });
  const draw = (ids: string[], sheet?: string) => act(() => root.render(
    <Glide tree order={ids.join()} className="tree-test">
      <div data-flip="root" data-trunk-x="15.5" data-trunk-start="30" data-h={40} />
      {ids.map((id) => <div key={id} data-flip={id} data-up="root" data-elbow-y="16" style={sheet ? { "--ut-elbow-top": sheet } as CSSProperties : undefined} data-h={44} />)}
    </Glide>,
  ));
  /** Where the root's line ends once the list has moved to `ids`, with the row's turn-off set by the sheet or not. */
  const trunkEnd = (ids: string[], sheet?: string) => {
    running = [];
    draw(ids, sheet);
    const line = running.findLast((r) => r.target.classList.contains("ck-trunk-line"))!;
    const last = String(line.frames.at(-1)!.transform);
    return number(last, /translateY\((-?[\d.]+)px\)/, NaN) + 100 * number(last, /scaleY\(([\d.]+)\)/, NaN);
  };
  // the rows start 40 px down: the last one, at 84 px, takes its line 12.5 px into it
  draw(["a"], "12px");
  expect(trunkEnd(["a", "b"], "12px")).toBeCloseTo(40 + 44 + 12.5, 1);
  expect(trunkEnd(["b", "a"])).toBeCloseTo(40 + 44 + 16, 1);
});

it("tree mode: a fold drawn whole ends its trunk at its last row's turn-off, however tall the row; one still drawing runs to its edge", () => {
  const rows = () => [...host.querySelectorAll<HTMLElement>("[data-flip], [data-sheet]")];
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    if (!this.matches("[data-flip], [data-sheet]")) return new DOMRect(0, 0, 360, 600);
    const inSheet = this.parentElement!.closest<HTMLElement>("[data-sheet]"), list = rows().filter((el) => !el.parentElement!.closest("[data-sheet]"));
    let top = list.slice(0, list.indexOf((inSheet ?? this) as HTMLElement)).reduce((sum, el) => sum + height(el), 0);
    for (const el of inSheet?.querySelectorAll("[data-flip]") ?? []) { if (el === this) break; top += height(el); }
    return new DOMRect(0, top, 360, height(this));
  });
  const draw = (open: boolean, unit: number) => act(() => root.render(
    <Glide tree order={String(open)} className="tree-test">
      <div data-flip="root" data-trunk-x="15.5" data-trunk-start="30" data-h={40} />
      <div data-flip="head" data-up="root" data-trunk-start="26" data-h={32} />
      {open && <div data-sheet="head" data-h={unit}><div data-flip="one" data-up="head" data-elbow-y="12.5" data-h={56} /></div>}
    </Glide>,
  ));
  /** Where the head's line ends on the last frame of the fold opening. */
  const openEnd = (unit: number) => {
    draw(false, unit);
    running = [];
    draw(true, unit);
    const line = running.findLast((r) => (r.target as HTMLElement).dataset.line === "head")!;
    const last = String(line.frames.at(-1)!.transform);
    return number(last, /translateY\((-?[\d.]+)px\)/, NaN) + 100 * number(last, /scaleY\(([\d.]+)\)/, NaN);
  };
  // the sheet starts at 72 px: drawn whole its line ends at the row's turn-off; with room for more rows under it, at its edge
  expect(openEnd(56)).toBeCloseTo(72 + 12.5, 1);
  expect(openEnd(56 + 320)).toBeCloseTo(72 + 56 + 320, 1);
});
