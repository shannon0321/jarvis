// @vitest-environment jsdom
// The clock of the chat's one live line.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { reset } from "../../lib/store";
import { set } from "../../lib/store-state";
import { LiveWorkLine, WorkElapsed, WorkGroup, type WorkProps } from "./WorkGroup";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const props: WorkProps = { mid: "m", sid: "s", scope: "t:", expandFold: async () => {} };
let box: HTMLDivElement;
let root: Root;
beforeEach(() => {
  box = document.createElement("div");
  document.body.append(box);
  root = createRoot(box);
});
afterEach(() => {
  act(() => root.unmount());
  box.remove();
});

describe("the live line's clock", () => {
  it("stands still while the hub is out of reach, and so does the mark before it", () => {
    vi.useFakeTimers();
    const turns = () => box.querySelector("[data-spinner]")!.classList.contains("busy-motion");
    const shown = () => box.querySelector("[data-work-elapsed]")?.textContent;
    try {
      set({ conn: "online" });
      act(() => root.render(<WorkElapsed since={Date.now() - 5000} />));
      act(() => { vi.advanceTimersByTime(3000); });
      expect(shown()).toBe("8s");
      act(() => set({ conn: "offline" }));
      act(() => { vi.advanceTimersByTime(3000); });
      expect(shown()).toBe("8s");
      for (const line of [<LiveWorkLine />, <WorkGroup g={{ kind: "group", id: "work-live", children: [], live: true }} p={props} />]) {
        act(() => { set({ conn: "online" }); root.render(line); });
        expect(turns()).toBe(true);
        act(() => set({ conn: "offline" }));
        expect(turns()).toBe(false);
      }
    } finally {
      vi.useRealTimers();
      reset();
    }
  });

  it("keeps a local send at zero across a late echo from a different wall clock", () => {
    const click = vi.spyOn(performance, "now").mockReturnValue(1000);
    const server = Date.now() - 26_000;
    try {
      act(() => root.render(<WorkElapsed localSince={1000} />));
      expect(box.querySelector("[data-work-elapsed]")?.textContent).toBe("0s");
      click.mockReturnValue(3000);
      act(() => root.render(
        <WorkGroup g={{ kind: "group", id: "work-live", children: [], live: true, startedAt: server - 9000 }}
          p={{ ...props, localClock: { localAt: 1000, serverAt: server } }} />,
      ));
      expect(box.querySelector("[data-work-elapsed]")?.textContent).toBe("2s");
    } finally {
      click.mockRestore();
    }
  });

  it("is gone with the work", () => {
    act(() => root.render(<WorkGroup g={{ kind: "group", id: "work-done", children: [], live: false, startedAt: Date.now() - 5000 }} p={props} />));
    expect(box.querySelector("[data-work-elapsed]")).toBeNull();
  });
});
