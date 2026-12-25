// @vitest-environment jsdom
// What a long reply costs while it is written and as it ends: the blocks that are done are not parsed again when the
// stream settles, and a long code block is not colored again from its first line with every few words.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Markdown } from "../Markdown";
import { commonLowlight } from "../../lib/lowlight";
import { loadHighlight } from "./highlight";
import "rehype-highlight";
import "lowlight";

const parsed = vi.hoisted(() => ({ texts: [] as string[] }));
vi.mock("react-markdown", async (importOriginal) => {
  const real = await importOriginal<typeof import("react-markdown")>();
  return { ...real, default: (props: Parameters<typeof real.default>[0]) => {
    parsed.texts.push(props.children ?? "");
    return real.default(props);
  } };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.useFakeTimers();
  parsed.texts.length = 0;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("a stream that settles", () => {
  it("parses only the growing end again, and keeps the finished blocks' elements", () => {
    const text = "First paragraph.\n\nSecond paragraph.\n\nThird **one";
    act(() => root.render(<Markdown text={text} streaming />));
    act(() => { vi.advanceTimersByTime(1_000); });
    const before = [...host.querySelectorAll("p")];
    expect(before).toHaveLength(3);
    parsed.texts.length = 0;
    act(() => root.render(<Markdown text={`${text}**`} />));
    expect(parsed.texts.filter((part) => /First|Second/.test(part))).toEqual([]);
    const after = [...host.querySelectorAll("p")];
    expect(after.slice(0, 2)).toEqual(before.slice(0, 2));
    expect(after[0]).toBe(before[0]);
    expect(host.querySelector("strong")?.textContent).toBe("one");
    expect(host.textContent).toContain("First paragraph.");
  });
});

describe("a long code block being written", () => {
  it("is colored a bounded share of the time, keeps what is colored, and ends up colored whole", async () => {
    await loadHighlight();
    const lowlight = await commonLowlight();
    // the clock moves only with the test and with coloring, which takes 40 ms a pass
    let clock = 0;
    vi.spyOn(performance, "now").mockImplementation(() => clock);
    const highlight = lowlight.highlight.bind(lowlight);
    const passes: number[] = [];
    vi.spyOn(lowlight, "highlight").mockImplementation((language, value, options) => {
      passes.push(value.length);
      clock += 40;
      return highlight(language, value, options);
    });
    const step = (ms: number) => act(() => { clock += ms; vi.advanceTimersByTime(ms); });
    const line = "const value = compute(1);\n";
    let code = line.repeat(120);
    const draw = (streaming: boolean) => act(() => root.render(<Markdown text={`\`\`\`ts\n${code}${streaming ? "" : "\`\`\`"}`} streaming={streaming} />));
    draw(true);
    step(500);
    const keywords = () => host.querySelectorAll(".hljs-keyword").length;
    expect(keywords()).toBe(120);
    const first = host.querySelector(".hljs-keyword");
    passes.length = 0;
    for (let i = 0; i < 40; i++) {
      code += line;
      draw(true);
      step(50);
      expect(host.querySelector("pre code")?.textContent).toContain(line.repeat(120)); // nothing goes missing meanwhile
    }
    expect(passes.length).toBeGreaterThan(2);
    expect(passes.length).toBeLessThanOrEqual(8); // of 40 updates over two seconds
    expect(host.querySelector(".hljs-keyword")).toBe(first);
    // a pause, with no more text: the rest is colored by itself, once
    step(1_000);
    expect(keywords()).toBe(160);
    const settled = passes.length;
    draw(false);
    step(1_000);
    expect(keywords()).toBe(160);
    expect(host.querySelector("pre code")?.textContent).toBe(line.repeat(160));
    expect(passes.length).toBeLessThanOrEqual(settled + 1);
  });

  it("colors a short one with every update", async () => {
    await loadHighlight();
    const draw = (code: string) => act(() => root.render(<Markdown text={`\`\`\`ts\n${code}`} streaming />));
    draw("const a = 1;\n");
    act(() => { vi.advanceTimersByTime(500); });
    draw("const a = 1;\nlet b = 2;\n");
    act(() => { vi.advanceTimersByTime(500); });
    expect([...host.querySelectorAll(".hljs-keyword")].map((el) => el.textContent)).toEqual(["const", "let"]);
  });
});
