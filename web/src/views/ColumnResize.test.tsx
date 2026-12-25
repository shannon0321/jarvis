// @vitest-environment jsdom
// The full sidebar's right edge and the task rail's left one (views/ColumnResize.tsx): each draws its column's width into
// the column's CSS variable, moves it on each pointer step without rendering anything above it, keeps the width at the end
// of the drag, and leaves the page and what stands on its other side their room.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { CHAT_MIN, PANEL_MIN, railColumn, SIDEBAR_RAIL_WIDTH, sidebarColumn, toggleSidebarColumn } from "../lib/layout";
import { COLUMN_VAR, RailResize, SidebarResize } from "./ColumnResize";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
let renders = 0;

// stands in for the shell: counts its own renders, holds the column the handle sizes
function Column({ beside = 0 }: { beside?: number }) {
  renders++;
  return (
    <div id="col" data-testid="col">
      <SidebarResize column="col" beside={beside} />
    </div>
  );
}

const col = () => host.querySelector<HTMLElement>('[data-testid="col"]')!;
const handle = () => host.querySelector<HTMLElement>('[role="separator"]')!;
const drawn = () => col().style.getPropertyValue(COLUMN_VAR);
const pointer = (target: EventTarget, type: string, clientX: number) =>
  act(() => void target.dispatchEvent(new PointerEvent(type, { clientX, pointerId: 1, button: 0, bubbles: true })));
const setWindow = (w: number) => {
  Object.defineProperty(window, "innerWidth", { configurable: true, value: w });
  act(() => void dispatchEvent(new Event("resize")));
};

beforeEach(() => {
  localStorage.clear();
  sidebarColumn.reset();
  Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
  renders = 0;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("the sidebar's resize handle", () => {
  it("draws the default width, labelled and bound to the column", () => {
    act(() => root.render(<Column />));
    expect(drawn()).toBe(`${sidebarColumn.first}px`);
    expect(handle().getAttribute("aria-valuenow")).toBe(String(sidebarColumn.first));
    expect(handle().getAttribute("aria-controls")).toBe("col");
    // localized (tests run in Chinese)
    expect(handle().getAttribute("aria-label")).toBe("拖动调整侧边栏宽度");
  });

  it("moves the column on each step without rendering the shell, and keeps the width at the end", () => {
    act(() => root.render(<Column />));
    const before = renders;
    pointer(handle(), "pointerdown", 284);
    pointer(window, "pointermove", 300);
    pointer(window, "pointermove", 340);
    pointer(window, "pointermove", 360);
    expect(drawn()).toBe("360px");
    expect(sidebarColumn.get()).toBe(sidebarColumn.first);
    pointer(window, "pointerup", 360);
    expect(sidebarColumn.get()).toBe(360);
    expect(localStorage.getItem(sidebarColumn.key)).toBe("360");
    expect(drawn()).toBe("360px");
    expect(renders).toBe(before);
  });

  it("starts from a remembered width", () => {
    sidebarColumn.set(400);
    act(() => root.render(<Column />));
    expect(drawn()).toBe("400px");
  });

  it("leaves the chat its width beside a side panel or the task column, and comes back when there is room", () => {
    sidebarColumn.set(480);
    act(() => root.render(<Column />));
    expect(drawn()).toBe("480px");
    setWindow(1180);
    act(() => root.render(<Column beside={PANEL_MIN} />));
    expect(drawn()).toBe(`${1180 - CHAT_MIN - PANEL_MIN}px`);
    // the narrowest window with columns: all three at their least
    setWindow(1024);
    expect(drawn()).toBe(`${sidebarColumn.min}px`);
    expect(1024 - sidebarColumn.min - PANEL_MIN).toBe(CHAT_MIN);
    // the task rail stands from 1280 on, and gives way before the sidebar does
    setWindow(1280);
    act(() => root.render(<Column beside={railColumn.min} />));
    expect(1280 - CHAT_MIN - railColumn.min).toBeGreaterThanOrEqual(sidebarColumn.max);
    expect(drawn()).toBe("480px");
    act(() => root.render(<Column />));
    expect(drawn()).toBe("480px");
    // the remembered width is still the one asked for
    expect(sidebarColumn.get()).toBe(480);
  });

  it("resets on a double-click", () => {
    sidebarColumn.set(420);
    act(() => root.render(<Column />));
    act(() => void handle().dispatchEvent(new MouseEvent("dblclick", { bubbles: true })));
    expect(drawn()).toBe(`${sidebarColumn.first}px`);
    expect(localStorage.getItem(sidebarColumn.key)).toBeNull();
  });
});

describe("the task rail's resize handle", () => {
  function Rail() {
    renders++;
    return <div id="col" data-testid="col"><RailResize column="col" /></div>;
  }
  beforeEach(() => { railColumn.reset(); });

  it("widens as its left edge is dragged away from it, without rendering the shell, and keeps the width in this browser", () => {
    act(() => root.render(<Rail />));
    expect(drawn()).toBe(`${railColumn.first}px`);
    expect([handle().getAttribute("aria-controls"), handle().getAttribute("aria-label"), handle().getAttribute("aria-valuenow")]).toEqual(["col", "拖动调整任务栏宽度", String(railColumn.first)]);
    const before = renders;
    pointer(handle(), "pointerdown", 1068);
    pointer(window, "pointermove", 1020);
    pointer(window, "pointermove", 988);
    expect([drawn(), railColumn.get()]).toEqual(["452px", railColumn.first]);
    pointer(window, "pointerup", 988);
    expect([drawn(), railColumn.get(), localStorage.getItem("persona.railWidth")]).toEqual(["452px", 452, "452"]);
    expect(renders).toBe(before);
    // the sidebar's own width is another one
    expect(sidebarColumn.get()).toBe(sidebarColumn.first);
  });

  it("stops at its least and its most", () => {
    act(() => root.render(<Rail />));
    const drag = (to: number) => { pointer(handle(), "pointerdown", 1000); pointer(window, "pointermove", to); pointer(window, "pointerup", to); };
    drag(1900);
    expect(drawn()).toBe(`${railColumn.min}px`);
    drag(100);
    expect(drawn()).toBe(`${railColumn.max}px`);
    expect([handle().getAttribute("aria-valuemin"), handle().getAttribute("aria-valuemax")]).toEqual([String(railColumn.min), String(railColumn.max)]);
  });

  it("starts from a remembered width, gives way to the sidebar and the chat in a smaller window, and comes back", () => {
    railColumn.set(560);
    sidebarColumn.set(400);
    act(() => root.render(<Rail />));
    expect(drawn()).toBe("560px");
    setWindow(1280);
    expect(drawn()).toBe(`${1280 - CHAT_MIN - 400}px`);
    // the sidebar folded to its icons leaves it more
    act(() => toggleSidebarColumn());
    expect(drawn()).toBe(`${Math.min(railColumn.max, 1280 - CHAT_MIN - SIDEBAR_RAIL_WIDTH)}px`);
    act(() => toggleSidebarColumn());
    setWindow(1440);
    expect(drawn()).toBe("560px");
    expect(railColumn.get()).toBe(560);
  });

  it("goes back to its first width on a double-click, and moves by the arrow keys", () => {
    railColumn.set(500);
    act(() => root.render(<Rail />));
    act(() => void handle().dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true })));
    expect(drawn()).toBe("516px");
    act(() => void handle().dispatchEvent(new MouseEvent("dblclick", { bubbles: true })));
    expect([drawn(), localStorage.getItem("persona.railWidth")]).toEqual([`${railColumn.first}px`, null]);
  });
});
