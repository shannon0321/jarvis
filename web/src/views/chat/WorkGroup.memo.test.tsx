// @vitest-environment jsdom
// A streamed delta re-renders its SegmentView (the `streaming` prop changes), but not the steps of its turn: their
// props stay the same objects, so StepView and FreshAnswer skip. Words that just came in still learn it
// (fresh-words.ts): only those words, and no others.
import { act, type ComponentProps } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// every render of the agent's persisted words (Answer draws them through Markdown with `fade` given, set or not): counted
const drawn = vi.hoisted(() => [] as { text: string; fade?: boolean }[]);
vi.mock("../../ui/Markdown", async (load) => {
  const real = await load<typeof import("../../ui/Markdown")>();
  const { createElement } = await import("react");
  return { ...real, Markdown: (p: ComponentProps<typeof real.Markdown>) => (!p.streaming && "fade" in p && drawn.push({ text: p.text, fade: p.fade }), createElement(real.Markdown, p)) };
});

// every render of a stretch of work that had something new to say
const summaries = vi.hoisted(() => vi.fn<(group: { id: string }) => void>());
vi.mock("../../lib/work-groups", async (load) => {
  const real = await load<typeof import("../../lib/work-groups")>();
  return { ...real, groupSummary: (...args: Parameters<typeof real.groupSummary>) => (summaries(args[0]), real.groupSummary(...args)) };
});

import { emptyTaskIndex } from "../../lib/tasks";
import type { Item } from "../../lib/types";
import type { Segment, Step } from "../../lib/timeline-types";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { addFreshWords, resetFreshWords } from "./fresh-words";
import { forgetRowHeights } from "./row-heights";
import { SegmentView } from "./SegmentView";
import { TranscriptViewport } from "./transcript-window";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const T0 = Date.parse("2026-11-04T10:00:00Z");
const at = (s: number) => new Date(T0 + s * 1000).toISOString();
const text = (n: number): Step => {
  const item = { id: `a${n}#0`, seq: n, role: "assistant", kind: "text", text: `words ${n}`, ts: at(n) } as Item;
  return { kind: "text", id: item.id, item };
};
const tool = (n: number): Step => ({
  kind: "tool",
  id: `t${n}#0`,
  use: { id: `t${n}#0`, seq: n, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${n}`, tool_input: { command: `echo ${n}` }, ts: at(n) },
  result: { id: `t${n}-r#0`, seq: n, role: "user", kind: "tool_result", tool_use_id: `c-${n}`, text: "ok", ts: at(n) },
  images: [],
});

// a live turn: words between tool calls, each piece of words in the open
const steps = [1, 3, 5, 7, 9].flatMap((n) => [text(n), tool(n + 1)]);
const seg: Segment = { id: "seg", steps, tools: 5, thoughts: 0, replies: 5, folds: [], start: at(0) };
const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "" };
const expandFold = async () => {};

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  drawn.length = 0;
  summaries.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  resetFreshWords("m", "s");
});

function draw(streaming?: string) {
  act(() =>
    root.render(
      <ChatContext.Provider value={ctx}>
        <SegmentView seg={seg} live mid="m" sid="s" streaming={streaming} expandFold={expandFold} />
      </ChatContext.Provider>,
    ),
  );
}

describe("an exchange at work", () => {
  const groups = () => [...host.querySelectorAll<HTMLElement>("[data-work-group]")];
  const show = (value: Segment, live: boolean, viewport?: ComponentProps<typeof TranscriptViewport.Provider>["value"], context = ctx) => act(() => root.render(
    <TranscriptViewport.Provider value={viewport ?? null}><ChatContext.Provider value={context}>
      <SegmentView seg={value} live={live} mid="m" sid="s" expandFold={expandFold} />
    </ChatContext.Provider></TranscriptViewport.Provider>,
  ));
  // what the transcript hands over on a push: the same items in new steps
  const fresh = (list: Step[]): Segment => ({ ...seg, steps: list.map((step) => ({ ...step })) });

  it("draws only the stretch a new step landed in", () => {
    show(fresh(steps), true);
    const before = summaries.mock.calls.length;
    show(fresh([...steps, tool(11)]), true);
    // the live stretch, once for its new step
    expect(summaries.mock.calls.slice(before).map(([group]) => group.id)).toEqual(["work-10.0"]);
  });

  it("draws no stretch for a push about a subagent", () => {
    show(fresh(steps), true);
    const before = summaries.mock.calls.length;
    show(fresh(steps), true, undefined, { ...ctx, subagents: [{ id: "helper", running: true, tokens: 100 }] as ChatContextValue["subagents"] });
    expect(summaries.mock.calls).toHaveLength(before);
  });

  it("keeps a long exchange's words and work on screen as the same elements when its turn ends", () => {
    forgetRowHeights();
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 700, 960));
    Object.defineProperties(host, { clientHeight: { value: 400 }, clientWidth: { value: 700 } });
    const viewport = { scroller: host, register: () => () => {} };
    const long = Array.from({ length: 20 }, (_, i) => [text(i * 2 + 1), tool(i * 2 + 2)]).flat();
    try {
      show(fresh(long), true, viewport);
      const words = [...host.querySelectorAll("[data-answer]")];
      const work = groups();
      expect([words.length, work.length]).toEqual([20, 20]); // still being written: every row is drawn
      show(fresh(long), false, viewport);
      expect(host.querySelector('[data-transcript-window="work"]')).not.toBeNull();
      const kept = [...host.querySelectorAll("[data-answer]")];
      expect(kept.length).toBeGreaterThan(2);
      expect(kept.length).toBeLessThan(20);
      expect(kept).toEqual(words.slice(0, kept.length));
      expect(kept.every((el, i) => el === words[i])).toBe(true);
      expect(groups().every((el, i) => el === work[i])).toBe(true);
    } finally {
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    }
  });
});

describe("Words memo", () => {
  it("a streamed delta does not re-render the words already there", () => {
    draw("w");
    // every paragraph stays in the open while the live words stream after them
    expect(drawn.map((d) => d.text)).toEqual(["words 1", "words 3", "words 5", "words 7", "words 9"]);
    expect(host.querySelector("[data-work-detail]")).toBeNull();
    drawn.length = 0;
    for (let i = 0; i < 10; i++) draw("w" + "x".repeat(i + 1));
    expect(drawn).toHaveLength(0);
    expect(host.querySelector('[data-answer="streaming"]')).not.toBeNull();
  });

  it("words that just came in learn it, and no other words render", () => {
    draw();
    drawn.length = 0;
    act(() => addFreshWords("m", "s", ["a9#0"]));
    expect(drawn).toEqual([{ text: "words 9", fade: true }]);
    // the same words in another chat are not these
    act(() => addFreshWords("m", "other", ["a7#0"]));
    expect(drawn).toHaveLength(1);
  });
});
