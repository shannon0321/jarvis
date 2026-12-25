// @vitest-environment jsdom
// A long work summary: its unread steps are fetched, a search hit or a jump to a call inside opens it, and its rows keep
// their elements when it grows into a window.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Step } from "../../lib/timeline-types";
import type { WorkGroupNode, WorkNode } from "../../lib/work-groups";
import { forgetExpanded } from "./expanded";
import { openToCall, useCallSeeker } from "./jump";
import { clearReveal, revealItem } from "./search-reveal";
import { forgetRowHeights } from "./row-heights";
import { TranscriptViewport, WINDOW_MIN_ROWS } from "./transcript-window";
import { WorkGroup, type WorkProps } from "./WorkGroup";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const T0 = Date.parse("2026-11-04T10:00:00Z");
const at = (s: number) => new Date(T0 + s * 1000).toISOString();
const tool = (n: number): Step => ({
  kind: "tool", id: `t${n}#0`,
  use: { id: `t${n}#0`, seq: n, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${n}`, tool_input: { command: `make step-${n}` }, ts: at(n) },
  result: { id: `t${n}-r#0`, seq: n, role: "user", kind: "tool_result", tool_use_id: `c-${n}`, text: "ok", ts: at(n) },
  images: [],
});
const steps = (from: number, count: number): WorkNode[] => Array.from({ length: count }, (_, i) => ({ kind: "step", step: tool(from + i) }));
const flat = (count: number, live = false): WorkGroupNode => ({ kind: "group", id: "work-big", children: steps(1, count), live, startedAt: T0 });
const props: WorkProps = { mid: "m", sid: "s", scope: "big:", expandFold: async () => {} };
/** An exchange's work as SegmentView draws it: its groups answer "Jump to the step that started it" (jump.ts). */
function Exchange({ g }: { g: WorkGroupNode }) {
  useCallSeeker(props.scope, [g]);
  return <WorkGroup g={g} p={props} />;
}

let host: HTMLDivElement;
let root: Root;
const rows = () => host.querySelectorAll("[data-work-detail] [data-action-row]").length;
const header = () => host.querySelector<HTMLButtonElement>("[data-work-group] > button")!;
const toggle = () => act(() => header().click());

beforeEach(() => {
  vi.useFakeTimers();
  forgetExpanded();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  clearReveal();
  vi.useRealTimers();
});

describe("a long work summary", () => {
  it("offers to load the unread fold after a successful bounded batch", async () => {
    const g = flat(0);
    g.children = [{ kind: "step", step: { kind: "fold", id: "fold:step", item: {
      id: "fold:step", seq: 1, role: "assistant", kind: "fold", fold: { through_seq: 21, items: 21, tools: 21, thoughts: 0 },
    } } }];
    let calls = 0;
    const expandFold: WorkProps["expandFold"] = async (_, __, batch) => {
      calls++;
      if (batch && "resume" in batch && batch.resume) {
        root.render(<WorkGroup g={flat(21)} p={{ ...props, expandFold }} />);
        return true;
      }
      if (batch && "onMore" in batch) batch.onMore();
      return false;
    };
    act(() => root.render(<WorkGroup g={g} p={{ ...props, expandFold }} />));
    await act(async () => header().click());
    expect(host.querySelector('[role="status"]')?.textContent).toContain("还有更多步骤可加载");
    const load = [...host.querySelectorAll("button")].find((button) => button.textContent === "加载更多步骤")!;
    await act(async () => load.click());
    expect(calls).toBe(2);
    expect(host.textContent).not.toContain("加载更多步骤");
    expect(rows()).toBe(21);
  });

  it("opens for a search hit deep inside it", () => {
    act(() => root.render(<WorkGroup g={flat(300)} p={props} />));
    act(() => revealItem("big:", "t290#0"));
    expect(header().getAttribute("aria-expanded")).toBe("true");
    expect(rows()).toBe(300);
    expect(host.querySelector('[data-items~="t290#0"]')).not.toBeNull();
  });

  it("opens in one update for a jump to a call deep inside it (a background task's notice, a subagent or child link)", () => {
    const g = flat(650);
    act(() => root.render(<Exchange g={g} />));
    let found = false;
    // ChatView.jumpToCall → seekCall → openToCall: the same update opens the group and draws step 600's row
    act(() => void (found = openToCall("big:", "c-600")));
    expect(found).toBe(true);
    expect(header().getAttribute("aria-expanded")).toBe("true");
    expect(rows()).toBe(650);
    expect(host.querySelector('[data-tool-use="c-600"]')).not.toBeNull();
  });

});

describe("an open stretch of work in a chat, growing past the window's limit", () => {
  it("keeps drawing the rows on screen in the elements they had", () => {
    forgetRowHeights();
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 700, 960));
    const scroller = document.createElement("div");
    Object.defineProperties(scroller, { clientHeight: { value: 800 }, clientWidth: { value: 700 } });
    host.append(scroller);
    scroller.append(document.createElement("div"));
    const view = createRoot(scroller.firstElementChild!);
    const viewport = { scroller, register: () => () => {} };
    const draw = (count: number) => act(() => view.render(
      <TranscriptViewport.Provider value={viewport}><WorkGroup g={flat(count, true)} p={props} /></TranscriptViewport.Provider>,
    ));
    try {
      draw(WINDOW_MIN_ROWS - 1);
      toggle();
      const arriving = () => [...host.querySelectorAll("[data-action-row]")].map((row) => row.closest(".motion-arrive") !== null);
      expect(arriving()).not.toContain(true); // the fold brings those it opens on
      draw(WINDOW_MIN_ROWS);
      const before = [...host.querySelectorAll("[data-action-row]")];
      expect(before).toHaveLength(WINDOW_MIN_ROWS);
      expect(host.querySelector("[data-transcript-window]")).toBeNull();
      expect(arriving()).toEqual(before.map((_, i) => i === before.length - 1)); // the one that joins comes in by itself, at once
      expect(host.querySelector<HTMLElement>(".motion-arrive")!.style.animationDelay).toBe("");
      draw(WINDOW_MIN_ROWS + 1);
      expect(host.querySelector('[data-transcript-window="work"]')).not.toBeNull();
      const after = [...host.querySelectorAll("[data-action-row]")];
      expect(after.length).toBeGreaterThan(0);
      for (const [i, row] of after.entries()) expect(row).toBe(before[i]);
      expect(arriving()).not.toContain(true); // and none as the reader scrolls
    } finally {
      act(() => view.unmount());
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    }
  });
});
