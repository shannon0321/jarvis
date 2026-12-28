// @vitest-environment jsdom
// cindy's bar under a turn's last reply (#5314): shown by the pointer or keyboard focus, lingering after the pointer
// leaves, kept by an open ⋯; Copy message turns into ✓ until the next hover; the time only ticks under the pointer.
// SegmentView gives it to a finished turn's last reply only: never narration in a work summary, nor words still coming.
// After the time, what the exchange cost or its tokens (#5426), with cindy's usage card or tooltip.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { clock } from "../../lib/format";
import type { Segment } from "../../lib/timeline-types";
import type { Item } from "../../lib/types";
import { usageKey } from "../../lib/turn-usage";
import type { ModelTokens } from "../../lib/turn-cost";
import { REPLY_BAR_LINGER_MS } from "../../ui/motion";
import { ChatActionsContext, type ChatActions } from "./chat-actions";
import { LatestMessageTime } from "./latest-message-time";
import { MessageActions } from "./MessageActions";
import { ReplyBar } from "./ReplyBar";
import { forgetPrices } from "../../lib/turn-cost";
import { Answer } from "./Answer";
import { getState } from "../../lib/store";
import { SegmentView } from "./SegmentView";
import { StepView, type WorkProps } from "./WorkGroup";

const said = vi.hoisted(() => vi.fn());
vi.mock("../../lib/toast", async (original) => ({ ...(await original<typeof import("../../lib/toast")>()), toast: said }));
// the hub's catalog: Opus and Sonnet have prices, Haiku none (server/internal/assistant/models_catalog.json)
const PRICES: Record<string, object> = {
  "claude-opus-5-5": { input: 4, output: 20, cache_read: 0.2, cache_write: 5, cache_write_1h: 8 },
  "claude-sonnet-5-5": { input: 2, output: 10, cache_read: 0.1, cache_write: 2.5 },
};
const catalog = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (original) => ({ ...(await original<typeof import("../../lib/api")>()), api: catalog }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const chat: ChatActions = { draftKey: "m/s", canCompose: true, speaker: "Agent", title: "Fix login", forward: () => {}, fork: () => {}, images: () => [] };
let host: HTMLDivElement;
let root: Root;

beforeAll(async () => { await initI18n("zh-Hans"); });

beforeEach(() => {
  said.mockClear();
  forgetPrices();
  catalog.mockReset();
  catalog.mockImplementation(async (_path: string, init: { json: { ids: string[] } }) => ({ models: init.json.ids.flatMap((id) => (PRICES[id] ? [{ id, price: PRICES[id] }] : [{ id }])) }));
  vi.useFakeTimers({ now: new Date("2026-11-12T10:00:00Z") });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

const TS = "2026-11-12T09:59:01Z";
/** The reply with the bar, once its code is in (it loads after the first screen). `last`: the chat's last message. */
async function draw({ actions = chat, itemId = "r1#0" as string | null, usage = undefined as string | undefined, usageMs = undefined as number | undefined, ttftMs = undefined as number | undefined, last = false } = {}) {
  await act(async () => root.render(
    <LatestMessageTime.Provider value={last ? TS : undefined}>
      <ChatActionsContext.Provider value={actions}>
        <MessageActions text="All done." ts={TS} itemId={itemId ?? undefined} bar usage={usage} usageMs={usageMs} ttftMs={ttftMs}>
          <p data-message>All done.</p>
        </MessageActions>
      </ChatActionsContext.Provider>
    </LatestMessageTime.Provider>,
  ));
  await act(async () => {
    await vi.dynamicImportSettled();
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(host.querySelector('[data-reply-bar="loading"]')).toBeNull();
}

const bar = () => host.querySelector<HTMLElement>("[data-reply-bar]")!;
const shown = () => bar().classList.contains("opacity-100");
const button = (label: string) => host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!;
const menuRows = () => [...document.querySelectorAll('[role="menuitem"]')].map((item) => item.textContent?.trim());
const labels = () => [...host.querySelectorAll("[data-reply-bar] button")].map((b) => b.getAttribute("aria-label"));
// the bar watches the reply it is in (MessageActions' element)
const enter = () => act(() => void bar().parentElement!.dispatchEvent(new MouseEvent("mouseenter")));
const leave = () => act(() => void bar().parentElement!.dispatchEvent(new MouseEvent("mouseleave")));
const wait = (ms: number) => act(() => void vi.advanceTimersByTime(ms));

const checkShown = () => button("复制消息").querySelector('[data-turn="copy-check"]')!.hasAttribute("data-on");

describe("the reply bar", () => {
  it("keeps actions after the time and updates the branch label for a Persona chat", async () => {
    await draw();
    expect(labels()).toEqual(["复制消息", "开启一个新会话", "更多消息操作"]);
    expect(bar().querySelector("time")?.nextElementSibling?.querySelector("button")).not.toBeNull(); // the buttons follow the time

    await draw({ actions: { ...chat, assistant: true } });
    expect(labels()).toEqual(["复制消息", "开启一个新对话", "更多消息操作"]);
  });

  it("hides unavailable actions", async () => {
    await draw({ actions: { ...chat, fork: undefined } });
    expect(labels()).toEqual(["复制消息", "更多消息操作"]);
    await draw({ itemId: "line12#0" });
    expect(labels()).toEqual(["复制消息", "更多消息操作"]);
    // where nothing can be written and nothing branches off, copying is all there is: no ⋯ over an empty menu
    await draw({ actions: { ...chat, canCompose: false }, itemId: null });
    expect(labels()).toEqual(["复制消息"]);
  });

  it("shows on hover, stays a moment after the pointer leaves, and a quick way back keeps it", async () => {
    await draw();
    expect(shown()).toBe(false);
    expect(bar().className).toContain("has-[:focus-visible]:opacity-100");
    enter();
    expect(shown()).toBe(true);
    leave();
    wait(REPLY_BAR_LINGER_MS - 50);
    expect(shown()).toBe(true);
    enter();
    wait(REPLY_BAR_LINGER_MS);
    expect(shown()).toBe(true);
    leave();
    wait(REPLY_BAR_LINGER_MS);
    expect(shown()).toBe(false);
    expect(bar().className).toContain("pointer-events-none");
  });

  it("stays while its ⋯ menu is open, which holds Quote, Forward and Use as context and nothing else", async () => {
    await draw();
    enter();
    act(() => button("更多消息操作").click());
    expect(menuRows()).toEqual(["引用", "转发", "作为上下文"]);
    leave();
    wait(REPLY_BAR_LINGER_MS * 2);
    expect(shown()).toBe(true);
    act(() => button("更多消息操作").click());
    expect(shown()).toBe(false);
  });

  it("offers Hand to Main chat above Forward where there is a Main, and opens it for the reply", async () => {
    Object.assign(getState(), { assistant: { machine_id: "m", main: "p", conversations: [] } });
    try {
      await draw();
      enter();
      act(() => button("更多消息操作").click());
      expect(menuRows()).toEqual(["引用", "交给 Persona…", "转发", "作为上下文"]);
      const hand = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === "交给 Persona…")!;
      await act(async () => hand.click());
      await act(async () => { await vi.dynamicImportSettled(); });
      const card = document.querySelector<HTMLElement>('[role="dialog"]')!;
      expect(card.textContent).toContain("All done.");
      act(() => card.querySelector<HTMLButtonElement>('button[aria-label="关闭"]')!.click());
      await act(async () => { await vi.advanceTimersByTimeAsync(500); });
      expect(document.querySelector('[role="dialog"]')).toBeNull();
    } finally {
      Object.assign(getState(), { assistant: null });
    }
  });

  it("copies without a toast and shows ✓ until the pointer comes back", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    try {
      await draw();
      enter();
      await act(async () => button("复制消息").click());
      expect(writeText).toHaveBeenCalledExactlyOnceWith("All done.");
      expect(said).not.toHaveBeenCalled();
      expect(checkShown()).toBe(true);
      leave();
      wait(REPLY_BAR_LINGER_MS * 2);
      expect(checkShown()).toBe(true); // it fades out as it was
      enter();
      expect(checkShown()).toBe(false);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("copies the old way, which says so, without the async clipboard (plain http)", async () => {
    document.execCommand = vi.fn(() => true);
    await draw();
    enter();
    const copy = button("复制消息");
    copy.focus();
    await act(async () => copy.click());
    expect(document.execCommand).toHaveBeenCalledExactlyOnceWith("copy");
    expect(said).toHaveBeenCalledExactlyOnceWith("已复制", "ok");
    expect(document.activeElement).toBe(copy); // the hidden field took the keyboard, and gave it back
    expect(checkShown()).toBe(true);
  });

  it("says when, the exact time as its tooltip, and keeps no timer while the pointer is elsewhere", async () => {
    await draw();
    const time = () => host.querySelector("time")!;
    expect(time().textContent).toBe("刚刚");
    expect(time().title).toMatch(/^2026-11-12 \d\d:59:01$/);
    wait(REPLY_BAR_LINGER_MS);
    expect(vi.getTimerCount()).toBe(0);
    wait(5 * 60_000);
    expect(time().textContent).toBe("刚刚");
    enter();
    expect(time().textContent).toBe("5 分钟前");
    wait(60_000);
    expect(time().textContent).toBe("6 分钟前");
    leave();
    wait(REPLY_BAR_LINGER_MS);
    expect(vi.getTimerCount()).toBe(0);
  });
});

const tokens = (m: Partial<ModelTokens>): ModelTokens => ({ model: "claude-opus-5-5", in: 0, out: 0, cache_read: 0, cache_write: 0, cache_write_1h: 0, ...m });
// $0.35 of Opus: 2 input, 3,400 output, 1.2M read from the cache, 9,000 written to it
const OPUS_TURN = usageKey({ entries: [tokens({ in: 2, out: 3400, cache_read: 1_200_000, cache_write: 9000 })] });
const pointer = (type: string, el: Element, pointerType = "mouse") => act(() => {
  const e = new MouseEvent(type, { bubbles: true, relatedTarget: document.body });
  Object.defineProperty(e, "pointerType", { value: pointerType });
  el.dispatchEvent(e);
});
const usageText = () => host.querySelector<HTMLButtonElement>("[data-reply-bar] [data-turn-usage]");
const card = () => document.querySelector<HTMLElement>("[data-usage-card]");
const cardLines = () => card()?.textContent?.split("\n");

describe("what the exchange cost, after the time", () => {
  it("says what it is worth, after the time, and opens cindy's card 250 ms into a hover", async () => {
    await draw({ usage: OPUS_TURN, usageMs: 65_000 });
    expect(catalog).toHaveBeenCalledExactlyOnceWith("/launchers/catalog", expect.objectContaining({ method: "POST", json: { ids: ["claude-opus-5-5"] } }));
    expect(bar().lastElementChild).toBe(usageText());
    // the time at the left edge, how long the turn worked (said once, here), the buttons, then what it was worth
    expect(bar().querySelector("time")?.nextElementSibling?.textContent).toBe("已工作 1m 5s");
    expect(bar().querySelector("time")?.previousElementSibling?.tagName).not.toBe("DIV"); // no button group before it
    expect(usageText()?.textContent).toBe("价值 $0.35");
    expect(usageText()?.className).toContain("ml-1.5");
    enter();
    pointer("pointerover", usageText()!);
    wait(240);
    expect(card()).toBeNull();
    wait(10);
    expect(card()?.dataset.usageCard).toBe("hover");
    expect(card()?.getAttribute("role")).toBe("dialog");
    expect(cardLines()).toEqual(["本轮明细", "本轮 token 价值：$0.35", "Tokens：共 1.2M · 输入 2 · 输出 3.4k", "缓存拆分：读取 1.2M · 写入 9.0k · 命中率 99.3%", "耗时 1m 5s", "模型：Opus 5.5"]);
    // the pointer crosses to the card and stays: open; it leaves the card: gone 220 ms later
    pointer("pointerout", usageText()!);
    pointer("pointerover", card()!);
    wait(500);
    expect(card()).not.toBeNull();
    pointer("pointerout", card()!);
    wait(210);
    expect(card()).not.toBeNull();
    wait(20);
    expect(card()).toBeNull();
  });

  it("on the chat's last reply, whose time stays (#5285), comes with the pointer like the buttons", async () => {
    await act(async () => root.render(<div><ReplyBar text="All done." ts="2026-11-12T09:59:01Z" more={[]} pinned usage={OPUS_TURN} /></div>));
    await act(async () => void (await vi.advanceTimersByTimeAsync(0)));
    const fade = () => host.querySelector<HTMLElement>("[data-usage-fade]")!;
    expect(usageText()?.textContent).toBe("价值 $0.35");
    expect(fade().previousElementSibling?.querySelector("button")).not.toBeNull(); // after the buttons, which come after the time
    expect(fade().className).toContain("opacity-0");
    expect(bar().className).not.toContain("opacity-0"); // the time stays
    enter();
    expect(fade().className).toContain("opacity-100");
    leave();
    wait(REPLY_BAR_LINGER_MS);
    expect(fade().className).toContain("opacity-0");
  });

  it("keeps the bar while its card is open, pins it with a click, and Esc or a click elsewhere closes it", async () => {
    await draw({ usage: OPUS_TURN, usageMs: 65_000, ttftMs: 420 });
    enter();
    act(() => usageText()!.click());
    expect(card()?.dataset.usageCard).toBe("pinned");
    expect(cardLines()).toContain("首字延迟 420 ms");
    expect(usageText()?.getAttribute("aria-expanded")).toBe("true");
    leave();
    pointer("pointerout", usageText()!);
    wait(REPLY_BAR_LINGER_MS * 4);
    expect(card()).not.toBeNull();
    expect(shown()).toBe(true);
    act(() => void document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(card()).toBeNull();
    act(() => usageText()!.click());
    act(() => void document.body.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true })));
    expect(card()).toBeNull();
  });

  it("opens at keyboard focus", async () => {
    await draw({ usage: OPUS_TURN });
    act(() => usageText()!.focus());
    expect(card()?.dataset.usageCard).toBe("hover");
    act(() => usageText()!.blur());
    wait(230);
    expect(card()).toBeNull();
  });

  it("shows each model's cost when the exchange used two, the subagent's included", async () => {
    await draw({ usage: usageKey({ entries: [tokens({ out: 5000 }), tokens({ model: "claude-sonnet-5-5", out: 2000 })] }) });
    expect(usageText()?.textContent).toBe("价值 $0.12");
    act(() => usageText()!.click());
    expect(cardLines()?.slice(0, 5)).toEqual(["本轮明细", "本轮 token 价值：$0.12", "按模型拆分：", "· Opus 5.5 $0.10", "· Sonnet 5.5 $0.02"]);
    expect(cardLines()?.some((l) => l.startsWith("模型："))).toBe(false);
  });

  it("without a price for every model, says the tokens, their lines in a tooltip that cannot be pinned", async () => {
    await draw({ usage: usageKey({ entries: [tokens({ in: 100, out: 23_300 }), tokens({ model: "claude-haiku-5-5", out: 10 })] }) });
    expect(usageText()?.textContent).toBe("23.4k tokens");
    expect(usageText()?.dataset.turnUsage).toBe("tokens");
    enter();
    pointer("pointerover", usageText()!);
    wait(490);
    expect(card()).toBeNull();
    wait(10);
    expect(card()?.getAttribute("role")).toBe("tooltip");
    expect(usageText()?.getAttribute("aria-describedby")).toBe(card()?.id);
    expect(cardLines()).toEqual(["Tokens：共 23.4k · 输入 100 · 输出 23.3k", "缓存拆分：读取 0 · 写入 0 · 命中率 0%", "模型：2 个模型", "本轮费用暂不可用，仅显示用量"]);
    pointer("pointerout", usageText()!);
    expect(card()).toBeNull();
    // a click closes a tooltip rather than pinning it
    pointer("pointerover", usageText()!);
    wait(500);
    act(() => usageText()!.click());
    expect(card()).toBeNull();
  });

  it("says the tokens when the catalog cannot be asked, and nothing at all without usage", async () => {
    catalog.mockRejectedValue(new Error("offline"));
    await draw({ usage: OPUS_TURN });
    expect(usageText()?.textContent).toBe("1.2M tokens");
    await draw();
    expect(usageText()).toBeNull();
  });

  it("in a Persona conversation: only the cost in plain words, nothing about tokens, and nothing without a cost", async () => {
    await draw({ actions: { ...chat, assistant: true }, usage: OPUS_TURN, usageMs: 65_000, ttftMs: 420 });
    expect(usageText()?.textContent).toBe("约 $0.35");
    act(() => usageText()!.click());
    expect(card()?.getAttribute("aria-label")).toBe("这条回复的估算费用");
    expect(cardLines()).toEqual(["这条回复约 $0.35，按公开价格估算"]);
    await draw({ actions: { ...chat, assistant: true }, usage: usageKey({ entries: [tokens({ model: "claude-haiku-5-5", out: 10 })] }) });
    expect(usageText()).toBeNull();
  });
});

describe("on a touch screen", () => {
  let touchScreen = false;
  beforeEach(() => {
    touchScreen = true;
    vi.stubGlobal("matchMedia", (q: string) => ({ get matches() { return q === "(hover: none)" && touchScreen; }, addEventListener() {}, removeEventListener() {} }));
  });
  afterEach(() => {
    touchScreen = false;
    vi.unstubAllGlobals();
  });

  const touchRow = () => host.querySelector<HTMLElement>("[data-reply-touch-bar]");
  const message = () => host.querySelector("[data-message]")!.parentElement!;
  const facts = () => document.querySelector("[data-menu-note]")?.textContent;
  const choose = (row: string) => act(() => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === row)!.click());
  /** A finger held on the reply until its menu comes. */
  const hold = async () => {
    pointer("pointerdown", message(), "touch");
    wait(450);
    await act(async () => { await vi.dynamicImportSettled(); await vi.advanceTimersByTimeAsync(0); });
    pointer("pointerup", message(), "touch");
  };

  it("has copy and ⋯ under the chat's last reply alone", async () => {
    await draw({ usage: OPUS_TURN, usageMs: 65_000 });
    expect(touchRow()).toBeNull();
    await draw({ usage: OPUS_TURN, usageMs: 65_000, last: true });
    expect([...touchRow()!.querySelectorAll("button")].map((b) => b.getAttribute("aria-label"))).toEqual(["复制回复", "更多"]);
    expect(touchRow()!.textContent).toBe("");
  });

  it("copies a link with its address, as the menu does", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    await act(async () => root.render(
      <LatestMessageTime.Provider value={TS}>
        <MessageActions text="[The report](/todos/t1)" ts={TS} bar><p>The report</p></MessageActions>
      </LatestMessageTime.Provider>,
    ));
    await act(async () => { await vi.dynamicImportSettled(); });
    await act(async () => button("复制回复").click());
    expect(writeText).toHaveBeenCalledExactlyOnceWith(`[The report](${location.origin}/todos/t1)`);
  });

  it("lights a held reply and opens its menu under it: three things to do, the rest behind one row, and what it took", async () => {
    await draw({ usage: OPUS_TURN, usageMs: 65_000 });
    await hold();
    expect(message().dataset.held).toBe("true");
    expect(menuRows()).toEqual(["复制", "引用", "选择文字", "更多…"]);
    expect(facts()).toBe(`${clock(TS)} · 已工作 1m 5s · 价值 $0.35`);
    choose("更多…");
    expect(menuRows()).toEqual(["转发", "作为上下文", "开启一个新会话", "多选"]);
    expect(facts()).toBeUndefined();
    act(() => void window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(message().dataset.held).toBeUndefined();
  });

  it("has Hand to Main chat among the first things where there is a Main", async () => {
    Object.assign(getState(), { assistant: { machine_id: "m", main: "p", conversations: [] } });
    try {
      await draw();
      await hold();
      expect(menuRows()).toEqual(["复制", "引用", "选择文字", "交给 Persona…", "更多…"]);
    } finally {
      Object.assign(getState(), { assistant: null });
    }
  });

  it("opens the same menu from the last reply's ⋯", async () => {
    await draw({ last: true });
    act(() => button("更多").click());
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(menuRows()).toEqual(["复制", "引用", "选择文字", "更多…"]);
    expect(message().dataset.held).toBeUndefined();
  });

  it("lets a finger that moves scroll the chat", async () => {
    await draw();
    pointer("pointerdown", message(), "touch");
    act(() => {
      const move = new MouseEvent("pointermove", { bubbles: true, clientY: 40 });
      message().dispatchEvent(move);
    });
    wait(1000);
    expect(document.querySelector('[role="menu"]')).toBeNull();
  });
});

const T = "2026-11-12T09:00:00Z";
const text = (id: string, seq: number, words: string): Item => ({ id, seq, ts: T, role: "assistant", kind: "text", text: words });
const exchange = (extra: Partial<Segment> = {}): Segment => ({
  id: "u1#0",
  user: { id: "u1#0", text: "Look at it", images: [], contexts: [], ts: T },
  steps: [{ kind: "text", id: "a2#0", item: text("a2#0", 2, "Let me look.") }, { kind: "tool", id: "t3#0", use: { id: "t3#0", seq: 3, role: "assistant", kind: "tool_use", tool_use_id: "c3", tool_name: "Read", tool_input: { file_path: "/a.ts" }, ts: T }, images: [] }],
  answer: text("a4#0", 4, "It is fine."),
  tools: 1,
  thoughts: 0,
  replies: 1,
  folds: [],
  start: T,
  ...extra,
});
const segment = (seg: Segment, live = false, streaming?: string, busy?: boolean) =>
  renderToStaticMarkup(
    <ChatActionsContext.Provider value={chat}>
      <SegmentView seg={seg} live={live} streaming={streaming} busy={busy} mid="m" sid="s" expandFold={async () => {}} />
    </ChatActionsContext.Provider>,
  );
const bars = (html: string) => html.split("data-reply-bar").length - 1;

describe("which replies have the bar", () => {
  it("shows the bar under the final answer only when work and streaming have ended", () => {
    expect(bars(segment(exchange(), true))).toBe(0);
    expect(bars(segment(exchange(), false, undefined, true))).toBe(0);
    expect(bars(segment(exchange({ answer: undefined }), true, "Still writ"))).toBe(0);
    expect(bars(renderToStaticMarkup(<Answer streaming="Still writ" mid="m" sid="s" />))).toBe(0);
    const html = segment(exchange());
    expect(bars(html)).toBe(1);
    expect(html).toContain("It is fine.");
    expect(html).not.toContain("此回复未完成");
    expect(html.indexOf("It is fine.")).toBeLessThan(html.indexOf("data-reply-bar"));
  });

  it("not narration inside an opened work summary", () => {
    const props: WorkProps = { mid: "m", sid: "s", scope: "t:", expandFold: async () => {} };
    const html = renderToStaticMarkup(
      <ChatActionsContext.Provider value={chat}>
        <StepView step={{ kind: "text", id: "a2#0", item: text("a2#0", 2, "Let me look.") }} p={props} />
      </ChatActionsContext.Provider>,
    );
    expect(html).toContain("Let me look.");
    expect(html).toContain("group/msg"); // its right-click menu is still there
    expect(bars(html)).toBe(0);
  });

  it("a reply cut short says so above its words, once the turn is over", () => {
    const html = segment(exchange({ cut: true }));
    expect(html).toContain(">此回复未完成，内容仅供参考。<");
    expect(html.indexOf("此回复未完成")).toBeLessThan(html.indexOf("It is fine."));
    expect(segment(exchange({ cut: true }), true)).not.toContain("此回复未完成");
  });
});
