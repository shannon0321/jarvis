// @vitest-environment jsdom
// Where the composer's panel stands: over whatever its chat keeps over the box (ChatDock.tsx), never across it. jsdom lays
// nothing out, so the box, the dock over it and their places are given here.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { PHONE } from "../../lib/viewport";
import { PickerMenu } from "./PickerMenu";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const BOX = { top: 600, bottom: 700 };
/** The top of what stands over the box, 4 px of it the room of a focus ring. */
let dockTop = 400, dockShown = true, phone = false, fine = true;
let resized: (() => void)[] = [];
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  dockTop = 400; dockShown = true; phone = false; fine = true; resized = [];
  vi.stubGlobal("matchMedia", (q: string) => ({ get matches() { return q === PHONE ? phone : q.includes("fine") && fine; }, media: q, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal("ResizeObserver", class { constructor(run: () => void) { resized.push(run); } observe() {} disconnect() {} });
  Object.defineProperty(HTMLElement.prototype, "offsetParent", { configurable: true, get() { return (this as HTMLElement).parentElement; } });
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return this.hasAttribute("data-chat-dock-above") && dockShown ? BOX.top - dockTop : 0; });
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    if (this.hasAttribute("data-anchor")) return new DOMRect(0, BOX.top, 800, BOX.bottom - BOX.top);
    if (this.hasAttribute("data-chat-dock-above")) return new DOMRect(0, dockTop, 800, BOX.top - dockTop);
    return new DOMRect();
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  delete (HTMLElement.prototype as { offsetParent?: unknown }).offsetParent;
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** Where the panel's foot is, from the foot of the box's own block, and how much room it is given. */
function open(mode: "plus" | "slash", docked = true) {
  act(() => root.render(
    <div data-chat-dock={docked || undefined}>
      {docked && <div data-chat-dock-above style={{ paddingTop: 4 }} />}
      <div data-anchor><PickerMenu mode={mode} label="rows" items={["a"]} current={0} itemKey={(x) => x} renderRow={(x, p) => <button {...p}>{x}</button>} onHover={() => {}} onPick={() => {}} /></div>
    </div>,
  ));
  const popup = host.querySelector<HTMLElement>("[data-composer-panel], [data-slash-palette]")!;
  return () => [popup.style.bottom, (popup.firstElementChild as HTMLElement).style.getPropertyValue("--picker-room")];
}

it("opens above what stands over the box, the + too, and from the box only where nothing does", () => {
  // the dock's content begins 4 px under its top: 700 - (404 - 8)
  expect(open("slash")()).toEqual(["304px", "388px"]);
  act(() => root.render(null));
  expect(open("plus")()).toEqual(["304px", "388px"]);
  act(() => root.render(null));
  dockShown = false;
  expect(open("slash")()).toEqual(["108px", "584px"]);
  act(() => root.render(null));
  // with a mouse on a wide screen the + grows out of the box
  expect(open("plus")()).toEqual(["0px", "692px"]);
  act(() => root.render(null));
  expect(open("plus", false)()).toEqual(["0px", "692px"]);
});

it("keeps the box and the row under it in sight from the + on a finger's screen", () => {
  dockShown = false;
  phone = true;
  expect(open("plus")()).toEqual(["108px", "584px"]);
  act(() => root.render(null));
  phone = false;
  fine = false;
  expect(open("plus")()).toEqual(["108px", "584px"]);
});

it("lies over the dock only where that leaves it no room", () => {
  dockTop = 150;
  expect(open("slash")()).toEqual(["108px", "584px"]);
});

it("moves as what stands over the box comes while it is open", () => {
  dockShown = false;
  const at = open("slash");
  expect(at()[0]).toBe("108px");
  dockShown = true;
  act(() => resized.forEach((run) => run()));
  expect(at()[0]).toBe("304px");
});
