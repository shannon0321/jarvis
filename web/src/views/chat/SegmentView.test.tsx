// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { segments } from "../../lib/turn-segments";
import type { Segment } from "../../lib/timeline-types";
import type { Item, Session } from "../../lib/types";
import { ENGINE_DIVIDER_HEIGHT, MODEL_DIVIDER_HEIGHT, segmentHeight, SegmentView } from "./SegmentView";
import { renderToStaticMarkup } from "react-dom/server";
import { reset, upsertSession } from "../../lib/store";
import { forgetExpanded } from "./expanded";
import { CompactionProgress } from "./ChatProgress";
import { isolateBlock, patched } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const liveLineStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  liveLineStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  liveLineStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A finished exchange off screen takes its guessed height (`--seg-est`) until it is
// drawn: the model change divider in it (#5034) is part of that guess, so the chat does not jump when it comes in.
describe("estimate", () => {
  isolateBlock();

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  const user: Item = { id: "u1#0", seq: 1, role: "user", kind: "text", text: "sort the results by time" };

  const call: Item = { id: "t2#0", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "c2", tool_name: "Bash", tool_input: { command: "ls" }, model: "claude-sonnet-4-5" };

  // no answer: the exchange's steps are the very array the view groups, so only the mark differs between the two
  const plain: Segment = segments([user, call])[0];

  const divided: Segment = { ...plain, modelChange: { from: "claude-opus-5-5", to: "claude-sonnet-4-5" } };

  const estimate = () => parseFloat(host.querySelector<HTMLElement>("[data-segment]")!.style.getPropertyValue("--seg-est"));

  // the same callback every time, as the chat passes it: only the exchange changes between draws
  const expandFold = async () => {};

  const draw = (seg: Segment) => act(() => root.render(<SegmentView seg={seg} live={false} mid="m" sid="s" expandFold={expandFold} offscreen />));

  describe("an exchange's guessed height", () => {
    it("adds the divider as drawn, and the gap before the next block", () => {
      expect(MODEL_DIVIDER_HEIGHT).toBe(42.5); // measured in Chrome: 8 + 1 + 4 + 16.5 + 4 + 1 + 8
      const nodes = [{ kind: "group", id: "g", children: [] }] as never[];
      // the exchange's blocks stand 14 px apart (`gap-3.5`, cindy's stream)
      expect(segmentHeight(undefined, nodes, true) - segmentHeight(undefined, nodes)).toBe(Math.round(28 + 42.5 + 14) - 28);
      const msg = segments([user])[0].user;
      expect(segmentHeight(msg, nodes, true) - segmentHeight(msg, nodes)).toBeGreaterThanOrEqual(56);
      expect(segmentHeight(msg, nodes, true) - segmentHeight(msg, nodes)).toBeLessThanOrEqual(57);
    });

    it("adds the engine switch divider folded (#5054) like the model one", () => {
      expect(ENGINE_DIVIDER_HEIGHT).toBe(42.5); // the same row: 8 + 1 + 4 + 16.5 + 4 + 1 + 8
      const nodes = [{ kind: "group", id: "g", children: [] }] as never[];
      const msg = segments([user])[0].user;
      expect(segmentHeight(msg, nodes, false, true) - segmentHeight(msg, nodes)).toBe(segmentHeight(msg, nodes, true) - segmentHeight(msg, nodes));
      const switched: Segment = { ...plain, engineSwitch: { from: "claude", to: "codex", resumed: false, text: "summary" } };
      draw(plain);
      const without = estimate();
      draw(switched);
      expect(host.querySelector("[data-engine-switch]")).not.toBeNull();
      expect(estimate() - without).toBeGreaterThanOrEqual(56);
      expect(estimate() - without).toBeLessThanOrEqual(57);
    });

    it("follows the mark when it comes in or goes", () => {
      draw(plain);
      const without = estimate();
      draw(divided);
      expect(host.querySelector("[data-model-change]")).not.toBeNull();
      expect(estimate() - without).toBeGreaterThanOrEqual(56);
      expect(estimate() - without).toBeLessThanOrEqual(57);
      draw(plain);
      expect(estimate()).toBe(without);
    });
  });
});

describe("history", () => {
  isolateBlock();

  it("renders a completed exchange identically when its history carries turn telemetry", async () => {
    const question: Item = { id: "question#0", seq: 1, role: "user", kind: "text", text: "Did the checks pass?" };
    const answer: Item = { id: "answer#0", seq: 2, role: "assistant", kind: "text", text: "All checks passed." };
    const withTelemetry: Item = {
      ...question,
      turn_telemetry: { turns: 1, tool_calls: 2, wall_ms: 350, output_bytes: 18, token_usage: "unavailable" },
    };
    const host = document.createElement("div");
    const root = createRoot(host);
    const render = async (input: Item) => {
      await act(async () => {
        root.render(<SegmentView seg={segments([input, answer])[0]} live={false} mid="machine" sid="session" expandFold={async () => {}} />);
      });
      await act(() => vi.dynamicImportSettled());
    };
    try {
      await render(question);
      expect(host.textContent).toContain(question.text);
      expect(host.textContent).toContain(answer.text);
      const children = [...host.querySelector("[data-segment]")!.children];

      await render(withTelemetry);
      expect(host.querySelector("details")).toBeNull();
      expect([...host.querySelector("[data-segment]")!.children]).toEqual(children);
    } finally {
      act(() => root.unmount());
    }
  });

  it("shows only the saved uploads for a live input and its cached media slots, in either order", async () => {
    const host = document.createElement("div");
    const root = createRoot(host);
    const base = "segment:part:7@input";
    const input: Item = { id: base + "#0", seq: 7, role: "user", kind: "text", client_msg_id: "send",
      text: "Look\n<attached_images>\n/uploads/a.jpg\npath: /uploads/a.jpg\n</attached_images>" };
    const media = (slot: number): Item => ({ id: base + "#media" + slot, seq: 7, role: "user", kind: "image",
      client_msg_id: "send", image: { mime: "image/jpeg", data: "", lazy: true } });
    const render = async (items: Item[], live: boolean) => {
      const rows = segments(items);
      expect(rows).toHaveLength(1);
      expect(rows[0].user?.rawInput).toEqual(items);
      await act(async () => {
        root.render(<SegmentView seg={rows[0]} live={live} mid="machine" sid="session" expandFold={async () => {}} />);
      });
      return Array.from(host.querySelectorAll<HTMLImageElement>("[data-user-bubble] img"), (img) => {
        const url = new URL(img.src, "https://example.org");
        return [url.pathname.split("/").at(-1), url.searchParams.get("path")];
      });
    };
    try {
      const one = [["thumb", "/uploads/a.jpg"]];
      expect(await render([input], true)).toEqual(one);
      expect(await render([input, media(0)], true)).toEqual(one);
      expect(await render([media(0), input], false)).toEqual(one);
      const two = { ...input, text: "<attached_images>\n/uploads/a.jpg\n/uploads/b.jpg\n</attached_images>" };
      expect(await render([two, media(0), media(1)], false)).toEqual([...one, ["thumb", "/uploads/b.jpg"]]);
      expect(await render([two, media(2)], false)).toEqual([["image", null], ...one, ["thumb", "/uploads/b.jpg"]]);
      expect(await render([media(0)], false)).toEqual([["image", null]]);
    } finally {
      act(() => root.unmount());
    }
  });
});

// A live exchange says that it works with a spinner only, never with a line of words (the owner, 2026-12-01). The
// spinner sits in the mark's place of the stretch at work, while a call runs and between calls, until words come
// after it; then that stretch is done (its mark again), the words stream with nothing under them, and the next work
// opens a new spinning stretch under them. With nothing live to show (the message just went, or the words just landed)
// the spinner stands alone where the next stretch comes. While the context is compacted, its line is the live one.
describe("live line", () => {
  isolateBlock();

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver ??= liveLineStubs.ResizeObserver;
  }));

  beforeAll(() => {
    mediaStub.use = liveLineStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const T0 = Date.parse("2026-12-01T10:00:00Z");

  const at = (s: number) => new Date(T0 + s * 1000).toISOString();

  let seq = 0;

  const item = (x: Partial<Item>, s: number): Item => ({ id: `i${++seq}#0`, seq, ts: at(s), ...x }) as Item;

  const ask = (text: string) => item({ role: "user", kind: "text", text }, 0);

  const call = (n: number, name: string, input: Record<string, unknown>, s: number) =>
    item({ role: "assistant", kind: "tool_use", tool_name: name, tool_use_id: `c${n}`, tool_input: input }, s);

  const result = (n: number, s: number) => item({ role: "user", kind: "tool_result", tool_use_id: `c${n}`, text: "ok" }, s);

  const say = (text: string, s: number) => item({ role: "assistant", kind: "text", text }, s);

  const thought = (text: string, s: number) => item({ role: "assistant", kind: "thinking", text }, s);

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    forgetExpanded();
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(T0 + 20_000);
    upsertSession({ machine_id: "m", session_id: "s", status: "working", state: "working", title: "checks" } as Session);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.useRealTimers();
  });

  const draw = (items: Item[], opts: { live?: boolean; streaming?: string; compacting?: boolean } = {}) =>
    act(() => root.render(<SegmentView seg={segments(items)[0]} live={opts.live ?? true} mid="m" sid="s" streaming={opts.streaming}
      compacting={opts.compacting} expandFold={async () => {}} />));

  const blocks = () => [...host.querySelectorAll<HTMLElement>("[data-segment] > [data-words], [data-segment] > [data-work-group]")];

  /** What the exchange draws after its message, in order: words, a stretch by its state, the lone spinner as "pending". */
  const shape = () => blocks().map((el) => (el.hasAttribute("data-words") ? "words" : el.hasAttribute("data-work-pending") ? "pending" : el.getAttribute("data-work-group")));

  const spinners = () => host.querySelectorAll("[data-spinner]").length;

  const heading = () => host.querySelector('[data-work-group="live"] > button [data-work-heading]')?.textContent;

  /** The spinner's slot in a line of work: a stretch's header and the lone spinner put it in the same place. */
  const slot = (line: Element) => line.querySelector('[data-work-state="live"]')?.className;

  /** Words a person sees in a line (the screen reader's words and the clock aside). */
  const shownWords = (line: Element) => [...line.querySelectorAll(".bg-clip-text")].map((w) => w.textContent).join("");

  const noWorkingWords = () => {
    expect(host.textContent).not.toContain("正在工作");
    expect(host.textContent).not.toContain("Working");
  };

  describe("a stretch at work keeps the spinner in its mark's place", () => {
    it("while its call runs and between its calls, the one live line, with no line saying it works", () => {
      const asked = ask("Run the checks");
      const running = [asked, call(1, "Bash", { command: "npm test" }, 1)];
      draw(running);
      expect(shape()).toEqual(["live"]);
      const stretch = blocks()[0];
      expect(stretch.querySelector(':scope > button [data-work-state="live"] [data-spinner]')).not.toBeNull();
      expect(heading()).toBe("npm test");
      expect(spinners()).toBe(1);
      noWorkingWords();

      // the call is done and the next one is not in yet: the same stretch, still spinning, in place and in the same words
      const between = [...running, result(1, 3)];
      draw(between);
      expect(shape()).toEqual(["live"]);
      expect(heading()).toBe("npm test");
      expect(blocks()[0]).toBe(stretch);
      expect(spinners()).toBe(1);
      expect(host.querySelector("[data-work-pending]")).toBeNull();

      // a thought, a blank message, a wordless thought and live words of blanks in the gap end nothing either
      draw([...between, thought("Next, the edit.", 4), say("  \n", 5), thought(" ", 6)], { streaming: "\n\n" });
      expect(shape()).toEqual(["live"]);
      expect(blocks()[0]).toBe(stretch);
      expect(spinners()).toBe(1);
      noWorkingWords();

      // the next call joins the stretch at work, and is named once it lasts
      draw([...between, call(2, "Edit", { file_path: "src/a.ts", old_string: "a", new_string: "b" }, 7)]);
      expect(shape()).toEqual(["live"]);
      expect(blocks()[0]).toBe(stretch);
      expect(heading()).toBe("npm test");
      noWorkingWords();
    });
  });

  describe("work and words take turns", () => {
    it("words end the stretch above them, stream with nothing under them, and the work after them spins under them", async () => {
      const asked = ask("Fix the failing test");
      const work = [asked, call(1, "Bash", { command: "npm test" }, 1), result(1, 2)];
      draw(work);
      const first = blocks()[0];
      expect(shape()).toEqual(["live"]);

      // the words come: the stretch before them is done (its mark and its time), and they stream with nothing under them
      draw(work, { streaming: "Found it: a stale fixture. Fixing it now." });
      expect(shape()).toEqual(["done", "words"]);
      expect(blocks()[0]).toBe(first);
      expect(first.querySelector('[data-work-state="done"] svg')).not.toBeNull();
      expect(first.querySelector("[data-work-duration]")).not.toBeNull();
      expect(spinners()).toBe(0);
      expect(host.querySelector('[data-answer="streaming"]')?.textContent).toContain("Found it");
      noWorkingWords();

      // they landed and the next step is not in yet: they may have been the last, so half a second goes by before the
      // spinner stands alone under them, without words
      const said = [...work, say("Found it: a stale fixture. Fixing it now.", 3)];
      draw(said);
      expect(shape()).toEqual(["done", "words"]);
      await act(() => new Promise((next) => setTimeout(next, 550)));
      expect(shape()).toEqual(["done", "words", "pending"]);
      const pending = blocks()[2];
      expect(shownWords(pending)).toBe("");
      expect(spinners()).toBe(1);
      noWorkingWords();

      // the next call: a new stretch under the words, spinning where the lone spinner was
      const editing = [...said, call(2, "Edit", { file_path: "src/a.test.ts", old_string: "a", new_string: "b" }, 4)];
      draw(editing);
      expect(shape()).toEqual(["done", "words", "live"]);
      expect(blocks()[0]).toBe(first);
      expect(slot(blocks()[2])).toBe(slot(pending));
      expect(heading()).toBe("编辑 a.test.ts");
      expect(spinners()).toBe(1);

      // more words, more work: the same turns again
      const again = [...editing, result(2, 5), say("Fixed. Running the suite again.", 6), call(3, "Bash", { command: "npm test" }, 7)];
      draw(again);
      expect(shape()).toEqual(["done", "words", "done", "words", "live"]);
      expect(heading()).toBe("npm test");
      expect(spinners()).toBe(1);
      noWorkingWords();

      // over: every stretch has its mark, and nothing spins
      draw([...again, result(3, 8), say("All green.", 9)], { live: false });
      expect(shape()).toEqual(["done", "words", "done", "words", "done", "words"]);
      expect(spinners()).toBe(0);
      noWorkingWords();
    });
  });

  describe("the message just went", () => {
    it("shows the spinner alone, then the first step or the first words take its place", () => {
      const asked = ask("Look at the logs");
      draw([asked]);
      expect(shape()).toEqual(["pending"]);
      const pending = blocks()[0];
      expect(pending.querySelector('[data-work-state="live"] [data-spinner]')).not.toBeNull();
      expect(shownWords(pending)).toBe("");
      // the run's clock, where the stretch's clock will be
      expect(pending.querySelector("[data-work-elapsed]")?.textContent).toBe("20s");
      noWorkingWords();

      // the first call comes: its stretch spins where the lone spinner was, with the time since that call began
      draw([asked, call(1, "Read", { file_path: "src/log.ts" }, 1)]);
      expect(shape()).toEqual(["live"]);
      expect(slot(blocks()[0])).toBe(slot(pending));
      expect(blocks()[0].querySelector("[data-work-elapsed]")?.textContent).toBe("19s");
      expect(spinners()).toBe(1);

      // or the first words come: they alone, nothing under them
      draw([asked], { streaming: "Looking now." });
      expect(shape()).toEqual(["words"]);
      expect(spinners()).toBe(0);
      noWorkingWords();
    });
  });

  describe("while the context is compacted", () => {
    it("nothing of the exchange spins: the compaction's line, drawn as a live stretch, is the one live line", () => {
      const asked = ask("Keep going");
      draw([asked, call(1, "Bash", { command: "make" }, 1), result(1, 2)], { compacting: true });
      expect(shape()).toEqual(["done"]);
      expect(spinners()).toBe(0);
      draw([asked], { compacting: true });
      expect(shape()).toEqual([]);

      const line = renderToStaticMarkup(<CompactionProgress startedAt={at(5)} />);
      expect(line).toContain("data-compaction-progress");
      expect(line).toMatch(/<span aria-hidden="true" data-work-state="live" class="inline-flex h-\[18px\] w-4[^"]*"><span aria-hidden="true" data-spinner=/);
      expect(line).toMatch(/data-turn-phase-label="true">正在压缩上下文…<\/span>/);
      expect(line).toMatch(/data-work-elapsed="true"[^>]*>15s</);
      expect(line).not.toContain("正在工作");
    });
  });
});
