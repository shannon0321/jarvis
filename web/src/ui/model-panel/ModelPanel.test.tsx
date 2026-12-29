// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { PanelProvider, PanelState } from "../../lib/model-panel";
import type { LauncherQuotaAnswer } from "../../lib/quota";
import { effortTitle } from "../../lib/session-actions";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const basicsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  // a precise pointer: the search takes the focus when the panel opens
  basicsStubs.matchMedia = (q: string) => ({
    matches: q === "(any-pointer: fine)",
    media: q,
    addEventListener() {},
    removeEventListener() {},
  });
  Element.prototype.scrollIntoView ??= () => {};
});
const navigated = vi.hoisted(() => [] as string[]);
const { ModelPanel } = await import("./ModelPanel");
const { panelStoreKey } = await import("./store");
const backStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const media = vi.hoisted(() => {
  const m = { narrow: true, phone: false, full: false };
  // a precise pointer; the widths are read live (lib/viewport.ts keeps one list per query)
  backStubs.matchMedia = (q: string) => ({
    get matches() {
      if (q === "(max-width: 1023px)") return m.narrow;
      if (q === "(max-width: 767px)") return m.phone;
      if (q === "(max-width: 479px)") return m.full;
      return q === "(any-pointer: fine)";
    },
    media: q,
    addEventListener() {},
    removeEventListener() {},
  });
  Element.prototype.scrollIntoView ??= () => {};
  return m;
});
const navigatedBack = vi.hoisted(() => [] as { to: string; depth: number }[]);
const { Dialog } = await import("../atoms");
const { onOverlayEntry, overlayDepth } = await import("../../lib/back-close");
const { initI18n } = await import("../../i18n");
const newAgentStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  newAgentStubs.matchMedia = (q: string) => ({ matches: q === "(any-pointer: fine)", media: q, addEventListener() {}, removeEventListener() {} });
  Element.prototype.scrollIntoView ??= () => {};
});
vi.mock("../../lib/router", async (importOriginal) => swapped.mock("../../lib/router", await importOriginal<object>(), ["navigate"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The unified model panel (#5032) as a person uses it: the list's groups and the row that runs now, picks that wait for
// the chat (Recent records only applied ones), rows that can't be picked and why, the setup flyout (applied at once on
// the model that runs now, kept as an override on another), favorites, the keys (Tab / arrows / Enter / ← / Esc in
// order), typed IDs, a list being read or that failed, and "Configure models".
describe("basics", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/router")>()),
      navigate: (to: string) => navigated.push(to),
    }))(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  beforeAll(() => {
    mediaStub.use = basicsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const flush = () =>
    act(async () => {
      for (let i = 0; i < 6; i++) await Promise.resolve();
    });

  const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

  const claude = (over: Partial<PanelProvider> = {}): PanelProvider => ({
    id: "claude",
    name: "Claude",
    engine: "claude",
    typable: true,
    models: [
      {
        id: "opus",
        name: "Opus 5.5",
        resolved: "claude-opus-5-5",
        description: "Most capable",
        efforts: EFFORTS,
        defaultEffort: "high",
        context: 1_000_000,
      },
      {
        id: "sonnet",
        name: "Sonnet 5",
        description: "Everyday",
        efforts: EFFORTS,
        defaultEffort: "medium",
      },
      { id: "vendor/model-x", name: "vendor/model-x", efforts: [], custom: true },
    ],
    ...over,
  });

  const codex = (over: Partial<PanelProvider> = {}): PanelProvider => ({
    id: "codex",
    name: "Codex",
    engine: "codex",
    models: [
      {
        id: "gpt-5.5",
        name: "GPT 5.5",
        efforts: ["low", "medium", "high"],
        fast: true,
      },
    ],
    unavailable: "需要新开对话",
    ...over,
  });

  const baseState: PanelState = {
    current: { provider: "claude", model: "claude-opus-5-5", effort: "xhigh" },
    recommended: ["claude"],
  };

  let host: HTMLDivElement;

  let root: Root;

  let anchor: HTMLButtonElement;

  beforeEach(() => {
    localStorage.clear();
    navigated.length = 0;
    anchor = document.createElement("button");
    document.body.append(anchor);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    anchor.remove();
  });

  interface Opts {
    providers?: PanelProvider[];
    state?: PanelState;
    onPick?: (c: unknown) => Promise<boolean>;
    onApplyCurrent?: (p: { effort?: string; fast?: boolean }) => Promise<boolean>;
    onReload?: (p: string) => void;
    onForget?: (p: string, m: string) => void;
    quotas?: Readonly<Record<string, LauncherQuotaAnswer>>;
    header?: React.ReactNode;
    held?: boolean;
  }

  async function open(o: Opts = {}) {
    const onClose = vi.fn();
    const onPick = vi.fn(o.onPick ?? (async () => true));
    const onApplyCurrent = o.onApplyCurrent && vi.fn(o.onApplyCurrent);
    const render = (extra: Partial<Opts> = {}) =>
      root.render(
        <ModelPanel
          anchor={anchor}
          onClose={onClose}
          providers={extra.providers ?? o.providers ?? [claude(), codex()]}
          state={extra.state ?? o.state ?? baseState}
          scope="agent"
          onPick={onPick}
          onApplyCurrent={onApplyCurrent}
          onReload={o.onReload}
          onForget={o.onForget}
          quotas={o.quotas}
          header={o.header}
          held={extra.held ?? o.held}
        />,
      );
    act(() => render());
    await flush();
    return { onClose, onPick, onApplyCurrent, render };
  }

  const rows = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")];

  const launcher = (id: string) => document.body.querySelector<HTMLButtonElement>(`[data-panel-launcher="${id}"]`)!;

  const row = (text: string) => rows().find((r) => r.textContent?.includes(text))!;

  const groups = () =>
    [...document.body.querySelectorAll<HTMLElement>("[data-panel-section]")].map((g) => `${g.getAttribute("aria-label")}: ${[...g.querySelectorAll("[data-panel-row]")].map((r) => r.querySelector(".truncate")?.textContent).join(", ")}`);

  const button = (label: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.getAttribute("aria-label") === label || b.textContent?.trim() === label)!;

  const key = (el: Element, k: string, init: KeyboardEventInit = {}) =>
    act(() => {
      el.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, ...init }));
    });

  const flyout = () => document.body.querySelector<HTMLElement>("[data-model-flyout]");

  const search = () => document.body.querySelector<HTMLInputElement>("[data-model-panel] input")!;

  function type(el: HTMLInputElement, value: string) {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    act(() => {
      setter.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const stored = (kind: "favorites" | "recent" | "overrides") => JSON.parse(localStorage.getItem(panelStoreKey("agent", kind)) ?? "null");

  describe("the model panel", () => {
    it("takes Esc while it is open, and leaves it to the page once closed", async () => {
      const { onClose } = await open();
      const esc = () => { const e = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }); act(() => { document.body.dispatchEvent(e); }); return e.defaultPrevented; };
      expect(esc()).toBe(true);
      expect(onClose).toHaveBeenCalledOnce();
      act(() => root.render(null));
      expect(esc()).toBe(false);
      expect(onClose).toHaveBeenCalledOnce();
    });

    it("opens only the current launcher and leaves every launcher summary visible", async () => {
      await open();
      expect(groups()).toEqual(["Claude: Opus 5.5, Sonnet 5, vendor/model-x", "Codex: "]);
      expect(row("Opus").getAttribute("aria-pressed")).toBe("true");
      expect(row("Sonnet").getAttribute("aria-pressed")).toBe("false");
      expect(document.activeElement).toBe(search());
      expect(document.body.querySelector("[data-panel-launcher]")).not.toBeNull();
      expect(document.body.querySelector("[data-rail-cell]")).toBeNull();
      expect(launcher("claude").getAttribute("aria-expanded")).toBe("true");
      expect(launcher("codex").getAttribute("aria-expanded")).toBe("false");
      // a folded launcher that can't take a pick says why in its tooltip, not in a line of the list (#12315)
      expect(launcher("codex").getAttribute("aria-description")).toBe("需要新开对话");
      expect(document.body.textContent).not.toContain("需要新开对话");
    });

    it.each(["search", "expanded"] as const)("distinguishes identical model names by their launcher in %s", async (view) => {
      const shared = [{ id: "fable", name: "Fable", efforts: [] }];
      await open({ providers: [claude({ models: shared }), codex({ models: shared, unavailable: undefined })], state: { current: null, recommended: [], starting: true } });
      if (view === "search") type(search(), "Fable");
      else {
        act(() => launcher("claude").click());
        act(() => launcher("codex").click());
      }
      const duplicates = rows().filter((r) => r.textContent?.includes("Fable"));
      expect(duplicates).toHaveLength(2);
      expect(duplicates[0].textContent).toContain("Claude");
      expect(duplicates[1].textContent).toContain("Codex");
    });

    it("draws each provider's Agent mark once, first: on its launcher summary and at the start of its rows, never a letter (#5497)", async () => {
      await open({ providers: [claude(), codex(), { ...codex(), id: "agy", name: "agy", engine: "agy" }, { ...codex(), id: "dsh", name: "dsh", engine: "dsh" }] });
      const mark = (el: Element) => el.querySelector("[data-agent-mark]")?.getAttribute("data-agent-mark");
      expect(["claude", "codex", "agy", "dsh"].map((p) => mark(launcher(p)))).toEqual(["claude", "codex", "agy", "generic"]);
      expect(row("Opus").querySelectorAll("[data-agent-mark]")).toHaveLength(1);
      expect(mark(row("Opus").firstElementChild!)).toBe("claude");
      act(() => launcher("codex").click());
      expect(mark(row("GPT").firstElementChild!)).toBe("codex");
      expect(row("GPT").querySelector("[data-row-setup] [data-agent-mark]")).toBeNull();
      expect(document.body.querySelector('[data-agent-mark="letter"]')).toBeNull();
    });

    it("draws a provider's weekly quota bar and reset tooltip, and no bar when it is unknown", async () => {
      await open({
        quotas: {
          claude: {
            quota: {
              gateway: "g",
              budget: [{ label: "每周预算", used_ratio: 0.62 }],
              pools: [
                {
                  name: "b",
                  windows: [
                    {
                      label: "每周",
                      used_ratio: 0.77,
                      resets_at: "2099-01-01T00:00:00Z",
                    },
                  ],
                },
              ],
            },
          },
        },
      });
      const cell = document.body.querySelector<HTMLButtonElement>('[data-panel-launcher="claude"]')!;
      expect(cell.querySelector("[data-weekly-remaining]")?.getAttribute("data-weekly-remaining")).toBe("23");
      expect(cell.querySelector("[data-weekly-remaining]")?.className).toContain("bg-amber");
      expect(cell.textContent + cell.querySelector("[aria-label]")?.getAttribute("aria-label")).toContain("每周");
      expect(cell.textContent + cell.querySelector("[aria-label]")?.getAttribute("aria-label")).toContain("重置");
      expect(document.body.querySelector('[data-panel-launcher="codex"] [data-weekly-remaining]')).toBeNull();
    });

    it("is green while a weekly quota is healthy", async () => {
      await open({
        quotas: {
          claude: {
            quota: {
              gateway: "g",
              budget: [{ label: "weekly", used_ratio: 0.5 }],
            },
          },
        },
      });
      expect(document.body.querySelector('[data-panel-launcher="claude"] [data-weekly-remaining]')?.className).toContain("bg-green");
    });

    it("shows a known model's price tier and per-million flyout details, with nothing when price is unknown", async () => {
      const priced = claude({
        models: [
          {
            id: "opus",
            name: "Opus 5.5",
            efforts: EFFORTS,
            price: { input: 4, output: 20, cache_read: 0.2 },
          },
          { id: "unknown", name: "Unknown", efforts: [] },
        ],
      });
      await open({
        providers: [priced],
        state: { current: null, recommended: ["claude"] },
      });
      act(() => launcher("claude").click());
      expect(row("Opus").querySelector("[data-price-tier]")?.getAttribute("data-price-tier")).toBe("3");
      expect(row("Unknown").querySelector("[data-price-tier]")).toBeNull();
      act(() => row("Opus").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      await flush();
      expect(flyout()!.textContent).toContain("每 100 万 token");
      expect(flyout()!.textContent).toContain("输入 $4");
      expect(flyout()!.textContent).toContain("输出 $20");
      expect(flyout()!.textContent).toContain("缓存读取 $0.2");
    });

    it("a pick waits for the chat: applied, it goes into Recent and the panel closes", async () => {
      const { onPick, onClose } = await open();
      key(row("Sonnet"), "Enter");
      await flush();
      expect(onPick).toHaveBeenCalledWith({
        provider: "claude",
        model: "sonnet",
      });
      expect(onClose).toHaveBeenCalled();
      expect(stored("recent")).toEqual([{ provider: "claude", model: "sonnet" }]);
    });

    it("a refused pick keeps the panel open and records nothing", async () => {
      const { onPick, onClose } = await open({ onPick: async () => false });
      act(() => row("Sonnet").click());
      await flush();
      expect(onPick).toHaveBeenCalledTimes(1);
      expect(onClose).not.toHaveBeenCalled();
      expect(stored("recent")).toBeNull();
    });

    it("rows that can't be picked are off and say why; the reason shows once under the provider's header", async () => {
      const { onPick } = await open();
      act(() => launcher("codex").click());
      const gpt = row("GPT");
      expect(gpt.getAttribute("aria-disabled")).toBe("true");
      expect(gpt.title).toBe("需要新开对话");
      expect(document.body.querySelectorAll('[data-panel-section="provider"]')[1]?.textContent).toContain("需要新开对话");
      act(() => gpt.click());
      key(gpt, "Enter");
      await flush();
      expect(onPick).not.toHaveBeenCalled();
    });

    it("while the chat is busy every row is off and the reason is the note on top", async () => {
      const { onPick } = await open({
        state: { ...baseState, busy: "Agent 正在工作" },
      });
      expect(document.body.querySelector('[role="note"]')?.textContent).toContain("Agent 正在工作");
      expect(rows().every((r) => r.getAttribute("aria-disabled") === "true")).toBe(true);
      key(row("Sonnet"), "Enter");
      await flush();
      expect(onPick).not.toHaveBeenCalled();
    });

    it("while busy the running model's row stays reachable for its flyout, but Enter picks nothing", async () => {
      const { onPick } = await open({
        state: { ...baseState, busy: "Agent 正在工作" },
        onApplyCurrent: async () => true,
      });
      const opus = row("Opus");
      expect(opus.getAttribute("aria-disabled")).toBeNull();
      expect(
        rows()
          .filter((r) => r !== opus)
          .every((r) => r.getAttribute("aria-disabled") === "true"),
      ).toBe(true);
      key(opus, "Enter");
      await flush();
      expect(onPick).not.toHaveBeenCalled();
    });

    it("the flyout of the model that runs now applies an effort at once and stays open", async () => {
      const { onApplyCurrent } = await open({ onApplyCurrent: async () => true });
      key(row("Opus"), "ArrowLeft");
      await flush();
      const f = flyout()!;
      expect(f.getAttribute("aria-label")).toContain("Opus 5.5");
      expect(f.textContent).toContain("Claude · 1M 上下文");
      expect(f.textContent).toContain("推荐配置");
      const slider = f.querySelector<HTMLElement>('[role="slider"]')!;
      expect(document.activeElement).toBe(slider);
      expect(slider.getAttribute("aria-valuenow")).toBe("3");
      key(slider, "ArrowRight");
      await flush();
      expect(onApplyCurrent).toHaveBeenCalledWith({ effort: "max" });
      expect(flyout()).not.toBeNull();
      expect(stored("overrides")).toEqual({ "claude\nopus": { effort: "max" } });
    });

    it("the flyout of another model keeps its setup as an override, shown as customized until reset", async () => {
      const { onApplyCurrent } = await open({ onApplyCurrent: async () => true });
      act(() => row("Sonnet").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      const slider = flyout()!.querySelector<HTMLElement>('[role="slider"]')!;
      key(slider, "Home");
      await flush();
      expect(onApplyCurrent).not.toHaveBeenCalled();
      expect(stored("overrides")).toEqual({
        "claude\nsonnet": { effort: "low" },
      });
      expect(flyout()!.textContent).toContain("已自定义");
      act(() => button("恢复推荐").click());
      expect(stored("overrides")).toEqual({});
      expect(flyout()!.textContent).toContain("推荐配置");
    });

    it("Codex's current model takes effort and Fast in its flyout though its rows can't be picked", async () => {
      const state: PanelState = {
        current: { provider: "codex", model: "gpt-5.5", effort: "low" },
        recommended: [],
      };
      const { onApplyCurrent, onPick } = await open({
        providers: [codex({ unavailable: "Codex 不能换模型" })],
        state,
        onApplyCurrent: async () => true,
      });
      const gpt = row("GPT");
      // reachable for its flyout, so not announced as disabled; its pick is still off
      expect(gpt.getAttribute("aria-disabled")).toBeNull();
      key(gpt, "Enter");
      await flush();
      expect(onPick).not.toHaveBeenCalled();
      expect(flyout()).not.toBeNull();
      const fast = flyout()!.querySelector<HTMLButtonElement>("[data-fast-toggle]")!;
      expect(fast.getAttribute("aria-pressed")).toBe("false");
      act(() => fast.click());
      await flush();
      expect(onApplyCurrent).toHaveBeenCalledWith({ fast: true });
    });

    it("the current effort-only row is not greyed out and a tap opens its working slider", async () => {
      const state: PanelState = {
        current: { provider: "codex", model: "gpt-5.5", effort: "high" },
        recommended: [],
      };
      const { onApplyCurrent, onPick } = await open({
        providers: [codex()],
        state,
        onApplyCurrent: async () => true,
      });
      const gpt = row("GPT");
      expect(gpt.className).not.toContain("opacity-50");
      act(() => gpt.click());
      const slider = flyout()!.querySelector<HTMLElement>('[role="slider"]')!;
      key(slider, "Home");
      await flush();
      expect(onApplyCurrent).toHaveBeenCalledWith({ effort: "low" });
      expect(onPick).not.toHaveBeenCalled();
    });

    it("keeps actual effort and a visible reason when the session cannot change it", async () => {
      const reason = "This session has no shared control connection.";
      await open({
        providers: [
          codex({
            models: [
              {
                id: "gpt-5.5",
                name: "GPT 5.5",
                efforts: [],
                effortUnavailable: reason,
              },
            ],
          }),
        ],
        state: {
          current: { provider: "codex", model: "gpt-5.5", effort: "max" },
          recommended: [],
        },
        onApplyCurrent: async () => true,
      });
      const gpt = row("GPT");
      expect(gpt.querySelector("[data-row-setup]")!.textContent).toContain(effortTitle("max"));
      expect(gpt.textContent).toContain(reason);
      act(() => gpt.click());
      expect(flyout()!.textContent).toContain(reason);
      expect(flyout()!.querySelector('[role="slider"]')).toBeNull();
    });

    it("held by a dialog about the pick (#5054): stays open under its backdrop, leaving it the clicks, focus and Escape", async () => {
      const { onClose, render } = await open({ held: true });
      const shell = document.body.querySelector<HTMLElement>("[data-model-panel]")!;
      expect(shell.className).toContain("z-30");
      expect(shell.getAttribute("data-held")).toBe("true");
      const outside = document.createElement("button");
      document.body.append(outside);
      act(() => outside.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true })));
      act(() => outside.focus());
      key(outside, "Escape");
      expect(onClose).not.toHaveBeenCalled();
      // answered: back above the page, and outside closes it again
      act(() => render({ held: false }));
      expect(shell.className).toContain("z-50");
      act(() => outside.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true })));
      expect(onClose).toHaveBeenCalledTimes(1);
      outside.remove();
    });

    it("while a switch waits, the running model's row is picked back even where its provider's rows are off", async () => {
      const fixed = codex({ unavailable: "Codex 运行中不能换模型" });
      const { onPick } = await open({
        providers: [claude(), fixed],
        state: {
          current: { provider: "codex", model: "gpt-5.5" },
          pending: { provider: "claude", model: "opus" },
          recommended: [],
        },
      });
      const gpt = row("GPT");
      expect(gpt.getAttribute("aria-disabled")).toBeNull();
      key(gpt, "Enter");
      await flush();
      expect(onPick).toHaveBeenCalledWith(expect.objectContaining({ provider: "codex", model: "gpt-5.5" }));
    });

    it("Esc closes the flyout first (the focus back on its row), then the panel", async () => {
      const { onClose } = await open();
      const sonnet = row("Sonnet");
      sonnet.focus();
      key(sonnet, "ArrowLeft");
      expect(flyout()).not.toBeNull();
      key(document.activeElement ?? document.body, "Escape");
      expect(flyout()).toBeNull();
      expect(onClose).not.toHaveBeenCalled();
      expect(document.activeElement).toBe(row("Sonnet"));
      key(document.activeElement!, "Escape");
      expect(onClose).toHaveBeenCalledTimes(1);
    });

    it("the star saves a copy of the row's setup once; Favorites lists it, and its star removes it", async () => {
      await open();
      const star = () => document.body.querySelector('[data-panel-section="provider"]')!.querySelectorAll<HTMLButtonElement>('button[aria-label="存为收藏"]')[1];
      act(() => star().click());
      // the row's star is one way: a second press saves nothing new
      act(() => star().click());
      const saved = stored("favorites");
      expect(saved).toHaveLength(1);
      expect(saved[0]).toMatchObject({
        provider: "claude",
        model: "sonnet",
      });
      expect(document.body.querySelector("[data-panel-quick]")?.textContent).toContain("Sonnet 5");
      act(() => document.body.querySelector<HTMLButtonElement>('[data-panel-quick] button[aria-label="取消收藏"]')!.click());
      expect(stored("favorites")).toEqual([]);
      expect(document.body.querySelector("[data-panel-quick]")).toBeNull();
    });

    it("Recent lists the setups applied, most recent first", async () => {
      localStorage.setItem(
        panelStoreKey("agent", "recent"),
        JSON.stringify([
          { provider: "claude", model: "sonnet", effort: "low" },
          { provider: "claude", model: "opus", effort: "xhigh" },
        ]),
      );
      await open();
      expect([...document.body.querySelectorAll("[data-panel-quick] [data-panel-row]")].map((r) => r.querySelector(".truncate")?.textContent)).toEqual(["Claude · Sonnet 5", "Claude · Opus 5.5"]);
      expect(row("Opus").getAttribute("aria-pressed")).toBe("true");
      // a recent row has no flyout
      expect(row("Sonnet").querySelector("[data-row-customize]")).toBeNull();
    });

    it("keys: Tab or ↓ from the search goes to the rows, ↑↓ move, ↑ on the first goes back", async () => {
      await open();
      key(search(), "ArrowDown");
      expect(document.activeElement).toBe(row("Opus"));
      key(row("Opus"), "ArrowDown");
      expect(document.activeElement).toBe(row("Sonnet"));
      key(row("Sonnet"), "ArrowUp");
      key(row("Opus"), "ArrowUp");
      expect(document.activeElement).toBe(launcher("claude"));
      key(launcher("claude"), "ArrowUp");
      expect(document.activeElement).toBe(search());
      key(search(), "Tab");
      expect(document.activeElement).toBe(row("Opus"));
    });

    it("a search lists every provider's matches and offers a typed ID; picking it sends the ID", async () => {
      const { onPick } = await open();
      act(() => button("Codex").click());
      type(search(), "vendor/new-1");
      expect(rows().map((r) => r.textContent)).toEqual([expect.stringContaining("使用「vendor/new-1」")]);
      expect(row("使用「vendor/new-1」").textContent).toContain("Claude · 列表里没有，按输入的 ID 使用");
      key(search(), "Enter");
      await flush();
      expect(onPick).toHaveBeenCalledWith({
        provider: "claude",
        model: "vendor/new-1",
      });
      type(search(), "");
      expect(launcher("codex").getAttribute("aria-expanded")).toBe("true");
    });

    it("an ID typed before is in monospace with a second line and can be forgotten", async () => {
      const onForget = vi.fn();
      await open({ onForget });
      const typed = row("vendor/model-x");
      expect(typed.textContent).toContain("Claude · 输入过的");
      expect(typed.querySelector(".font-mono")).not.toBeNull();
      act(() => typed.querySelector<HTMLButtonElement>('button[aria-label="忘记「vendor/model-x」"]')!.click());
      expect(onForget).toHaveBeenCalledWith("claude", "vendor/model-x");
    });

    it("a provider still being read shows a spinner; one that failed says why and offers Retry", async () => {
      const onReload = vi.fn();
      await open({
        providers: [
          claude(),
          codex({ unavailable: undefined, models: null, loading: true }),
          {
            ...codex(),
            id: "cx2",
            name: "Codex 2",
            unavailable: undefined,
            models: null,
            error: "连不上",
          },
        ],
        onReload,
      });
      const sections = [...document.body.querySelectorAll('[data-panel-section="provider"]')];
      act(() => launcher("codex").click());
      expect(sections[1].querySelector('[role="status"]')?.textContent).toContain("正在读取模型");
      expect(sections[2].textContent).toContain("连不上");
      act(() => button("重试").click());
      expect(onReload).toHaveBeenCalledWith("cx2");
    });

    it("Configure models opens Settings › Model providers and closes the panel", async () => {
      const { onClose } = await open();
      act(() => button("配置模型").click());
      expect(onClose).toHaveBeenCalled();
      expect(navigated).toEqual(["/settings?tab=models#settings-providers"]);
    });

    it("repositions from the anchor on a height-only resize and closes on a width change", async () => {
      const rect = vi.spyOn(anchor, "getBoundingClientRect").mockReturnValue(new DOMRect(300, 650, 80, 24));
      const { onClose } = await open();
      const panel = document.querySelector<HTMLElement>("[data-model-panel]")!;
      expect(Number.parseFloat(panel.style.top)).toBeLessThan(650);

      rect.mockReturnValue(new DOMRect(300, 80, 80, 24));
      act(() => window.dispatchEvent(new Event("resize")));
      expect(panel.style.top).toBe("110px");
      expect(onClose).not.toHaveBeenCalled();

      vi.stubGlobal("innerWidth", window.innerWidth - 1);
      try {
        act(() => window.dispatchEvent(new Event("resize")));
        expect(onClose).toHaveBeenCalledTimes(1);
      } finally {
        vi.unstubAllGlobals();
      }
    });

    it("a press outside closes it; one on the pill (which toggles it itself) does not", async () => {
      const { onClose } = await open({
        header: <div data-testid="strip">跟随默认</div>,
      });
      expect(document.body.querySelector('[data-testid="strip"]')).not.toBeNull();
      act(() => {
        anchor.dispatchEvent(new Event("pointerdown", { bubbles: true }));
      });
      expect(onClose).not.toHaveBeenCalled();
      act(() => {
        search().dispatchEvent(new Event("pointerdown", { bubbles: true }));
      });
      expect(onClose).not.toHaveBeenCalled();
      act(() => {
        document.body.dispatchEvent(new Event("pointerdown", { bubbles: true }));
      });
      expect(onClose).toHaveBeenCalledTimes(1);
    });

    it("keeps an Agent's records apart from a Persona chat's, under this hub's address", () => {
      expect(panelStoreKey("agent", "favorites")).toBe("persona.modelPanel..agent.favorites");
      expect(panelStoreKey("assistant", "recent", "/hub")).toBe("persona.modelPanel./hub.assistant.recent");
    });
  });

  describe("launcher-first acceptance #10249", () => {
    const catalog = (n = 7): PanelProvider[] => Array.from({ length: n }, (_, i) => claude({ id: `account-${i}`, name: `Account ${i}`, defaultModel: "Opus 5.5", unavailable: i === 6 ? "Signed out" : undefined }));

    it("keeps seven summaries visible, expands only current, and picks another launcher in two actions", async () => {
      const { onPick } = await open({ providers: catalog(), state: { current: { provider: "account-2", model: "opus" }, recommended: [] } });
      expect(document.body.querySelectorAll("[data-panel-launcher]")).toHaveLength(7);
      expect([...document.body.querySelectorAll('[data-panel-launcher][aria-expanded="true"]')].map((el) => el.getAttribute("data-panel-launcher"))).toEqual(["account-2"]);
      expect(launcher("account-6").getAttribute("aria-description")).toBe("Signed out");
      for (const header of document.body.querySelectorAll<HTMLElement>("[data-panel-launcher]")) {
        // the launcher the chat runs on says "Current" and not its model again (#12315)
        if (header.dataset.panelLauncher === "account-2") {
          expect(header.textContent).toContain("当前");
          expect(header.textContent).not.toContain("Opus 5.5");
        } else expect(header.textContent).toContain("Claude Code · Opus 5.5 · 3 个模型");
      }
      act(() => launcher("account-4").click());
      const wanted = document.body.querySelector<HTMLElement>('[data-panel-row="model:account-4\\a sonnet"]')!;
      act(() => wanted.click());
      await flush();
      expect(onPick).toHaveBeenCalledWith({ provider: "account-4", model: "sonnet" });
    });

    it("without a current launcher starts all twelve collapsed, never hiding a launcher in another bucket", async () => {
      await open({ providers: catalog(12), state: { current: null, recommended: [] } });
      expect(document.body.querySelectorAll("[data-panel-launcher]")).toHaveLength(12);
      expect(document.body.querySelector('[data-panel-launcher][aria-expanded="true"]')).toBeNull();
      expect(rows()).toHaveLength(0);
      act(() => launcher("account-11").click());
      expect(rows()).toHaveLength(3);
    });

    it("search is flat, labels repeated model names with the launcher, and restores folding after clearing", async () => {
      await open({ providers: catalog(), state: { current: null, recommended: [] } });
      type(search(), "Sonnet");
      expect(rows()).toHaveLength(7);
      expect(document.body.querySelector("[data-panel-family]")).toBeNull();
      expect(document.body.querySelector("[data-panel-section]")).toBeNull();
      for (const [i, item] of rows().entries()) expect(item.textContent).toContain(`Account ${i}`);
      type(search(), "Account 4");
      expect(document.body.querySelectorAll("[data-panel-launcher]")).toHaveLength(1);
      expect(launcher("account-4")).not.toBeNull();
      act(() => launcher("account-4").click());
      expect(search().value).toBe("");
      expect(launcher("account-4").getAttribute("aria-expanded")).toBe("true");
    });

    it("search waits for unread launcher lists before claiming there are no matches", async () => {
      const { render } = await open({ providers: [claude(), codex({ models: null, loading: true, unavailable: undefined })] });
      type(search(), "unlisted model");
      expect(document.body.querySelector('[role="status"]')?.textContent).toContain("正在读取模型");
      expect(document.body.textContent).not.toContain("没有匹配的模型");
      act(() => render({ providers: [claude(), codex({ models: [], unavailable: undefined })] }));
      expect(document.body.querySelector('[role="status"]')).toBeNull();
      expect(document.body.textContent).toContain("没有匹配的模型");
    });

    it("search Enter skips an unavailable launcher and picks the first available result", async () => {
      const { onPick } = await open({ providers: [
        claude({ id: "blocked", unavailable: "Signed out" }),
        claude({ id: "ready" }),
      ] });
      type(search(), "Sonnet");
      expect(rows().map((item) => item.getAttribute("aria-disabled"))).toEqual(["true", null]);
      key(search(), "Enter", { isComposing: true });
      expect(onPick).not.toHaveBeenCalled();
      key(search(), "Enter");
      await flush();
      expect(onPick).toHaveBeenCalledExactlyOnceWith({ provider: "ready", model: "sonnet" });
    });

    it("search keeps the running model's recorded effort even when its catalog cannot change it", async () => {
      await open({ providers: [codex({ models: [{ id: "gpt-5.5", name: "GPT 5.5", efforts: [] }] })], state: { current: { provider: "codex", model: "gpt-5.5", effort: "max" }, recommended: [] }, onApplyCurrent: async () => true });
      type(search(), "GPT");
      expect(row("GPT").querySelector("[data-row-setup]")!.textContent).toContain(effortTitle("max"));
    });

    it("typed IDs name their launcher and send that exact launcher", async () => {
      const { onPick } = await open({ providers: catalog(2) });
      type(search(), "vendor/new-model");
      const typed = rows().filter((r) => r.dataset.panelRow?.startsWith("typed:"));
      expect(typed).toHaveLength(2);
      expect(typed[1].textContent).toContain("Account 1");
      act(() => typed[1].click());
      await flush();
      expect(onPick).toHaveBeenCalledWith({ provider: "account-1", model: "vendor/new-model" });
    });

    it("combines favorites and recent into at most three distinct one-action saved setups", async () => {
      localStorage.setItem(panelStoreKey("agent", "favorites"), JSON.stringify([{ uid: "saved", provider: "claude", model: "sonnet", effort: "low" }]));
      localStorage.setItem(
        panelStoreKey("agent", "recent"),
        JSON.stringify([
          { provider: "claude", model: "sonnet", effort: "low" },
          { provider: "claude", model: "opus" },
          { provider: "codex", model: "gpt-5.5" },
          { provider: "claude", model: "vendor/model-x" },
        ]),
      );
      const { onPick } = await open();
      const quick = [...document.body.querySelectorAll<HTMLElement>("[data-panel-quick] [data-panel-row]")];
      expect(quick).toHaveLength(3);
      expect(quick[0].textContent).toContain("Claude");
      act(() => quick[0].click());
      await flush();
      expect(onPick).toHaveBeenCalledWith({ provider: "claude", model: "sonnet", effort: "low" });
    });
  });

  describe("a long list", () => {
    const many = (n: number): PanelProvider => ({
      id: "gw",
      name: "Gateway",
      engine: "claude",
      models: Array.from({ length: n }, (_, i) => ({
        id: `gw-model-${i}`,
        name: `Gateway ${i}`,
        efforts: [],
      })),
    });

    it("an expanded launcher keeps its complete list, without a second view or bucket", async () => {
      await open({ providers: [claude(), many(20)] });
      expect(rows().filter((r) => r.textContent?.includes("Gateway "))).toHaveLength(0);
      act(() => launcher("gw").click());
      expect(rows().filter((r) => r.textContent?.includes("Gateway "))).toHaveLength(20);
      expect(document.body.querySelector("[data-panel-more]")).toBeNull();
    });

    it.each(["", "A detailed model"])("a name cut short shows the launcher and whole model ID; others add them only on a touch screen (description: %s)", async (description) => {
      const sw = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollWidth");
      const cw = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientWidth");
      // a name longer than 20 characters does not fit
      Object.defineProperty(HTMLElement.prototype, "scrollWidth", {
        configurable: true,
        get(this: HTMLElement) {
          return (this.textContent?.length ?? 0) * 10;
        },
      });
      Object.defineProperty(HTMLElement.prototype, "clientWidth", {
        configurable: true,
        get() {
          return 200;
        },
      });
      try {
        const long = "vendor/very-long-model-name-2026-11-01-preview";
        await open({
          providers: [
            claude({
              models: [
                { id: long, name: long, description, efforts: [] },
                { id: "sonnet", name: "Sonnet 5", efforts: [] },
              ],
            }),
            codex(),
          ],
          state: { current: null, recommended: [] },
        });
        act(() => launcher("claude").click());
        const cut = row(long).querySelector<HTMLElement>("[data-row-id]")!;
        expect(cut.dataset.rowId).toBe("always");
        expect(cut.textContent).toBe(`Claude · ${long}`);
        expect(cut.firstElementChild!.className).toContain("line-clamp-2");
        type(search(), "sonnet");
        const short = row("Sonnet 5").querySelector<HTMLElement>("[data-row-id]")!;
        expect(short.dataset.rowId).toBe("touch");
        expect(short.className).toContain("hidden");
        expect(short.textContent).toBe("Claude · sonnet");
      } finally {
        if (sw) Object.defineProperty(HTMLElement.prototype, "scrollWidth", sw);
        if (cw) Object.defineProperty(HTMLElement.prototype, "clientWidth", cw);
      }
    });
  });

  describe("model families", () => {
    const max = (): PanelProvider => ({
      id: "claude-max",
      name: "claude-max",
      engine: "claude",
      models: [
        {
          id: "default",
          name: "Default (recommended)",
          resolved: "claude-opus-5-5",
          efforts: [],
        },
        {
          id: "opus",
          name: "Opus 5.5",
          resolved: "claude-opus-5-5",
          efforts: [], series: { key: "claude:opus", label: "Claude Opus", version: [5, 5], rank: 1 },
        },
        {
          id: "fable",
          name: "Fable 5.2",
          resolved: "claude-fable-5-2",
          efforts: [], series: { key: "claude:fable", label: "Claude Fable", version: [5, 2], rank: 0 },
        },
        { id: "claude-fable-5", name: "Fable 5", efforts: [], series: { key: "claude:fable", label: "Claude Fable", version: [5], rank: 0 } },
        { id: "claude-opus-4-8", name: "Opus 4.8", efforts: [], series: { key: "claude:opus", label: "Claude Opus", version: [4, 8], rank: 1 } },
        { id: "claude-opus-4-7", name: "Opus 4.7", efforts: [], series: { key: "claude:opus", label: "Claude Opus", version: [4, 7], rank: 1 } },
      ],
    });
    const names = () => rows().map((r) => r.querySelector(".truncate")?.textContent);
    const fold = (family: string) => document.body.querySelector<HTMLButtonElement>(`[data-panel-fold$="claude:${family}"]`)!;

    it("each family under its name, the newest marked Latest; Earlier versions unfolds and folds; a search finds the folded", async () => {
      await open({
        providers: [max(), codex()],
        state: { current: null, recommended: [] },
      });
      act(() => launcher("claude-max").click());
      expect([...document.body.querySelectorAll("[data-panel-family]")].map((f) => f.getAttribute("aria-label"))).toEqual(["Claude Fable", "Claude Opus"]);
      expect(names()).toEqual(["Default (recommended)", "Fable 5.2", "Opus 5.5"]);
      expect(row("Opus 5.5").querySelector("[data-row-latest]")?.textContent).toBe("最新");
      expect(row("Default (recommended)").querySelector("[data-row-latest]")).toBeNull();

      const opus = fold("opus");
      expect(opus.textContent).toBe("更早版本 · 2");
      expect(opus.getAttribute("aria-label")).toBe("Claude Opus：显示 2 个更早版本");
      expect(opus.getAttribute("aria-expanded")).toBe("false");
      act(() => opus.click());
      expect(names()).toEqual(["Default (recommended)", "Fable 5.2", "Opus 5.5", "Opus 4.8", "Opus 4.7"]);
      expect(fold("opus").getAttribute("aria-expanded")).toBe("true");
      expect(fold("opus").textContent).toBe("收起更早版本");
      act(() => fold("opus").click());
      expect(names()).not.toContain("Opus 4.8");

      type(search(), "opus 4.7");
      expect(names()).toEqual(["Opus 4.7"]);
      expect(document.body.querySelector("[data-panel-fold]")).toBeNull();
    });

    it("the older model that runs now stays in its family, and ↑↓ walk the rows shown", async () => {
      await open({
        providers: [max(), codex()],
        state: {
          current: { provider: "claude-max", model: "claude-opus-4-7" },
          recommended: [],
          starting: true,
        },
      });
      expect(names()).toEqual(["Default (recommended)", "Fable 5.2", "Opus 5.5", "Opus 4.7"]);
      expect(fold("opus").textContent).toBe("更早版本 · 1");
      const now = row("Opus 4.7");
      expect(now.hasAttribute("data-current")).toBe(true);
      act(() => now.focus());
      await key(now, "ArrowUp");
      expect(document.activeElement).toBe(row("Opus 5.5"));
    });
  });
});

// Back and the model panel on a narrow screen (#11442): Back closes it (its flyout with it) and stays where it opened;
// closed from the page it takes its history entry back off; in New Agent's sheet a pick leaves the sheet open for the
// next Back; Configure models goes on only once the panel's entry is off, so the page it opens replaces the sheet's.
describe("back", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (orig) => {
      const { overlayDepth } = await import("../../lib/back-close");
      return { ...(await orig<typeof import("../../lib/router")>()), navigate: (to: string) => navigatedBack.push({ to, depth: overlayDepth() }) };
    })(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  beforeAll(() => {
    mediaStub.use = backStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const claude: PanelProvider = {
    id: "claude",
    name: "Claude",
    engine: "claude",
    models: [
      { id: "opus", name: "Opus 5.5", efforts: ["low", "medium", "high"], defaultEffort: "high" },
      { id: "sonnet", name: "Sonnet 5", efforts: ["low", "medium", "high"], defaultEffort: "medium" },
    ],
  };

  const state: PanelState = { current: { provider: "claude", model: "opus", effort: "high" }, recommended: ["claude"] };

  let host: HTMLDivElement;

  let root: Root;

  let anchor: HTMLButtonElement;

  beforeAll(async () => {
    await initI18n("zh-Hans");
  });

  beforeEach(() => {
    media.narrow = true;
    media.phone = false;
    media.full = false;
    localStorage.clear();
    navigatedBack.length = 0;
    history.pushState(null, "", "/");
    anchor = document.createElement("button");
    document.body.append(anchor);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    host.remove();
    anchor.remove();
    if (onOverlayEntry()) await settle();
  });

  const flush = () => act(async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); });

  // A page close schedules Back. Wait for the history traversal itself.
  const nextPop = () => new Promise<void>((resolve) => addEventListener("popstate", () => resolve(), { once: true }));
  const settle = () => act(nextPop);

  const goBack = () => act(async () => {
    const popped = nextPop();
    history.back();
    await popped;
  });

  const panel = () => document.body.querySelector<HTMLElement>("[data-model-panel]");

  const flyout = () => document.body.querySelector("[data-model-flyout]");

  const row = (text: string) => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")].find((r) => r.textContent?.includes(text))!;

  const configure = () => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === "配置模型")!;

  /** The panel as a pill shows it: open until its onClose. `sheet`: inside a Dialog, as New Agent's is, and opened from
   *  its pill once the sheet is up (the sheet takes the focus as it opens, which closes a panel already there). */
  function Harness({ sheet, onSheetClose, onConfigure }: { sheet?: boolean; onSheetClose?: () => void; onConfigure?: (close: () => void) => void }) {
    const [open, setOpen] = useState(!sheet);
    const [dialog, setDialog] = useState(true);
    const closeSheet = () => {
      setDialog(false);
      onSheetClose?.();
    };
    const body = open && (
      <ModelPanel
        anchor={anchor}
        onClose={() => setOpen(false)}
        providers={[claude]}
        state={state}
        scope="agent"
        onPick={async () => true}
        onConfigure={onConfigure && (() => onConfigure(closeSheet))}
      />
    );
    if (!sheet) return body;
    return (
      <Dialog open={dialog} onClose={closeSheet} title="新建 Agent">
        <button type="button" data-pill onClick={() => setOpen(true)} />
        {body}
      </Dialog>
    );
  }

  const mount = async (props: Parameters<typeof Harness>[0] = {}) => {
    act(() => root.render(<Harness {...props} />));
    await flush();
    if (!props.sheet) return;
    act(() => document.body.querySelector<HTMLButtonElement>("[data-pill]")!.click());
    await flush();
  };

  describe("Back with the model panel open (#11442)", () => {
    it("closes it with its flyout in one Back on a narrow screen, staying on the page", async () => {
      const at = location.href;
      await mount();
      expect(onOverlayEntry()).toBe(true);
      act(() => row("Sonnet").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      expect(flyout()).not.toBeNull();
      await goBack();
      expect(panel()).toBeNull();
      expect(flyout()).toBeNull();
      expect(location.href).toBe(at);
      expect(onOverlayEntry()).toBe(false);
    });

    it("on a phone goes from a model's setup, which stands in the list's place, to the list, and then closes it", async () => {
      media.phone = true;
      await mount();
      act(() => row("Sonnet").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      const seen = () => panel()!.style.visibility;
      expect([flyout() !== null, seen()]).toEqual([true, "hidden"]);
      await goBack();
      expect([flyout(), seen(), onOverlayEntry()]).toEqual([null, "", true]);
      await goBack();
      expect([panel(), onOverlayEntry()]).toEqual([null, false]);
    });

    it("closed from the page (Esc, a press outside), takes its entry back off", async () => {
      await mount();
      act(() => void dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
      expect(panel()).toBeNull();
      await settle();
      expect(onOverlayEntry()).toBe(false);

      act(() => root.render(<></>));
      await mount();
      expect(onOverlayEntry()).toBe(true);
      act(() => void document.body.dispatchEvent(new Event("pointerdown", { bubbles: true })));
      expect(panel()).toBeNull();
      await settle();
      expect(onOverlayEntry()).toBe(false);
    });

    it("in New Agent's sheet, a pick closes only the panel; the next Back closes the sheet", async () => {
      media.phone = true;
      const onSheetClose = vi.fn();
      await mount({ sheet: true, onSheetClose });
      expect(overlayDepth()).toBe(2);
      const popped = nextPop();
      act(() => row("Sonnet").click());
      await flush();
      expect(panel()).toBeNull();
      await act(() => popped);
      expect(overlayDepth()).toBe(1);
      expect(onSheetClose).not.toHaveBeenCalled();
      expect(document.body.querySelector('[role="dialog"]')).not.toBeNull();
      await goBack();
      expect(onSheetClose).toHaveBeenCalledTimes(1);
      expect(onOverlayEntry()).toBe(false);
    });

    it("Configure models goes on once the panel's entry is off: the sheet's is the one its page replaces", async () => {
      media.phone = true;
      const depths: number[] = [];
      await mount({ sheet: true, onConfigure: (closeSheet) => (depths.push(overlayDepth()), closeSheet()) });
      act(() => configure().click());
      expect(panel()).toBeNull();
      expect(depths).toEqual([]);
      await settle();
      expect(depths).toEqual([1]);
    });

    it("Configure models without a caller's own opens Settings once the panel's entry is off", async () => {
      await mount();
      act(() => configure().click());
      expect(navigatedBack).toEqual([]);
      await settle();
      expect(navigatedBack).toEqual([{ to: "/settings?tab=models#settings-providers", depth: 0 }]);
    });

    it("spans a narrow phone, the same edge each side, instead of standing by its pill", async () => {
      vi.spyOn(anchor, "getBoundingClientRect").mockReturnValue(new DOMRect(242, 650, 80, 24));
      media.phone = true;
      await mount();
      expect(panel()!.style.left).toBe("322px"); // by the pill's right edge (jsdom draws it 0 wide)
      act(() => root.render(null));
      media.full = true;
      await mount();
      expect(panel()!.style.left).toBe("8px");
      expect(panel()!.style.width).toBe("calc(100vw - 16px)");
    });

    it("adds no entry on a wide screen, where Configure models goes at once", async () => {
      media.narrow = false;
      const before = history.state;
      await mount();
      expect(panel()).not.toBeNull();
      expect(history.state).toBe(before);
      act(() => configure().click());
      expect(navigatedBack).toEqual([{ to: "/settings?tab=models#settings-providers", depth: 0 }]);
    });
  });
});

// What the unified model panel gained for New Agent (#5104), as a person uses it: the follow row on top (checked while
// followed, applied on a click), no Recommended group for an Agent not started yet, the engines a model runs with in its
// flyout (another one picked on a click), "How to fix" under a launcher that failed its check, "Configure models" handed
// to the caller, and the effort slider with no level set.
describe("new agent", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (orig) => ({ ...(await orig<typeof import("../../lib/router")>()), navigate: (to: string) => navigated.push(to) }))(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  beforeAll(() => {
    mediaStub.use = newAgentStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const flush = () => act(async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); });

  const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

  const claude: PanelProvider = {
    id: "claude",
    name: "Claude",
    engine: "claude",
    typable: true,
    models: [
      { id: "default", name: "默认：Opus 5.5", efforts: EFFORTS, providerDefault: true },
      { id: "opus", name: "Opus 5.5", efforts: EFFORTS },
      { id: "gateway/glm-5.3", name: "glm-5.3", efforts: ["low", "medium", "high"] },
    ],
  };

  const codex: PanelProvider = { id: "codex", name: "Codex", engine: "codex", models: [{ id: "gpt-5.5", name: "5.5", efforts: [] }, { id: "gateway/glm-5.3", name: "glm-5.3", efforts: [] }] };

  const blocked: PanelProvider = { id: "work_gw", name: "work_gw", engine: "claude", models: [{ id: "default", name: "默认", efforts: [], providerDefault: true }], unavailable: "这台电脑的终端里用不了" };

  const state: PanelState = { current: { provider: "claude", model: "default" }, recommended: [], starting: true };

  let host: HTMLDivElement;

  let root: Root;

  let anchor: HTMLButtonElement;

  beforeEach(() => {
    localStorage.clear();
    navigated.length = 0;
    anchor = document.createElement("button");
    document.body.append(anchor);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    anchor.remove();
  });

  async function open(o: { follow?: boolean; active?: boolean; onConfigure?: () => void; state?: PanelState; providers?: PanelProvider[]; onRecheck?: (id: string) => Promise<void> } = {}) {
    const onClose = vi.fn();
    const onPick = vi.fn(async () => true);
    const onApplyCurrent = vi.fn(async () => true);
    const onFollow = vi.fn(() => true);
    const onHelp = vi.fn();
    act(() =>
      root.render(
        <ModelPanel
          anchor={anchor}
          onClose={onClose}
          providers={o.providers ?? [claude, blocked, codex]}
          onRecheck={o.onRecheck}
          state={o.state ?? state}
          scope="agent"
          onPick={onPick}
          onApplyCurrent={onApplyCurrent}
          follow={o.follow === false ? undefined : { active: o.active ?? true, label: "跟随模型配置", detail: "Claude · Opus 5.5", onFollow }}
          engines
          onHelp={onHelp}
          onConfigure={o.onConfigure}
        />,
      ),
    );
    await flush();
    return { onClose, onPick, onApplyCurrent, onFollow, onHelp };
  }

  const rows = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")];

  const row = (text: string, group?: string) => rows().find((r) => r.textContent?.includes(text) && (!group || r.closest("[data-panel-section]")?.getAttribute("aria-label") === group))!;

  const groups = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-section]")].map((g) => g.getAttribute("aria-label"));

  const button = (label: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.getAttribute("aria-label") === label || b.textContent?.trim() === label)!;

  const key = (el: Element, k: string) => act(() => { el.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true })); });

  const flyout = () => document.body.querySelector<HTMLElement>("[data-model-flyout]");

  const stored = (kind: "recent") => JSON.parse(localStorage.getItem(panelStoreKey("agent", kind)) ?? "null");

  describe("the model panel for a new Agent", () => {
    it("shows a failing launcher with a warning and recheck without disabling its default", async () => {
      const agy: PanelProvider = {
        id: "agy", name: "Antigravity", engine: "agy",
        launchWarning: "Trajectory database was opened elsewhere",
        models: [{ id: "default", name: "AGY Default", efforts: [], providerDefault: true }],
      };
      let finishProbe!: () => void;
      const probe = new Promise<void>((resolve) => { finishProbe = resolve; });
      const onRecheck = vi.fn(() => probe);
      const { onPick } = await open({ providers: [claude, agy], onRecheck });
      const header = document.querySelector<HTMLButtonElement>('[data-panel-launcher="agy"], [data-panel-side="agy"]')!;
      expect(header.querySelector("[data-launcher-warning]")).not.toBeNull();
      expect(header.getAttribute("aria-description")).toBe(agy.launchWarning);
      act(() => header.click());
      await flush();
      const warning = document.querySelector("[data-launcher-health-warning]")!;
      expect(warning.textContent).toContain(agy.launchWarning);
      const recheck = warning.querySelector<HTMLButtonElement>("button")!;
      act(() => recheck.click());
      expect(recheck.disabled).toBe(true);
      act(() => recheck.click());
      expect(onRecheck).toHaveBeenCalledExactlyOnceWith("agy");
      await act(async () => row("AGY Default").click());
      expect(onPick).toHaveBeenCalledWith(expect.objectContaining({ provider: "agy", model: "default" }));
      await act(async () => finishProbe());
      expect(recheck.disabled).toBe(false);
    });

    it("a follow row on top, checked while followed; no Presets or Recommended group", async () => {
      await open();
      const follow = document.body.querySelector<HTMLElement>("[data-follow-row]")!;
      expect(follow.textContent).toContain("跟随模型配置");
      expect(follow.textContent).toContain("Claude · Opus 5.5");
      expect(follow.getAttribute("aria-pressed")).toBe("true");
      // the list opens at its top, on the follow row (the panel scrolls to the first row marked current)
      expect(document.body.querySelector("[data-current]")).toBe(follow);
      expect(groups()).toEqual(["Claude", "work_gw", "Codex"]);
      // the model that runs stays lit in its own group
      expect(row("默认：Opus 5.5", "Claude").getAttribute("aria-pressed")).toBe("true");
    });

    it("the follow row applies on a click and closes the panel; nothing goes into Recent", async () => {
      const { onFollow, onClose } = await open({ active: false });
      const follow = document.body.querySelector<HTMLElement>("[data-follow-row]")!;
      expect(follow.getAttribute("aria-pressed")).toBe("false");
      key(follow, "Enter");
      await flush();
      expect(onFollow).toHaveBeenCalled();
      expect(onClose).toHaveBeenCalled();
      expect(stored("recent")).toBeNull();
    });

    it("a launcher that failed its check: rows off, its reason once, How to fix handed to the caller", async () => {
      const { onHelp, onPick } = await open();
      const section = [...document.body.querySelectorAll<HTMLElement>("[data-panel-section]")].find((g) => g.getAttribute("aria-label") === "work_gw")!;
      // folded, the reason is the launcher's mark and tooltip (#12315); opened, a line above its rows
      expect(section.querySelector("[data-panel-launcher]")!.getAttribute("aria-description")).toBe("这台电脑的终端里用不了");
      expect(section.textContent).not.toContain("这台电脑的终端里用不了");
      act(() => section.querySelector<HTMLButtonElement>("[data-panel-launcher]")!.click());
      expect(section.textContent).toContain("这台电脑的终端里用不了");
      const r = section.querySelector<HTMLElement>("[data-panel-row]")!;
      expect(r.getAttribute("aria-disabled")).toBe("true");
      act(() => r.click());
      expect(onPick).not.toHaveBeenCalled();
      act(() => button("怎么修好").click());
      expect(onHelp).toHaveBeenCalledWith("work_gw");
    });

    it("a model's flyout lists the engines it runs with here; another one is picked on a click", async () => {
      const { onPick, onClose } = await open();
      act(() => row("glm-5.3", "Claude").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      const pills = [...flyout()!.querySelectorAll<HTMLButtonElement>("[data-engine-choice]")];
      expect(pills.map((p) => `${p.dataset.engineChoice}${p.getAttribute("aria-pressed") === "true" ? "*" : ""}`)).toEqual(["claude*", "codex"]);
      act(() => pills[1].click());
      await flush();
      expect(onPick).toHaveBeenCalledWith({ provider: "codex", model: "gateway/glm-5.3" });
      expect(onClose).toHaveBeenCalled();
    });

    it("a Default row is its launcher's own: its flyout shows its engine alone", async () => {
      await open();
      act(() => row("默认：Opus 5.5", "Claude").querySelector<HTMLButtonElement>("[data-row-customize]")!.click());
      expect(flyout()!.querySelectorAll("[data-engine-choice]")).toHaveLength(0);
    });

    it("no effort set: the slider says the model's default; a level picked applies at once", async () => {
      const { onApplyCurrent } = await open();
      key(row("默认：Opus 5.5", "Claude"), "ArrowLeft");
      await flush();
      const slider = flyout()!.querySelector<HTMLElement>('[role="slider"]')!;
      expect(slider.getAttribute("aria-valuetext")).toBe("模型默认");
      expect(slider.getAttribute("aria-valuenow")).toBeNull();
      key(slider, "ArrowRight");
      await flush();
      expect(onApplyCurrent).toHaveBeenLastCalledWith({ effort: "low" });
    });

    it("Reset to recommended on the chosen model with no default effort goes back to none", async () => {
      // the form took the level picked above (the panel keeps it as that model's setup too)
      localStorage.setItem(panelStoreKey("agent", "overrides"), JSON.stringify({ "claude\ndefault": { effort: "low" } }));
      const { onApplyCurrent } = await open({ state: { ...state, current: { provider: "claude", model: "default", effort: "low" } } });
      key(row("默认：Opus 5.5", "Claude"), "ArrowLeft");
      await flush();
      expect(flyout()!.textContent).toContain("已自定义");
      act(() => button("恢复推荐").click());
      await flush();
      expect(onApplyCurrent).toHaveBeenLastCalledWith({ effort: "" });
    });

    it("Configure models goes to the caller when it takes it over", async () => {
      const onConfigure = vi.fn();
      const { onClose } = await open({ onConfigure });
      act(() => button("配置模型").click());
      expect(onClose).toHaveBeenCalled();
      expect(onConfigure).toHaveBeenCalled();
      expect(navigated).toEqual([]);
    });
  });
});
