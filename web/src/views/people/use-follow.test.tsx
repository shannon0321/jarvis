// @vitest-environment jsdom
// The chat follows its newest line, and leaves what is being read where it is when something comes above it.
import { act, createElement, useRef } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useFollow } from "./use-follow";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

afterEach(() => { document.body.innerHTML = ""; });

describe("following a chat", () => {
  it("keeps what is read in place when older lines come above or something takes room over the lines", () => {
    let scrollTop = 0, height = 1000, above = 0;
    let follow: ReturnType<typeof useFollow> | undefined;
    function Probe({ first }: { first: string }) {
      const scroller = useRef<HTMLDivElement>(null), content = useRef<HTMLDivElement>(null);
      follow = useFollow({ scroller, content, first, older: vi.fn(), more: false, onEnd: vi.fn() });
      return createElement("div", { ref: (element: HTMLDivElement | null) => {
        scroller.current = element;
        if (element) Object.defineProperties(element, {
          scrollTop: { configurable: true, get: () => scrollTop, set: (value: number) => { scrollTop = value; } },
          scrollHeight: { configurable: true, get: () => height }, clientHeight: { configurable: true, get: () => 500 },
          offsetTop: { configurable: true, get: () => above },
        });
      } }, createElement("div", { ref: content }));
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
    height = 1300;
    above = 0;
    act(() => root.render(createElement(Probe, { first: "b" })));
    expect(scrollTop).toBe(400);
    act(() => root.unmount());
  });
});
