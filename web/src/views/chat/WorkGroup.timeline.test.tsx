// @vitest-environment jsdom
// The stretches of an exchange: the words in the open in order, each run of work between them one folded row that
// says in words what it did and opens by hand to its rows (super rule 2); thoughts with words are rows (#5155).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const live = vi.hoisted(() => ({ thinking: false }));
vi.mock("../../lib/live", async (load) => ({ ...(await load<typeof import("../../lib/live")>()), useSessionLive: () => (live.thinking ? { thinking: true } : null) }));

import { emptyTaskIndex } from "../../lib/tasks";
import type { Item } from "../../lib/types";
import { mergeItems } from "../../lib/transcript-items";
import { presentChat, type ChatPresentation } from "../../lib/chat-lines";
import { segmentIdentity, segments } from "../../lib/turn-segments";
import { type Segment, type Step } from "../../lib/timeline-types";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { forgetExpanded } from "./expanded";
import { revealItem, undoReveals } from "./search-reveal";
import { SegmentView } from "./SegmentView";
import { ChatLineView } from "./Lines";
import { createLiveTextSource } from "./live-preview";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const T0 = Date.parse("2026-11-04T10:00:00Z");
const at = (s: number) => new Date(T0 + s * 1000).toISOString();
const tool = (n: number, done = true): Step => ({
  kind: "tool", id: `t${n}#0`,
  use: { id: `t${n}#0`, seq: n, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${n}`, tool_input: { command: `npm run step-${n}` }, ts: at(n) },
  result: done ? { id: `t${n}-r#0`, seq: n, role: "user", kind: "tool_result", tool_use_id: `c-${n}`, text: "ok", ts: at(n + 1) } : undefined,
  images: [],
});
const words = (n: number, text: string): Step => {
  const item: Item = { id: `a${n}#0`, seq: n, role: "assistant", kind: "text", text, ts: at(n) };
  return { kind: "text", id: item.id, item };
};
const thought = (n: number, text: string): Step => {
  const item: Item = { id: `th${n}#0`, seq: n, role: "assistant", kind: "thinking", text, ts: at(n) };
  return { kind: "thinking", id: item.id, item };
};
const seg = (steps: Step[]): Segment => ({ id: "seg", steps, tools: steps.length, thoughts: 0, replies: 0, folds: [], start: at(0) });
// a thought without words, one with, a run, the narration, a second run with a long thought, the answer
const finished = [thought(1, ""), thought(2, "Read the config first."), tool(3), words(5, "Found the setting."), tool(6), thought(8, "Line one\nline `two`"), tool(9), words(12, "Final result.")];
const running = [...finished.slice(0, -1), words(12, "Checking once more."), tool(13, false)];

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  forgetExpanded();
  live.thinking = false;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => { act(() => root.unmount()); host.remove(); });
function draw(s: Segment, isLive: boolean, style: "agents" | "assistant" = "agents") {
  const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "x:", lineStyle: style };
  act(() => root.render(<ChatContext.Provider value={ctx}><SegmentView key={segmentIdentity(s)} seg={s} live={isLive} mid="m" sid="s" expandFold={async () => {}} /></ChatContext.Provider>));
}
const groupsShown = () => [...host.querySelectorAll<HTMLElement>("[data-work-group]")];
const head = (g: HTMLElement) => g.querySelector<HTMLButtonElement>(":scope > button")!;
const title = (g: HTMLElement) => head(g).querySelector("[data-work-heading]")?.textContent ?? "";
// every stretch here ran commands only: its row says so (on an Agent's page one alone by its name), its hover title adds how many
const commands = "运行了命令";
const command = (n: number, style: "agents" | "assistant") => style === "agents" ? `npm run step-${n}` : commands;
const hover = (g: HTMLElement) => head(g).title;
const tap = (b: HTMLElement) => act(() => b.click());
// the lone live spinner (data-work-pending) has nothing to open
const openAll = () => { for (const g of groupsShown()) if (head(g)?.getAttribute("aria-expanded") === "false" && !head(g).disabled) tap(head(g)); };
const rows = () => [...host.querySelectorAll("[data-action-row]")].map((r) => r.textContent ?? "");
const thoughtRows = () => [...host.querySelectorAll<HTMLElement>('[data-thinking="words"] > div')];

it("opens a paged tool output and moves it under the original call once that page loads", () => {
  const use: Item = { id: "call#0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash",
    tool_use_id: "shell-call", tool_input: { command: "echo example" } };
  const result: Item = { id: "output#0", seq: 4, role: "user", kind: "tool_result", tool_use_id: "shell-call", text: "An example of command output." };
  const user = (seq: number): Item => ({ id: `input-${seq}`, seq, kind: "text", role: "user", text: "Check output." });
  const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "paged-result:", lineStyle: "agents" };
  const drawProjection = (projection: ChatPresentation) => act(() => root.render(
    <ChatContext.Provider value={ctx}>{projection.lines.map((line) =>
      <ChatLineView key={line.id} line={line} isMain={false} mid="m" sid="s" expandFold={async () => true} />)}</ChatContext.Provider>,
  ));
  const matching = () => [...host.querySelectorAll(`[data-items~="${result.id}"]`)];
  const partial = presentChat([user(3), result], { role: "assistant" });
  drawProjection(partial);
  expect(host.textContent).not.toContain(result.text);
  openAll();
  expect(matching()).toHaveLength(1);
  const toggle = matching()[0].querySelector("button")!;
  expect(toggle.textContent).toBe("工具输出");
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  tap(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(matching()[0].querySelector("pre")?.textContent).toBe(result.text);

  drawProjection(presentChat(mergeItems(partial.items, [user(1), use]), { role: "assistant" }, partial));
  expect(matching()).toHaveLength(0);
  act(() => revealItem(ctx.scope, result.id));
  expect(matching()).toHaveLength(1);
  expect(matching()[0].getAttribute("data-action-row")).toBe("Bash");
  expect([...matching()[0].querySelectorAll("pre")].map((pre) => pre.textContent)).toContain(result.text);
  act(() => undoReveals());
});

it("keeps phased reasoning and item upserts inside one work group across tools and completion", () => {
  const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "reasoning:", lineStyle: "agents" };
  const preview = createLiveTextSource("**Reviewing changes**", "thinking");
  const drawLine = (steps: Step[], running: boolean, current?: typeof preview) => act(() =>
    root.render(<ChatContext.Provider value={ctx}><ChatLineView isMain={false}
      line={{ kind: "segment", id: "reasoning", seg: seg(steps), live: running }}
      mid="m" sid="s" preview={current} expandFold={async () => true} />
    </ChatContext.Provider>));
  const before = [words(1, "I will check the patch."), tool(2)];
  const first = "**Reviewing changes**";
  const second = "**Checking tests**";
  drawLine(before, true, preview);
  const [group] = groupsShown();
  openAll();
  expect(group.dataset.workGroup).toBe("live");
  expect(group.contains(thoughtRows()[0])).toBe(true);
  expect(thoughtRows()[0].textContent).toBe("Reviewing changes");
  expect(host.querySelectorAll("[data-words]")).toHaveLength(1);

  act(() => preview.publish(first + second));
  expect(thoughtRows()[0].textContent).toBe("Reviewing changes · Checking tests");
  tap(thoughtRows()[0]);
  expect(thoughtRows()[0].textContent).toBe("Reviewing changes\n\nChecking tests");
  expect(thoughtRows()[0].querySelectorAll('strong, [data-thinking-markup="strong"]')).toHaveLength(2);

  const after = [...before, thought(4, first + "\n\n" + second), tool(5)];
  drawLine(after, true);
  expect(groupsShown()).toEqual([group]);
  expect(thoughtRows()).toHaveLength(1);
  expect(thoughtRows()[0].textContent).toBe("Reviewing changes · Checking tests");
  expect(rows().join(" ")).toContain("npm run step-5");

  drawLine([...after, words(7, "Checks passed.")], false);
  // Live and finished work each remember their own manual expansion.
  openAll();
  expect(groupsShown()).toEqual([group]);
  expect(group.dataset.workGroup).toBe("done");
  expect(group.contains(thoughtRows()[0])).toBe(true);
  expect(thoughtRows()).toHaveLength(1);
  expect(host.querySelector("[data-latest-text]")?.textContent).toContain("Checks passed.");
  expect(host.textContent).not.toContain("****");
});

it("draws an Agy phase reply before its same-step shell action in the open", () => {
  const body: Item = { id: "2@aa#text", seq: 2, role: "assistant", kind: "text", text: "First phase ready.",
    facets: { native: { agent: "agy", type: "PLANNER_RESPONSE" } }, ts: at(2) };
  const call: Item = { id: "2@aa#tool0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash",
    tool_use_id: "c", tool_input: { command: 'echo "with quotes"' }, ts: at(2) };
  const [s] = segments(mergeItems([call], [body]));
  draw(s, false);
  expect(host.textContent).toContain("First phase ready.");
  openAll();
  expect(rows().join(" ")).toContain('echo "with quotes"');
  expect(host.textContent!.indexOf("First phase ready.")).toBeLessThan(host.textContent!.indexOf("echo"));
});

describe.each(["agents", "assistant"] as const)("%s: the stretches", (style) => {
  it("a finished turn: each stretch a folded row in words, its words in the open between them; opened, every row", () => {
    draw(seg(finished), false, style);
    expect(groupsShown().map(title)).toEqual([command(3, style), commands]);
    expect(groupsShown().map(hover)).toEqual([`${command(3, style)} · 1 次工具调用`, `${commands} · 2 次工具调用`]);
    expect(groupsShown().map((g) => head(g).getAttribute("aria-expanded"))).toEqual(["false", "false"]);
    expect(host.textContent).toContain("Found the setting.");
    expect(host.querySelector("[data-latest-text]")?.textContent).toContain("Final result.");
    // in order: the first stretch, the words, the second stretch, the answer
    const text = host.textContent!;
    expect(text.indexOf(command(3, style))).toBeLessThan(text.indexOf("Found the setting."));
    expect(text.indexOf("Found the setting.")).toBeLessThan(text.lastIndexOf(commands));
    openAll();
    expect(rows().join(" ")).toContain("npm run step-3");
    expect(rows().join(" ")).toContain("npm run step-9");
    // a thought without words is no row; one with words is
    expect(thoughtRows().map((r) => r.textContent)).toEqual(["Read the config first.", "Line one line two"]);
    // backtick code reads as code on the row too, without its backticks
    expect(thoughtRows()[1].querySelector('[data-thinking-markup="code"]')?.textContent).toBe("two");
    expect(host.textContent).not.toContain("思考");
  });

  it("each stretch keeps its own open / closed choice, also after a remount", () => {
    draw(seg(finished), false, style);
    tap(head(groupsShown()[1]));
    act(() => root.unmount());
    root = createRoot(host);
    draw(seg(finished), false, style);
    expect(groupsShown().map((g) => head(g).getAttribute("aria-expanded"))).toEqual(["false", "true"]);
  });

  it("a thought with a line break opens in place to its whole text and stays open after a remount", () => {
    draw(seg(finished), false, style);
    openAll();
    const long = thoughtRows()[1];
    expect(long.getAttribute("aria-expanded")).toBe("false");
    tap(long);
    expect(thoughtRows()[1].getAttribute("aria-expanded")).toBe("true");
    expect(thoughtRows()[1].textContent).toBe("Line one\nline two");
    expect(thoughtRows()[1].querySelector('[data-thinking-markup="code"]')?.textContent).toBe("two");
    expect(thoughtRows()[1].className).toContain("items-start");
    act(() => root.unmount());
    root = createRoot(host);
    draw(seg(finished), false, style);
    expect(thoughtRows()[1].getAttribute("aria-expanded")).toBe("true");
  });

  it("live: the last stretch spins, with the clock, earlier ones are done; nothing opens by itself", () => {
    draw(seg(running), true, style);
    const [first, second, going] = groupsShown();
    expect([title(first), title(second)]).toEqual([command(3, style), commands]);
    expect(going.dataset.workGroup).toBe("live");
    expect(title(going)).toBe(command(13, style));
    expect(going.querySelector('[data-work-state="live"] [data-spinner]')).not.toBeNull();
    expect(going.querySelector("[data-work-elapsed]")).not.toBeNull();
    expect(host.querySelectorAll("[data-work-elapsed]")).toHaveLength(1);
    expect(groupsShown().map((g) => head(g).getAttribute("aria-expanded"))).toEqual(["false", "false", "false"]);
    expect(host.textContent).toContain("Found the setting.");
    expect(host.textContent).toContain("Checking once more.");
    tap(head(going));
    expect(rows().join(" ")).toContain("npm run step-13");
  });

  it("the live Thinking line is drawn once, in the live stretch", () => {
    live.thinking = true;
    draw(seg(running), true, style);
    tap(head(groupsShown().at(-1)!));
    const lines = host.querySelectorAll('[data-thinking="live"]');
    expect(lines).toHaveLength(1);
    expect(groupsShown().at(-1)?.contains(lines[0])).toBe(true);
    expect(lines[0].textContent).toContain("正在思考");
  });

  it("an opened thought's words can be selected and copied: a click that ends a selection does not fold it; keys toggle it", () => {
    draw(seg(finished), false, style);
    openAll();
    const row = () => thoughtRows()[1];
    expect(row().getAttribute("role")).toBe("button");
    expect(row().tabIndex).toBe(0);
    act(() => row().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })));
    expect(row().getAttribute("aria-expanded")).toBe("true");
    const words = row().querySelector<HTMLElement>("span.italic")!;
    expect(words.className).toContain("select-text");
    // the reader selected some of its words: the click that ends it leaves the row open
    const range = document.createRange();
    range.selectNodeContents(words);
    getSelection()!.removeAllRanges();
    getSelection()!.addRange(range);
    act(() => words.click());
    expect(row().getAttribute("aria-expanded")).toBe("true");
    getSelection()!.removeAllRanges();
    act(() => words.click());
    expect(row().getAttribute("aria-expanded")).toBe("false");
    act(() => row().dispatchEvent(new KeyboardEvent("keydown", { key: " ", bubbles: true })));
    expect(row().getAttribute("aria-expanded")).toBe("true");
  });

  it("thoughts without words are no steps: a turn of nothing else has no stretch, and they split no rows", () => {
    draw(seg([thought(1, ""), words(4, "Just an answer.")]), false, style);
    expect(groupsShown()).toHaveLength(0);
    expect(host.querySelector("[data-latest-text]")?.textContent).toContain("Just an answer.");
    // live, the turn still shows it is at work: the spinner alone, with nothing to open and no words
    draw(seg([thought(1, "")]), true, style);
    expect(groupsShown()).toHaveLength(1);
    expect(groupsShown()[0].hasAttribute("data-work-pending")).toBe(true);
    expect(head(groupsShown()[0])).toBeNull();
    expect(groupsShown()[0].querySelector("[data-spinner]")).not.toBeNull();
    expect(host.textContent).not.toContain("正在工作");
    // between two pieces of words they make no empty stretch; between two calls they leave one block of rows
    draw(seg([tool(1), words(2, "First."), thought(3, ""), words(4, "Second."), tool(5), thought(6, " "), tool(7), words(9, "Done.")]), false, style);
    expect(groupsShown().map(title)).toEqual([command(1, style), commands]);
    tap(head(groupsShown()[1]));
    const rail = groupsShown()[1].querySelector("[data-work-detail]")!;
    expect(rail.querySelectorAll("[data-action-row]")).toHaveLength(2);
    expect([...rail.children].every((row) => row.querySelector("[data-action-row]"))).toBe(true);
  });

  it("while the exchange runs, a call without its result spins in a finished stretch too; in history it does not", () => {
    const steps = [tool(1, false), words(2, "Started the build."), tool(3), words(4, "Checking the logs.")];
    const status = () => [...host.querySelectorAll("[data-action-row] [role=img]")].map((e) => e.getAttribute("aria-label"));
    draw(seg(steps), true, style);
    expect(groupsShown().slice(0, 2).map((g) => g.dataset.workGroup)).toEqual(["done", "done"]);
    openAll();
    expect(status()).toEqual(["进行中", "完成"]);
    draw(seg([...steps, words(9, "Done.")]), false, style);
    openAll();
    expect(status()[0]).toBe("完成");
  });

  it("a search hit in a thought opens its stretch and the row; Back closes them again", () => {
    draw(seg(finished), false, style);
    act(() => revealItem("x:", "th8#0"));
    expect(groupsShown().map((g) => head(g).getAttribute("aria-expanded"))).toEqual(["false", "true"]);
    expect(thoughtRows()[0].getAttribute("aria-expanded")).toBe("true");
    act(() => undoReveals());
    expect(head(groupsShown()[1]).getAttribute("aria-expanded")).toBe("false");
  });
});
