// @vitest-environment jsdom
// A row's menu opens on a right click, on the menu key and under a finger that rests on the row.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { contextMenuProps } from "./context-menu";
import type { MenuAt } from "./menu-model";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement, root: Root, row: HTMLElement, opened: MenuAt[];
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  // what an earlier hold opened is long over
  vi.advanceTimersByTime(60_000);
  opened = [];
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() => root.render(<a href="/x" {...contextMenuProps((at) => opened.push(at))}>row</a>));
  row = host.querySelector("a")!;
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

const send = (type: string, over: Record<string, unknown> = {}) => {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: 40, clientY: 20 });
  for (const [key, value] of Object.entries({ pointerType: "touch", isPrimary: true, ...over })) Object.defineProperty(event, key, { value });
  act(() => { row.dispatchEvent(event); });
  return event;
};

it("opens at the pointer on a right click, and on the row itself for the menu key", () => {
  expect(send("contextmenu").defaultPrevented).toBe(true);
  act(() => { row.dispatchEvent(new KeyboardEvent("keydown", { key: "F10", shiftKey: true, bubbles: true })); });
  expect(opened).toEqual([{ point: { x: 40, y: 20 } }, { anchor: row }]);
});

it("opens once at the shared 450ms threshold and consumes the release", () => {
  send("pointerdown");
  act(() => { vi.advanceTimersByTime(449); });
  expect(opened).toEqual([]);
  act(() => { vi.advanceTimersByTime(1); });
  expect(opened).toEqual([{ anchor: row }]);
  // the browser's own long press comes a little later
  expect(send("contextmenu").defaultPrevented).toBe(true);
  expect(send("touchend").defaultPrevented).toBe(true);
  send("pointerup");
  act(() => { vi.advanceTimersByTime(2000); });
  expect(opened).toHaveLength(1);
  // the next tap is a tap
  send("pointerdown");
  send("pointerup");
  expect(send("touchend").defaultPrevented).toBe(false);
  act(() => { vi.advanceTimersByTime(2000); });
  expect(opened).toHaveLength(1);
});

it("ignores a sibling's scroll but cancels a hold when an ancestor scrolls", () => {
  const sibling = host.appendChild(document.createElement("div"));
  send("pointerdown");
  sibling.dispatchEvent(new Event("scroll"));
  act(() => { vi.advanceTimersByTime(450); });
  expect(opened).toEqual([{ anchor: row }]);

  send("pointerdown");
  host.dispatchEvent(new Event("scroll"));
  act(() => { vi.advanceTimersByTime(450); });
  expect(opened).toHaveLength(1);
});

it("does not for a tap, a scroll, a second finger or a mouse", () => {
  const rest = () => act(() => { vi.advanceTimersByTime(1000); });
  send("pointerdown"); send("pointerup"); rest();
  send("pointerdown"); send("pointercancel"); rest();
  send("pointerdown"); send("pointermove", { clientY: 40 }); rest();
  send("pointerdown", { pointerType: "mouse" }); rest();
  send("pointerdown", { isPrimary: false }); rest();
  expect(opened).toEqual([]);
  // a finger is never quite still
  send("pointerdown"); send("pointermove", { clientY: 24 }); rest();
  expect(opened).toHaveLength(1);
});
