// @vitest-environment jsdom
// The chat follows its newest line, and leaves what is being read where it is when something comes above it.
import { act, createElement, useRef } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useFollow } from "./use-follow";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

afterEach(() => { vi.unstubAllGlobals(); document.body.innerHTML = ""; });

describe("following a chat", () => {
  it("keeps what is read in place when older lines come above or something takes room over the lines", () => {
    let scrollTop = 0, height = 1000, above = 0, rowBottom = 200;
    let resize!: () => void;
    vi.stubGlobal("ResizeObserver", class {
      constructor(callback: () => void) { resize = callback; }
      observe() {}
      disconnect() {}
    });
    let follow: ReturnType<typeof useFollow> | undefined;
    function Probe({ first }: { first: string }) {
      const scroller = useRef<HTMLDivElement>(null), content = useRef<HTMLDivElement>(null);
      follow = useFollow({ scroller, content, first, older: vi.fn(), more: false, onEnd: vi.fn() });
      return createElement("div", { ref: (element: HTMLDivElement | null) => {
        scroller.current = element;
        if (element) Object.defineProperties(element, {
          getBoundingClientRect: { configurable: true, value: () => new DOMRect(0, above, 100, 500) },
          scrollTop: { configurable: true, get: () => scrollTop, set: (value: number) => { scrollTop = value; } },
          scrollHeight: { configurable: true, get: () => height }, clientHeight: { configurable: true, get: () => 500 },
        });
      } }, createElement("div", { ref: content },
        createElement("div", { key: first, ref: (row: HTMLDivElement | null) => {
          if (row) row.getBoundingClientRect = () => new DOMRect(0, above + 115 - scrollTop, 100, 40);
        } }),
        createElement("div", { "data-line": "kept", ref: (row: HTMLDivElement | null) => {
          if (row) row.getBoundingClientRect = () => new DOMRect(0, above + rowBottom - scrollTop - 40, 100, 40);
        } })));
    }
    const host = document.body.appendChild(document.createElement("div")), root = createRoot(host);
    act(() => root.render(createElement(Probe, { first: "a" })));
    // at the end it follows; then the reader goes back up
    scrollTop = 100;
    act(() => follow!.onScroll());
    // a strip appears over the lines: the line read stays where it is on screen
    above = 40;
    act(() => root.render(createElement(Probe, { first: "a" })));
    expect(scrollTop).toBe(140);
    // and older lines come above at the same time as it goes
    rowBottom += 300;
    height += 300;
    above = 0;
    act(() => root.render(createElement(Probe, { first: "b" })));
    expect(scrollTop).toBe(400);
    // A private block above finishes laying out while more lines arrive below.
    rowBottom -= 10;
    height += 120;
    resize();
    expect(scrollTop).toBe(390);
    scrollTop = height - 500;
    act(() => follow!.onScroll());
    follow!.hold(host.querySelector("[data-line]")!);
    height += 180;
    resize();
    expect(scrollTop).toBe(920);
    rowBottom += 60;
    height += 100;
    resize();
    expect(scrollTop).toBe(980);
    // The browser reports that correction before the prepended page finishes laying out.
    act(() => follow!.onScroll());
    rowBottom -= 10;
    resize();
    expect(scrollTop).toBe(970);
    scrollTop = height - 500;
    act(() => follow!.onScroll());
    expect(follow!.atEnd.current).toBe(true);
    const button = host.querySelector("[data-line]")!;
    button.setAttribute("aria-expanded", "true");
    follow!.hold(button);
    height = 430;
    scrollTop = 0;
    button.setAttribute("aria-expanded", "false");
    resize();
    expect(follow!.atEnd.current).toBe(true);
    height = 660;
    resize();
    expect(scrollTop).toBe(660);
    act(() => root.unmount());
  });
});
