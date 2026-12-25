// @vitest-environment jsdom
// "Search in chat" (ChatSearch.tsx, search-reveal.ts): the panel's states and picking a hit; a hit inside a folded tool row or
// thought opens it, and "Back to where you were" closes it again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item } from "../../lib/types";
import { emptyTaskIndex } from "../../lib/tasks";
import { ActionRow } from "./ActionRow";
import { ChatContext } from "./chat-context";
import { ChatSearch } from "./ChatSearch";
import { revealItem, undoReveals } from "./search-reveal";
import { ThinkingRow } from "./ThinkingRow";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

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
  document.body.innerHTML = "";
  vi.useRealTimers();
});

const items: Item[] = [
  { id: "u#0", seq: 1, role: "user", kind: "text", text: "look at the parser" },
  { id: "tu#0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "c", tool_input: { command: "go test ./parser" } },
  { id: "tr#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "c", text: "FAIL parser_test.go" },
];

function panel(over: Partial<React.ComponentProps<typeof ChatSearch>> = {}) {
  const props: React.ComponentProps<typeof ChatSearch> = {
    open: true,
    query: "",
    onQuery: () => {},
    items,
    rounds: 1,
    hasMore: false,
    onLoadEarlier: async () => null,
    onPick: () => {},
    onClose: () => {},
    ...over,
  };
  act(() => root.render(<ChatSearch {...props} />));
  return props;
}

describe("ChatSearch", () => {
  it("asks for a keyword, says what it searches and that the chat starts here", () => {
    panel();
    const text = document.body.textContent ?? "";
    expect(text).toContain("输入关键词");
    expect(text).toContain("可搜索正文、引用、思考、工具名、工具输入和输出、系统事件。");
    expect(text).toContain("0 条命中，已加载 1 轮");
    expect(text).toContain("已到最早的记录");
  });

  it("shows loaded folded steps, with an independent stop and continue action", () => {
    const folds = {
      items: [items[2]], fetched: new Map(), loading: true, remaining: true, failed: false, stale: false,
      continueSearch: vi.fn(), stopSearch: vi.fn(),
    };
    panel({ folds, hasMore: true });
    expect(document.body.textContent).toContain("正在搜索收起的工作记录…");
    const button = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === text)!;
    act(() => button("停止搜索收起的工作记录").click());
    expect(folds.stopSearch).toHaveBeenCalledTimes(1);
    panel({ folds: { ...folds, loading: false }, hasMore: true });
    expect(document.body.textContent).toContain("已搜索 1 条收起的工作记录");
    expect(document.body.textContent).toContain("还有收起的工作记录可以搜索");
    expect(button("加载更早的记录并继续搜")).toBeDefined();
    act(() => button("继续搜索收起的工作记录").click());
    expect(folds.continueSearch).toHaveBeenCalledTimes(1);
    panel({ folds: { ...folds, loading: false, failed: true } });
    expect(document.body.textContent).toContain("部分收起的工作记录未能加载");
  });

  it("lists a quoted context under its own heading, without the tag it travels in", () => {
    vi.useFakeTimers();
    const quoted: Item[] = [{ id: "q#0", seq: 1, role: "user", kind: "text", text: '帮我看看\n<persona-context kind="selection" title="摘录">隐藏摘录 HiddenCtx</persona-context>' }];
    panel({ items: quoted, query: "hiddenctx" });
    act(() => vi.advanceTimersByTime(250));
    const rows = [...document.querySelectorAll("[data-search-result]")];
    expect(rows.map((r) => r.getAttribute("data-search-result"))).toEqual(["quoted"]);
    expect(document.body.textContent).toContain("引用");
    expect(rows[0].textContent).not.toContain("persona-context");
  });

  it("lists the hits by category with the match marked, and picks one", () => {
    vi.useFakeTimers();
    const onPick = vi.fn();
    panel({ query: "parser", onPick });
    act(() => vi.advanceTimersByTime(250));
    const heads = [...document.querySelectorAll("[data-chat-search] h3")].map((h) => h.textContent);
    expect(heads).toEqual(["工具输出", "工具输入", "正文"]);
    expect([...document.querySelectorAll("mark")].map((m) => m.textContent)).toEqual(["parser", "parser", "parser"]);
    act(() => (document.querySelector("[data-search-result]") as HTMLButtonElement).click());
    expect(onPick).toHaveBeenCalledWith(expect.objectContaining({ itemId: "tr#0", category: "tool_output" }));
  });

  it("walks the listed hits with ↑/↓, goes to the chosen one with Enter, and starts over on new words", () => {
    vi.useFakeTimers();
    const onPick = vi.fn();
    panel({ query: "parser", onPick });
    act(() => vi.advanceTimersByTime(250));
    const input = () => document.querySelector<HTMLInputElement>("[data-chat-search] input")!;
    const options = () => [...document.querySelectorAll('[role="option"]')];
    const chosen = () => options().findIndex((o) => o.getAttribute("aria-selected") === "true");
    const key = (k: string) => act(() => { input().dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })); });
    expect(options()).toHaveLength(3);
    expect(chosen()).toBe(0);
    expect(input().getAttribute("aria-activedescendant")).toBe(options()[0].id);
    key("ArrowUp"); // round the end
    expect(chosen()).toBe(2);
    key("ArrowDown");
    key("ArrowDown");
    expect(chosen()).toBe(1);
    expect(input().getAttribute("aria-activedescendant")).toBe(options()[1].id);
    key("Enter");
    expect(onPick).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ itemId: "tu#0", category: "tool_input" }));
    panel({ query: "parse", onPick });
    act(() => vi.advanceTimersByTime(250));
    expect(chosen()).toBe(0);
  });

  it("empties the words with 清除, offered only while there are some", () => {
    const onQuery = vi.fn();
    panel({ onQuery });
    expect(document.querySelector('[data-chat-search] button[aria-label="清除"]')).toBeNull();
    panel({ query: "parser", onQuery });
    act(() => document.querySelector<HTMLButtonElement>('[data-chat-search] button[aria-label="清除"]')!.click());
    expect(onQuery).toHaveBeenCalledExactlyOnceWith("");
    expect(document.activeElement).toBe(document.querySelector("[data-chat-search] input"));
  });

  it("says when nothing matched", () => {
    vi.useFakeTimers();
    panel({ query: "nothing-like-this" });
    act(() => vi.advanceTimersByTime(250));
    expect(document.body.textContent).toContain("没有找到匹配记录");
  });

  it("keeps the existing earlier-load failure text and retry button when loading throws", async () => {
    panel({ hasMore: true, onLoadEarlier: async () => { throw new Error("Synthetic earlier-load failure"); } });
    const load = [...document.querySelectorAll<HTMLButtonElement>("button")].find(button => button.textContent === "加载更早的记录并继续搜")!;
    await act(async () => load.click());
    expect(document.body.textContent).toContain("更早的记录未能载入，请重试");
    expect([...document.querySelectorAll<HTMLButtonElement>("button")].some(button => button.textContent === "加载更早的记录并继续搜")).toBe(true);
    expect([...document.querySelectorAll<HTMLButtonElement>("button")].some(button => button.textContent === "停止加载")).toBe(false);
  });

  it("loads earlier pages, and says why it stopped", async () => {
    let resolve: (v: string | null) => void = () => {};
    const onLoadEarlier = vi.fn((onPage: (n: number) => void) => {
      onPage(2);
      return new Promise<string | null>((r) => (resolve = r));
    });
    panel({ hasMore: true, onLoadEarlier });
    const load = [...document.querySelectorAll("button")].find((b) => b.textContent === "加载更早的记录并继续搜")!;
    act(() => load.click());
    expect(document.body.textContent).toContain("正在加载更早的记录，已加载 2 页");
    expect([...document.querySelectorAll("button")].some((b) => b.textContent === "停止加载")).toBe(true);
    await act(async () => resolve("更早的记录未能载入，请重试"));
    expect(document.body.textContent).toContain("更早的记录未能载入，请重试");
  });

  it("retires an earlier read on Stop or history replacement even when it has not settled", async () => {
    const pending: { onPage: (n: number) => void; stopped: () => boolean; finish: (notice: string) => void }[] = [];
    const onLoadEarlier = (onPage: (n: number) => void, stopped: () => boolean) =>
      new Promise<string>((finish) => pending.push({ onPage, stopped, finish }));
    const button = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === text)!;
    const load = () => act(() => button("加载更早的记录并继续搜").click());
    panel({ hasMore: true, onLoadEarlier, loadScope: "first" });
    load();
    act(() => button("停止加载").click());
    expect(pending[0].stopped()).toBe(true);
    load();
    panel({ hasMore: true, onLoadEarlier, loadScope: "replacement" });
    expect(pending[1].stopped()).toBe(true);
    load();
    await act(async () => {
      pending[0].finish("Stale result");
      pending[1].onPage(20);
      pending[1].finish("Stale result");
    });
    expect(document.body.textContent).not.toContain("Stale result");
    expect(document.body.textContent).not.toContain("已加载 20 页");
    expect(button("停止加载")).toBeDefined();
    expect(pending[2].stopped()).toBe(false);
  });
});

describe("going to a hit", () => {
  const ctx = { tasks: emptyTaskIndex(), subagents: [], scope: "m/s:" };

  it("opens the tool row that holds it, and closes it again on the way back", () => {
    const step = { kind: "tool" as const, id: "tu#0", use: items[1], result: items[2], images: [] };
    act(() => root.render(<ChatContext.Provider value={ctx}><ActionRow step={step} mid="m" sid="s" /></ChatContext.Provider>));
    expect(host.querySelector("[data-inline-detail]")).toBeNull();
    expect(host.querySelector("[data-items]")?.getAttribute("data-items")).toBe("tu#0 tr#0");
    act(() => revealItem("m/s:", "tr#0"));
    expect(host.querySelector("[data-inline-detail]")?.textContent).toContain("FAIL parser_test.go");
    vi.useFakeTimers();
    act(() => undoReveals());
    act(() => vi.advanceTimersByTime(1000)); // it goes down with the fold
    vi.useRealTimers();
    expect(host.querySelector("[data-inline-detail]")).toBeNull();
  });

  it("leaves another chat's rows alone", () => {
    const step = { kind: "tool" as const, id: "tu#0", use: items[1], result: items[2], images: [] };
    act(() => root.render(<ChatContext.Provider value={ctx}><ActionRow step={step} mid="m" sid="s" /></ChatContext.Provider>));
    act(() => revealItem("other:", "tr#0"));
    expect(host.querySelector("[data-inline-detail]")).toBeNull();
  });

  it("opens a thought", () => {
    const thought: Item = { id: "th#0", seq: 2, role: "assistant", kind: "thinking", text: "the parser drops a token\nat the end" };
    act(() => root.render(<ThinkingRow item={thought} scope="m/s:" />));
    expect(host.querySelector('[data-thinking="words"] > div')?.getAttribute("aria-expanded")).toBe("false");
    act(() => revealItem("m/s:", "th#0"));
    expect(host.querySelector('[data-thinking="words"] > div')?.getAttribute("aria-expanded")).toBe("true");
    act(() => undoReveals());
    expect(host.querySelector('[data-thinking="words"] > div')?.getAttribute("aria-expanded")).toBe("false");
  });

  it("opens a thought that fits on its row too (#5155: its row says it already, opened it shows it whole)", () => {
    const thought: Item = { id: "th#1", seq: 2, role: "assistant", kind: "thinking", text: "the parser drops a token" };
    act(() => root.render(<ThinkingRow item={thought} scope="m/s:" />));
    expect(host.querySelector('[data-thinking="words"] > div')?.hasAttribute("aria-expanded")).toBe(false);
    act(() => revealItem("m/s:", "th#1"));
    expect(host.querySelector('[data-thinking="words"] > div')?.getAttribute("aria-expanded")).toBe("true");
    act(() => undoReveals());
    expect(host.querySelector('[data-thinking="words"] > div')?.hasAttribute("aria-expanded")).toBe(false);
  });
});
