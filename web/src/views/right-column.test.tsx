// @vitest-environment jsdom
// The column on the page's right comes, goes and gives its place to the other as one movement (right-column.ts): one edge, the page
// after it, and nothing left behind. The widths here are those of a 1440 px window with the sidebar open.
import { act, useLayoutEffect, useRef, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toggleSidebarColumn, useLayout } from "../lib/layout";
import { RightColumn } from "./right-column";
import { useSidebarFold } from "./sidebar-fold";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface Run { target: HTMLElement; from: number; to: number; ended: boolean; end: () => void }
const RAIL = 372, PANEL = 600, SIDE = 284, WORDS = 820;
let host: HTMLDivElement, root: Root, runs: Run[], frames: (() => void)[], reduced: boolean;
/** How far a part is seen from where it stands, half way through a movement; a movement that is stopped takes it along. */
let seen: Map<Element, number>;

const standing = () => host.querySelector<HTMLElement>("[data-stage] > :is([data-rail], aside):not([inert])");
const leaving = () => host.querySelector<HTMLElement>("[data-stage] > [inert]");
const width = (column: Element | null) => !column ? 0 : column.localName === "aside" ? PANEL : RAIL;
const sliding = () => host.querySelector<HTMLElement>("[data-app-shell]")!.dataset.sliding;
/** Where the browser would draw it. */
function box(el: Element): { left: number; width: number } {
  const left = getComputedStyle(host).getPropertyValue("--folded") ? 56 : SIDE, page = 1440 - left - width(standing()), words = Math.min(WORDS, page);
  if (el.matches("aside, [data-rail]")) return { left: 1440 - width(el), width: width(el) };
  if (el.matches("main")) return { left, width: page };
  if (el.matches("[data-chat-content], [data-chat-dock]")) return { left: left + (page - words) / 2, width: words };
  if (el.matches("[data-strip]")) return { left: left + (page - Math.min(620, page - 24)) / 2, width: Math.min(620, page - 24) };
  if (el.matches("[data-chat-title-row] + div > *")) return { left: left + page - 40, width: 28 };
  return { left: left + 16, width: 100 };
}

function Panel({ children }: { children: ReactNode }) {
  const at = useRef<HTMLElement>(null);
  // as SidePanel does, it measures its room as it comes and is drawn a second time before it is seen
  useLayoutEffect(() => { at.current!.dataset.measured = ""; }, []);
  return <aside ref={at}>{children}</aside>;
}
function Sidebar() {
  const column = useRef<HTMLDivElement>(null), folded = useLayout().sidebarCollapsed;
  host.style.setProperty("--folded", folded ? "1" : "");
  useSidebarFold(column, folded);
  return <div ref={column} data-sidebar-column><aside /></div>;
}
const draw = (column: "" | "rail" | "panel", page = "a") => act(async () => root.render(
  <div data-app-shell><div data-stage>
    <Sidebar />
    <main>
      <header><div data-chat-title-row /><div><button type="button" id="end" /></div></header>
      {column !== "rail" && <div data-strip />}
      <div data-chat-scroll><div data-chat-content /></div>
      <div data-chat-dock><button type="button" data-jump-pill /></div>
    </main>
    {column === "panel" && <Panel><iframe title="page" src="about:blank" /><ul data-list /></Panel>}
    {column === "rail" && <div data-rail="standing" />}
    <RightColumn page={page} column={column} />
  </div></div>));
const paint = () => act(async () => { frames.splice(0).forEach((frame) => frame()); });
const end = () => act(async () => { runs.forEach((run) => run.end()); });
/** The movement on its way, as [what, from, to]. */
const moves = () => runs.filter((run) => !run.ended).map(({ target, from, to }) => [target.id || Object.keys(target.dataset).filter((k) => k !== "measured")[0] || target.localName, from, to]);

beforeEach(() => {
  runs = [];
  frames = [];
  seen = new Map();
  reduced = false;
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  vi.stubGlobal("innerWidth", 1440);
  vi.stubGlobal("requestAnimationFrame", (frame: () => void) => frames.push(frame));
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduced-motion") && reduced, addEventListener() {}, removeEventListener() {} }));
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) { return this.matches("[data-sidebar-column]") ? SIDE : box(this).width; });
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const { left, width } = box(this), by = seen.get(this) ?? 0;
    return { left: left + by, right: left + by + width, width, top: 0, bottom: 900, height: 900, x: left + by, y: 0, toJSON: () => ({}) };
  });
  // jsdom has the property alone; in a browser it is the attribute, which the column is told apart by
  Object.defineProperty(HTMLElement.prototype, "inert", { configurable: true, get(this: Element) { return this.hasAttribute("inert"); }, set(this: Element, on: boolean) { this.toggleAttribute("inert", on); } });
  Object.assign(Element.prototype, {
    animate(this: HTMLElement, [first, last]: Keyframe[]) {
      const px = (frame: Keyframe) => Number(/translateX\((-?[\d.]+)px\)/.exec(String(frame.transform))?.[1] ?? 0);
      const run: Run = { target: this, from: px(first), to: px(last), ended: false, end: () => {} };
      const finished = new Promise((resolve, reject) => { run.end = () => { run.ended = true; resolve(undefined); }; Object.assign(run, { stop: () => { run.ended = true; for (const el of [this, ...this.querySelectorAll("*")]) seen.delete(el); reject(new Error("stopped")); } }); });
      finished.catch(() => {});
      runs.push(run);
      return { finished, cancel: (run as Run & { stop: () => void }).stop };
    },
    getAnimations: () => [],
    scrollTo(this: Element, { top }: ScrollToOptions) { this.scrollTop = top!; },
  });
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  for (const key of ["animate", "getAnimations", "scrollTo"] as const) delete (Element.prototype as Partial<Element>)[key];
  delete (HTMLElement.prototype as Partial<HTMLElement>).inert;
});

describe("the column on the page's right", () => {
  it("rides in from the window's edge, and every part of the page goes along by as much as it moved", async () => {
    await draw("");
    await paint();
    await draw("rail");
    // 1156 px of page become 784: the words 168 px to the left, what stands at the header's end 372
    expect(moves()).toEqual([["end", 372, 0], ["chatScroll", 168, 0], ["chatDock", 168, 0], ["rail", 372, 0]]);
    expect(sliding()).toBe("in");
    await end();
    expect(sliding()).toBeUndefined();
  });

  it("goes as it stood, for the eyes alone: scrolled where it was, its pages not loaded again, out of reach; and then it is gone", async () => {
    await draw("panel");
    await paint();
    const panel = standing()!, list = panel.querySelector("[data-list]")!, remove = Node.prototype.removeChild;
    list.scrollTop = 240;
    // a browser forgets how far a box was scrolled once it is out of the page; jsdom does not
    vi.spyOn(Node.prototype, "removeChild").mockImplementation(function (this: Node, child) {
      if (child === panel) list.scrollTop = 0;
      return remove.call(this, child) as typeof child;
    });
    await draw("");
    expect(leaving()).toBe(panel);
    expect(panel.getAttribute("aria-hidden")).toBe("true");
    expect(panel.style.width).toBe("600px");
    expect(panel.querySelector("iframe")).toBeNull();
    expect(list.scrollTop).toBe(240);
    expect(moves()).toEqual([["end", -600, 0], ["strip", -256, 0], ["chatScroll", -168, 0], ["chatDock", -168, 0], ["aside", 0, 600]]);
    expect(sliding()).toBe("out");
    await end();
    expect(leaving()).toBeNull();
    expect(sliding()).toBeUndefined();
  });

  it("gives its place to the other on one edge, whichever is the wider, and nothing of the first stays", async () => {
    await draw("rail");
    await paint();
    await draw("panel");
    // the page's words stood at its left edge and stand there now; the strip is new, and comes along with the page's middle
    expect(moves()).toEqual([["end", 228, 0], ["strip", 114, 0], ["aside", 228, 0]]);
    expect(leaving()).toBeNull();
    await end();
    await draw("rail");
    expect(moves()).toEqual([["end", -228, 0], ["rail", -228, 0]]);
    expect(leaving()).toBeNull();
  });

  it("turned back half way, goes on from where it is seen", async () => {
    await draw("rail");
    await paint();
    const rail = standing()!;
    await draw("");
    seen.set(rail, 132);
    seen.set(host.querySelector("[data-chat-scroll]")!, -100).set(host.querySelector("[data-chat-content]")!, -100);
    await draw("rail");
    expect(rail.isConnected).toBe(false);
    expect(moves()).toContainEqual(["rail", 132, 0]);
    expect(moves()).toContainEqual(["chatScroll", 68, 0]);
  });

  it("stands at once where it comes or goes with its page, or in the same frame", async () => {
    await draw("rail", "a");
    await paint();
    await draw("panel", "b");
    // the panel this page was left with opens in the frame the page comes in
    await draw("rail", "b");
    expect(runs).toEqual([]);
    expect(leaving()).toBeNull();
    await paint();
    await draw("", "b");
    expect(leaving()).not.toBeNull();
    // and one still on its way out does not go with to the next page
    await draw("", "c");
    expect(leaving()).toBeNull();
    expect(sliding()).toBeUndefined();
  });

  it("does not move for who asked for less motion", async () => {
    reduced = true;
    await draw("panel");
    await paint();
    await draw("");
    await draw("rail");
    expect(runs).toEqual([]);
    expect(leaving()).toBeNull();
  });

  it("and the sidebar move the page together: the one that starts last takes it on from where it is seen", async () => {
    await draw("rail");
    await paint();
    await draw("");
    const scroll = host.querySelector("[data-chat-scroll]")!, slide = () => runs.filter((run) => run.target === scroll && !run.ended);
    expect(slide()).toHaveLength(1);
    act(() => toggleSidebarColumn());
    expect(slide()).toHaveLength(1);
    act(() => toggleSidebarColumn());
  });
});
