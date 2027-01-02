// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { initI18n } from "../i18n";
import { conversationKey } from "../lib/assistant-chat";
import { onDraftEvent, storeDraft, type DraftEvent } from "../lib/drafts";
import { getState, reset } from "../lib/store";
import { PINNED_USAGE_ACCOUNTS_KEY, resetPinnedUsageAccounts, type UsageAccount } from "../lib/usage-windows";
import { UsageBars } from "./UsageBars";
import { UsagePopover } from "./UsagePopover";
import { unconnectedUsageProviders } from "./UsageUnconnected";

const NOW = new Date(2026, 10, 5, 10, 0, 0).getTime();
const H = 3600_000;
const iso = (ms: number) => new Date(NOW + ms).toISOString();
const balanceAccount = (id: string, amount: string, o: Partial<UsageAccount> = {}): UsageAccount => ({
  id,
  provider: "deepseek",
  name: "DeepSeek",
  sampled_at: iso(-12_000),
  windows: [],
  balance: { amount, currency: "CNY" },
  ...o,
});
const account = (id: string, used5: number, used7: number, o: Partial<UsageAccount> = {}): UsageAccount => ({
  id,
  provider: "codex",
  name: `账号 ${id}`,
  sampled_at: iso(-12_000),
  windows: [
    { label: "5h", window_minutes: 300, used_percent: used5, resets_at: iso(3 * H) },
    { label: "7d", window_minutes: 10080, used_percent: used7, resets_at: iso(2 * 24 * H + 3 * H) },
  ],
  ...o,
});

describe("the sidebar's usage strip", () => {
  it("is not drawn without data", () => {
    expect(renderToStaticMarkup(<UsageBars accounts={[]} now={NOW} />)).toBe("");
    // all samples older than three days
    expect(renderToStaticMarkup(<UsageBars accounts={[account("a", 10, 10, { sampled_at: iso(-80 * H) })]} now={NOW} />)).toBe("");
  });
  it("prioritizes distinct providers first, fills available slots, and marks 80%+ caution and 90%+ critical", () => {
    const html = renderToStaticMarkup(
      <UsageBars
        accounts={[
          account("a", 82, 20),
          account("b", 92, 30),
          account("c", 50, 60, { provider: "claude" }),
          account("d", 40, 45, { provider: "agy" }),
          account("e", 15, 25),
        ]}
        now={NOW}
      />,
    );
    expect(html.match(/role="progressbar"/g)).toHaveLength(4);
    expect(html.indexOf("账号 b")).toBeLessThan(html.indexOf("账号 c"));
    expect(html.indexOf("账号 c")).toBeLessThan(html.indexOf("账号 d"));
    expect(html.indexOf("账号 d")).toBeLessThan(html.indexOf("账号 a"));
    expect(html).not.toContain("账号 e");
    expect(html).toContain("详情中还有 1 项");
    expect(html).toMatch(/bg-red[^>]*style="width:92%/);
    expect(html).toMatch(/bg-amber[^>]*style="width:82%/);
    expect(html).toMatch(/bg-green[^>]*style="width:60%/);
    expect(html).toContain("text-red");
    expect(html).toContain('aria-expanded="false"');
  });
  it("adapts visible pill count dynamically to measured container width via ResizeObserver", async () => {
    const OriginalRO = globalThis.ResizeObserver;
    let observerCallback: ResizeObserverCallback | undefined;
    globalThis.ResizeObserver = class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observerCallback = cb;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    const many = [
      account("codex-1", 85, 20, { provider: "codex" }),
      account("claude-1", 75, 20, { provider: "claude" }),
      account("agy-1", 65, 20, { provider: "agy" }),
      account("codex-2", 55, 20, { provider: "codex" }),
      account("claude-2", 45, 20, { provider: "claude" }),
      account("agy-2", 35, 20, { provider: "agy" }),
    ];
    try {
      await act(async () => root.render(<UsageBars accounts={many} now={NOW} />));
      expect(host.querySelectorAll("[data-usage-summary]")).toHaveLength(4);
      expect(host.querySelector("[data-usage-overflow]")?.textContent).toContain("+2");

      const wide = (width: number) => act(async () => { observerCallback?.([{ contentRect: { width } } as ResizeObserverEntry], {} as ResizeObserver); });
      // the row of a 284 px sidebar, then of one that was dragged wider: an item takes 67 px at every width, its line lies under it
      await wide(234);
      expect(host.querySelectorAll("[data-usage-summary]")).toHaveLength(3);
      expect(host.querySelector("[data-usage-overflow]")?.textContent).toContain("+3");
      expect(host.querySelectorAll("[data-usage-summary] [role=progressbar]")).toHaveLength(3);
      await wide(310);
      expect(host.querySelectorAll("[data-usage-summary]")).toHaveLength(4);
      expect(host.querySelector("[data-usage-overflow]")?.textContent).toContain("+2");

      await act(async () => {
        observerCallback?.([{ contentRect: { width: 560 } } as ResizeObserverEntry], {} as ResizeObserver);
      });
      expect(host.querySelectorAll("[data-usage-summary]")).toHaveLength(6);
      expect(host.querySelector("[data-usage-overflow]")).toBeNull();
    } finally {
      globalThis.ResizeObserver = OriginalRO;
      await act(async () => root.unmount());
      host.remove();
    }
  });
  it("opens its details on intent, including the gateway's retained-number warning", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    try {
      await act(async () => root.render(<UsageBars accounts={[account("a", 10, 20, { problem: "unreachable" })]} now={NOW} />));
      expect(host.querySelector("[role=dialog]")).toBeNull();
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-bars] > button")!.click());
      await vi.waitFor(() => expect(host.querySelector("[role=dialog] button[aria-expanded]")).not.toBeNull());
      const dialog = host.querySelector<HTMLElement>("[role=dialog]")!;
      // compact first: one row per provider, its windows behind a click
      expect(dialog.querySelector("[data-usage-provider]")).toBeNull();
      const provider = dialog.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
      expect(provider.textContent).toContain("Codex");
      await act(async () => provider.click());
      expect(provider.getAttribute("aria-expanded")).toBe("true");
      expect(dialog.querySelector("[data-usage-provider=codex]")?.textContent).toContain("5h");
      const detailed = Array.from(dialog.querySelectorAll("button")).find((button) => button.textContent === "详细")!;
      await act(async () => detailed.click());
      expect(dialog.textContent).toContain("网关暂时读不到，显示的是上次的数字");
      detailed.focus();
      await act(async () => detailed.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
      expect(host.querySelector("[role=dialog]")).toBeNull();
      expect(document.activeElement).toBe(host.querySelector("[data-usage-bars] > button"));
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });
  it("marks a stale account", () => {
    expect(renderToStaticMarkup(<UsageBars accounts={[account("a", 10, 20, { stale: true })]} now={NOW} />)).toContain("数据已过期");
  });
  it("marks a kept account stale once its stale_at has passed, though the hub said it was fresh (#1905)", () => {
    const kept = account("a", 10, 20, { stale_at: iso(-60_000) });
    expect(renderToStaticMarkup(<UsageBars accounts={[kept]} now={NOW} />)).toContain("数据已过期");
    expect(renderToStaticMarkup(<UsageBars accounts={[{ ...kept, stale_at: iso(60_000) }]} now={NOW} />)).not.toContain("数据已过期");
  });
});

describe("a prepaid balance in the sidebar (#11825)", () => {
  it("shows the amount and currency ahead of duplicate-provider window accounts", () => {
    const html = renderToStaticMarkup(
      <UsageBars
        accounts={[
          balanceAccount("ds", "12.34"),
          account("a", 10, 20),
          account("b", 85, 30),
          account("c", 50, 60, { provider: "claude" }),
          account("d", 35, 40),
        ]}
        now={NOW}
      />,
    );
    expect(html).toContain("CNY 12.34");
    expect(html.match(/role="progressbar"/g)).toHaveLength(3); // the balance takes no bar
    expect(html).toContain("账号 b");
    expect(html).toContain("账号 c");
    expect(html).toContain("账号 d");
    expect(html).not.toContain("账号 a");
    expect(html.indexOf("CNY 12.34")).toBeLessThan(html.indexOf("账号 d"));
  });
  it("shows a genuine zero as an amount, not as no data", () => {
    const html = renderToStaticMarkup(<UsageBars accounts={[balanceAccount("ds", "0.00")]} now={NOW} />);
    expect(html).toContain("CNY 0.00");
    expect(html).toMatch(/text-orange[^>]*>CNY 0\.00/);
    expect(html).not.toContain("余额无法读取");
  });
  it("shows a failed read as no amount and keeps healthy window accounts", () => {
    const failed = balanceAccount("ds", "12.34", { balance: undefined, problem: "unreachable", stale: true });
    const html = renderToStaticMarkup(<UsageBars accounts={[failed, account("a", 10, 20)]} now={NOW} />);
    expect(html).toContain(">—<");
    expect(html).toContain("账号 a");
    expect(html.match(/role="progressbar"/g)).toHaveLength(1);
    expect(html).toContain("data-stale");
    expect(html).not.toContain("opacity-60");
    // the words behind it are the popover's (it is not first-screen code)
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[failed]} now={NOW} />)).toContain("余额无法读取");
  });
  it("shows the amount, the sample age and both kinds of account in the popover", () => {
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[balanceAccount("ds", "12.34"), account("a", 70, 10)]} now={NOW} />);
    expect(html).toContain("预付余额");
    expect(html).toContain("CNY 12.34");
    expect(html).toContain("5h");
    expect(html).toContain("70%");
    expect(html.match(/role="progressbar"/g)).toHaveLength(2); // only the window account's bars
  });
  it("says in the popover why a balance is unavailable or is the last one", () => {
    const never = balanceAccount("ds", "12.34", { balance: undefined, problem: "unreachable" });
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[never]} now={NOW} />)).toContain("暂时连不上 DeepSeek");
    const kept = balanceAccount("ds", "12.34", { problem: "unreachable" });
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[kept]} now={NOW} />)).toContain("上次的余额");
    const refused = balanceAccount("ds", "12.34", { balance: undefined, problem: "rejected" });
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[refused]} now={NOW} />)).toContain("Key");
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[refused]} now={NOW} />)).not.toContain("上次的余额");
    const refusedKept = balanceAccount("ds", "12.34", { problem: "rejected" });
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[refusedKept]} now={NOW} />)).toContain("上次的余额");
  });
});

describe("the popover", () => {
  it("lists every window with percent, countdown, sample age and the pace", () => {
    // 5h window, 2h elapsed = 40% expected: 70% is over; 7d window, 5 days elapsed (~71%): 10% is under
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[account("a", 70, 10)]} now={NOW} />);
    expect(html).toContain("12秒钟前");
    expect(html).toContain("5h");
    expect(html).toContain("7d");
    expect(html).toContain("70%");
    expect(html).toContain("13:00 重置");
    expect(html).toContain("2 天 3 小时后重置");
    expect(html).toContain("用得偏快");
    expect(html).toContain("用得偏慢");
    expect(html.match(/data-pace-tick/g)).toHaveLength(2);
  });
  it("draws no pace hint in the first 5% of a window, nor a tick", () => {
    const a = account("a", 90, 90);
    a.windows[0].resets_at = iso(4.9 * H + 0.05 * H); // 5h window just started
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a]} now={NOW} />);
    expect(html.match(/data-pace-tick/g)).toHaveLength(1);
    expect(html.match(/用得偏快/g)).toHaveLength(1);
  });
  it("keeps an out-of-date account's numbers and reset but gives no pace, nor a tick (#12411)", () => {
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[account("a", 70, 10, { stale: true })]} now={NOW} />);
    expect(html).toContain("已过期");
    expect(html).toContain("70%");
    expect(html).toContain("2 天 3 小时后重置");
    expect(html).not.toContain("用得偏快");
    expect(html).not.toContain("用得偏慢");
    expect(html).not.toContain("data-pace-tick");
  });
  it("is a labelled dialog", () => {
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[account("a", 1, 1)]} now={NOW} />)).toContain('role="dialog" aria-label="订阅额度"');
  });
  it("groups accounts device-first, merges parenthesized host tags, and filters by device", async () => {
    const multiDeviceAccounts: UsageAccount[] = [
      account("devbox-claude", 78, 45, {
        provider: "claude",
        name: "Claude (devbox)",
        plan: "Max",
        machines: ["build-box"],
        sources: ["Claude (devbox)"],
      }),
      account("devbox-agy-1", 40, 20, {
        provider: "agy",
        name: "Claude and GPT",
        sources: ["agy (devbox)"],
      }),
      account("devbox-agy-2", 15, 10, {
        provider: "agy",
        name: "Gemini",
        sources: ["agy (devbox)"],
      }),
      {
        id: "mac-agy",
        provider: "agy",
        name: "Antigravity",
        sampled_at: iso(-8_000),
        machines: ["JVX94RC61Y"],
        local: true,
        windows: [
          { label: "5h", window_minutes: 300, used_percent: 32, resets_at: iso(2 * H), model: "Claude and GPT" },
          { label: "5h", window_minutes: 300, used_percent: 12, resets_at: iso(2 * H), model: "Gemini Models" },
        ],
      },
    ];
    const machines = [
      { id: "build-box", name: "build-box", online: true },
      { id: "JVX94RC61Y", name: "MacBook Pro", online: true },
    ];

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    try {
      await act(async () => root.render(<UsagePopover initialView="detailed" accounts={multiDeviceAccounts} machines={machines} now={NOW} />));
      expect(host.querySelectorAll("[data-usage-device]")).toHaveLength(2);
      const devboxCard = host.querySelector<HTMLElement>('[data-usage-device="build-box"]')!;
      const macCard = host.querySelector<HTMLElement>('[data-usage-device="JVX94RC61Y"]')!;
      expect(devboxCard.textContent).toContain("build-box");
      expect(devboxCard.textContent).toContain("devbox");
      expect(devboxCard.textContent).toContain("Claude and GPT");
      expect(devboxCard.textContent).toContain("Gemini");
      expect(devboxCard.querySelectorAll("[data-usage-provider]")).toHaveLength(2);
      expect(macCard.textContent).toContain("MacBook Pro");
      expect(macCard.textContent).toContain("JVX94RC61Y");
      expect(macCard.textContent).toContain("Gemini Models");

      // Filter to MacBook only, then back to All
      await act(async () => host.querySelector<HTMLButtonElement>('[data-usage-filter="JVX94RC61Y"]')!.click());
      expect(host.querySelectorAll("[data-usage-device]")).toHaveLength(1);
      expect(host.querySelector('[data-usage-device="JVX94RC61Y"]')).not.toBeNull();
      await act(async () => host.querySelector<HTMLButtonElement>('[data-usage-filter="all"]')!.click());
      expect(host.querySelectorAll("[data-usage-device]")).toHaveLength(2);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });
});

describe("where the numbers came from (#2595)", () => {
  const mixed = (): UsageAccount[] => [
    account("a", 20, 30, { name: "work-claude", plan: "Max", local: true, machines: ["MacBook"], sources: ["Relay"] }),
    account("b", 5, 10, { name: "team-seat", plan: "Plus", sources: ["Relay", "Team pool"] }),
    account("c", 40, 50, { name: "Codex Pro", plan: "pro", local: true }),
    account("d", 1, 2, { name: "team-seat-3", sources: ["Relay"], stale: true, problem: "unreachable" }),
  ];
  it("names the sources of each account in the popover, the computers first", () => {
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={mixed()} now={NOW} />);
    expect(html).toContain("MacBook · Relay");
    expect(html).toContain(">电脑<"); // an account an older hub only marks local
    expect(html).toContain("Relay · Team pool");
    expect(html.match(/data-usage-source/g)).toHaveLength(4); // every account has a source line (the plan or the sources)
  });
  it("writes the plan beside the name unless the name already says it", () => {
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={mixed()} now={NOW} />);
    expect(html).toContain(">Max<");
    expect(html).toContain(">Plus<");
    expect(html).not.toContain(">pro<"); // "Codex Pro" says it already
  });
  it("says when the gateway could not be read and these are its last numbers", () => {
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={mixed()} now={NOW} />);
    expect(html).toContain("网关暂时读不到，显示的是上次的数字");
    expect(html.match(/网关暂时读不到/g)).toHaveLength(1);
  });
  it("says why a gateway's numbers are old: a refused key is not a network problem (#1902)", () => {
    const one = (problem: string) => renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[account("r", 1, 2, { name: "seat", sources: ["Relay"], stale: true, problem })]} now={NOW} />);
    expect(one("rejected")).toContain("网关不认这把 Key，请到管理界面 → 用量来源更新");
    expect(one("rejected")).not.toContain("网关暂时读不到");
    expect(one("failed")).toContain("读网关出错，显示的是上次的数字");
    expect(one("error")).toContain("网关读这个账号失败");
    expect(one("something-newer")).not.toContain("text-orange"); // a reason this build doesn't know: no words, still faded
    expect(one("something-newer")).toContain("opacity-70");
  });
  it("labels a per-model window by its model, and keeps it apart from the plan's own", () => {
    const a = account("m", 10, 20, { name: "claude-seat", sources: ["Relay"] });
    a.windows.push({ label: "7d", window_minutes: 10080, used_percent: 100, resets_at: iso(2 * 24 * H + 3 * H), model: "Fable" });
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a]} now={NOW} />);
    expect(html).toContain("data-usage-model");
    expect(html).toContain(">Fable<");
    expect(html).toContain("claude-seat 7d（Fable）：100%已用");
    expect(html.match(/role="progressbar"/g)).toHaveLength(3);
  });
  it("puts the sources in the tooltip of a sidebar bar", () => {
    const html = renderToStaticMarkup(<UsageBars accounts={mixed().slice(0, 1)} now={NOW} />);
    expect(html).toContain("来源：MacBook · Relay");
  });
  it.each([
    ["en", "No quota data connected"],
    ["zh-Hans", "未接额度数据"],
  ])("keeps the launcher row and names its missing quota data in %s", async (lang, label) => {
    await initI18n(lang);
    try {
      const html = renderToStaticMarkup(<UsageBars accounts={[]} unconnected={[{ id: "claude", title: "Claude Code", agent: "claude" }]} now={NOW} />);
      expect(html).toContain("Claude Code");
      expect(html).toContain(label);
    } finally {
      await initI18n("zh-Hans");
    }
  });
  it("shows a wrapper launcher's Claude windows, says which launcher they came from, and drops its missing-data row", () => {
    const wrapped = account("w", 64, 33, { provider: "claude", name: "Claude", local: true, machines: ["MacBook"], launchers: ["claude-work"] });
    const launchers = [{ name: "claude-work", agent: "claude", base_url: "http://127.0.0.1:9" }];
    expect(unconnectedUsageProviders(launchers, [])).toEqual([{ id: "claude-work", title: "claude-work", agent: "claude" }]);
    const unconnected = unconnectedUsageProviders(launchers, [wrapped]);
    expect(unconnected).toEqual([]); // the launcher's own name, even behind a relay address the provider match skips
    const strip = renderToStaticMarkup(<UsageBars accounts={[wrapped]} unconnected={unconnected} now={NOW} />);
    expect(strip).toContain("64%");
    expect(strip).toContain("来源：MacBook · claude-work");
    expect(strip).not.toContain("未接额度数据");
    const popover = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[wrapped]} now={NOW} />);
    expect(popover).toContain(">claude-work<"); // the computer is the card's heading already
    expect(popover).toContain("64%");
    expect(popover).toContain("33%");
  });
  it.each([
    ["en", "62.5% left", "Shared"],
    ["zh-Hans", "剩余 62.5%", "共享额度"],
  ])("shows a shared model allowance on both computers with a single pinned identity in %s", async (lang, remaining, shared) => {
    await initI18n(lang);
    try {
      const a = account("shared", 10, 20, { provider: "claude", name: "Claude", machines: ["Laptop", "Desktop"], launchers: ["wrapped"] });
      a.windows.push({ label: "7d", window_minutes: 10080, used_percent: 37.5, model: "Opus 5.5" });
      const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a]} now={NOW} />);
      expect(html).toContain('data-usage-device="Laptop"');
      expect(html).toContain('data-usage-device="Desktop"');
      expect(html.split(remaining)).toHaveLength(3);
      expect(html.split(shared + " · ")).toHaveLength(3);
      expect(html.match(/data-usage-pin="shared"/g)).toHaveLength(2);
      expect(html.match(/>Opus 5.5</g)).toHaveLength(2);
      expect(html).toContain("wrapped");
      expect(renderToStaticMarkup(<UsageBars accounts={[a]} now={NOW} />).match(/data-usage-summary/g)).toHaveLength(1);
    } finally {
      await initI18n("zh-Hans");
    }
  });
  it("keeps an unreported wrapper visible when only the other launcher has a reading", () => {
    const live = [account("a", 20, 30, { provider: "claude", name: "Claude", launchers: ["claude"] })];
    expect(unconnectedUsageProviders([{ name: "wrapped", agent: "claude" }], live)).toEqual([{ id: "wrapped", title: "wrapped", agent: "claude" }]);
  });
  it("shows agy quota windows instead of its missing-data row", () => {
    const live = [account("agy", 25, 75, { provider: "agy", name: "Antigravity", local: true })];
    const unconnected = unconnectedUsageProviders([{ name: "agy", agent: "agy" }], live);
    expect(unconnected).toEqual([]);
    const strip = renderToStaticMarkup(<UsageBars accounts={live} unconnected={unconnected} now={NOW} />);
    expect(strip).toContain("Antigravity");
    expect(strip).toContain("75%");
    expect(strip).not.toContain("未接额度数据");
  });
  it("says in plain words whether a provider is not read yet or can only be read through its relay (#12411)", () => {
    const html = renderToStaticMarkup(
      <UsagePopover
        accounts={[]}
        unconnected={[
          { id: "claude", title: "Claude Code", agent: "claude" },
          { id: "agy", title: "Antigravity", agent: "agy" },
          { id: "deepseek", title: "DeepSeek", agent: "claude" },
        ]}
        now={NOW}
      />,
    );
    expect(html).toContain("还没读到 Claude Code 的额度");
    expect(html).toContain("还没读到 Antigravity 的额度");
    // a launcher run through Claude Code against another provider is not Claude's subscription
    expect(html.match(/还没读到 Claude Code/g)).toHaveLength(1);
    expect(html).toContain("不能直接读这家供应商的额度");
    expect(html).not.toMatch(/statusLine|网关/);
  });
  it("leaves out a provider the owner hid from the bars, as a row too (#13179)", () => {
    const launchers = [{ name: "claude" }, { name: "codex", agent: "codex" }, { name: "agy", agent: "agy" }, { name: "deepseek", display_name: "DeepSeek", agent: "claude", base_url: "https://relay.example.com" }];
    // nothing hidden: the rows are what they were
    expect(unconnectedUsageProviders(launchers, [], []).map((p) => p.id)).toEqual(["claude", "codex", "agy", "deepseek"]);
    // Claude hidden: no "Claude Code" row, but a launcher that runs through Claude Code against another service stays
    expect(unconnectedUsageProviders(launchers, [], ["claude"]).map((p) => p.id)).toEqual(["codex", "agy", "deepseek"]);
    // Codex hidden but not Claude: only Claude's row (and the others) remain
    expect(unconnectedUsageProviders(launchers, [], ["codex"]).map((p) => p.id)).toEqual(["claude", "agy", "deepseek"]);
    // hidden by the launcher's own name, and "antigravity" is agy
    expect(unconnectedUsageProviders(launchers, [], ["deepseek", "agy"]).map((p) => p.id)).toEqual(["claude", "codex"]);
    expect(unconnectedUsageProviders([{ name: "ag", agent: "antigravity" }], [], ["agy"])).toEqual([]);
  });
  it("lists active providers without usage data and hands setup off to the assistant on click", () => {
    const live = [account("c", 40, 75, { provider: "codex", name: "Codex Pro", local: true })];
    const unconnected = unconnectedUsageProviders(
      [
        { name: "claude" },
        { name: "codex", agent: "codex" },
        { name: "agy", agent: "agy" },
      ],
      live,
    );
    expect(unconnected).toEqual([
      { id: "claude", title: "Claude Code", agent: "claude" },
      { id: "agy", title: "Antigravity", agent: "agy" },
    ]);

    const strip = renderToStaticMarkup(<UsageBars accounts={live} unconnected={unconnected} now={NOW} />);
    expect(strip).toContain("Codex Pro");
    expect(strip).toContain("Claude Code");
    expect(strip).toContain("Antigravity");
    expect(strip).toContain("未接额度数据");

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    // the box on screen is the main conversation's: the words go there, under what it holds
    const box = conversationKey("hub", "main");
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "main", conversations: [] } });
    storeDraft(box, "Half a question");
    const events: DraftEvent[] = [];
    const off = onDraftEvent(box, (e) => events.push(e));
    let closed = false;
    try {
      act(() => root.render(<UsagePopover initialView="detailed" accounts={live} unconnected={unconnected} now={NOW} onClose={() => { closed = true; }} />));
      expect(host.textContent).toContain("让助手接入");
      act(() => host.querySelector<HTMLButtonElement>("[data-usage-connect=claude]")!.click());
      expect(closed).toBe(true);
      expect(events).toHaveLength(1);
      expect(events[0]).toMatchObject({ type: "append" });
      expect(location.pathname).toBe("/");
      expect((events[0] as { text: string }).text).toContain("Claude Code");
    } finally {
      off();
      act(() => root.unmount());
      host.remove();
      storeDraft(box, "");
      reset();
    }
  });
});

describe("user-selected pinned usage accounts (#12418)", () => {
  afterEach(() => {
    resetPinnedUsageAccounts();
    localStorage.removeItem(PINNED_USAGE_ACCOUNTS_KEY);
  });

  const sampleAccounts = (): UsageAccount[] => [
    account("codex", 85, 30, { provider: "codex", name: "Codex Pro" }),
    account("claude", 60, 40, { provider: "claude", name: "Claude Max" }),
    account("agy", 15, 20, { provider: "agy", name: "Antigravity" }),
    balanceAccount("ds", "12.34"),
  ];
  const sampleUnconnected = [{ id: "kimi", title: "Kimi", agent: "claude" }];

  it("pins and unpins accounts from the popover, persists to localStorage, and resets to automatic", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    try {
      await act(async () => root.render(<UsageBars accounts={sampleAccounts()} unconnected={sampleUnconnected} now={NOW} />));
      const stripBtn = () => host.querySelector<HTMLButtonElement>("[data-usage-bars] > button")!;

      // Default (4 SSR slots): all 3 distinct window providers + DeepSeek balance, with Kimi in +1 overflow
      expect(stripBtn().textContent).toContain("Codex Pro");
      expect(stripBtn().textContent).toContain("Claude Max");
      expect(stripBtn().textContent).toContain("Antigravity");
      expect(stripBtn().textContent).toContain("CNY 12.34");
      expect(stripBtn().textContent).toContain("+1");

      // Open popover: all 4 accounts listed, none pinned, no reset bar
      await act(async () => stripBtn().click());
      // the pins are in the detailed view; the popover opens compact
      await vi.waitFor(() => expect(host.querySelector("[role=dialog]")).not.toBeNull());
      await act(async () => Array.from(host.querySelectorAll<HTMLButtonElement>("[role=dialog] button")).find((button) => button.textContent === "详细")!.click());
      await vi.waitFor(() => expect(host.querySelector("[data-usage-pin=agy]")).not.toBeNull());
      expect(host.querySelector("[data-usage-reset-pins]")).toBeNull();
      expect(host.querySelectorAll("[data-usage-pin]")).toHaveLength(4);
      expect(host.querySelector("[data-usage-pin=agy]")?.getAttribute("aria-pressed")).toBe("false");

      // Pin Antigravity only: collapsed strip shows Antigravity + unconnected row; popover still lists all 4 live + 1 unconnected
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-pin=agy]")!.click());
      expect(localStorage.getItem(PINNED_USAGE_ACCOUNTS_KEY)).toBe('["agy"]');
      expect(host.querySelector("[data-usage-pin=agy]")?.getAttribute("aria-pressed")).toBe("true");
      expect(host.querySelector("[data-usage-reset-pins]")).not.toBeNull();
      expect(stripBtn().textContent).toContain("Antigravity");
      expect(stripBtn().textContent).not.toContain("Codex Pro");
      expect(stripBtn().textContent).not.toContain("Claude Max");
      expect(stripBtn().textContent).toContain("Kimi");
      expect(host.querySelectorAll("[data-usage-pin]")).toHaveLength(4);
      expect(host.querySelectorAll("[data-usage-connect]")).toHaveLength(1);

      // Also pin Codex Pro and DeepSeek balance
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-pin=codex]")!.click());
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-pin=ds]")!.click());
      expect(localStorage.getItem(PINNED_USAGE_ACCOUNTS_KEY)).toBe('["agy","codex","ds"]');
      expect(stripBtn().textContent).toContain("Antigravity");
      expect(stripBtn().textContent).toContain("Codex Pro");
      expect(stripBtn().textContent).toContain("CNY 12.34");
      expect(stripBtn().textContent).not.toContain("Claude Max");

      // Unpin Antigravity
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-pin=agy]")!.click());
      expect(localStorage.getItem(PINNED_USAGE_ACCOUNTS_KEY)).toBe('["codex","ds"]');
      expect(stripBtn().textContent).not.toContain("Antigravity");
      expect(stripBtn().textContent).toContain("Codex Pro");
      expect(stripBtn().textContent).toContain("CNY 12.34");

      // Reset to automatic
      await act(async () => host.querySelector<HTMLButtonElement>("[data-usage-reset-pins]")!.click());
      expect(localStorage.getItem(PINNED_USAGE_ACCOUNTS_KEY)).toBeNull();
      expect(host.querySelector("[data-usage-reset-pins]")).toBeNull();
      expect(stripBtn().textContent).toContain("Codex Pro");
      expect(stripBtn().textContent).toContain("Claude Max");
      expect(stripBtn().textContent).toContain("Antigravity");
      expect(stripBtn().textContent).toContain("CNY 12.34");
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  it("tolerates corrupt localStorage and syncs pinned accounts across tabs via storage events", async () => {
    localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, "{bad-json");
    const corruptHtml = renderToStaticMarkup(<UsageBars accounts={sampleAccounts()} now={NOW} />);
    expect(corruptHtml).toContain("Codex Pro");
    expect(corruptHtml).toContain("Claude Max");
    expect(corruptHtml).toContain("Antigravity");

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    try {
      localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, '["agy"]');
      await act(async () => root.render(<UsageBars accounts={sampleAccounts()} now={NOW} />));
      const stripBtn = () => host.querySelector<HTMLButtonElement>("[data-usage-bars] > button")!;
      expect(stripBtn().textContent).toContain("Antigravity");
      expect(stripBtn().textContent).not.toContain("Codex Pro");

      // Simulate another tab changing the pinned selection
      await act(async () => {
        localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, '["claude"]');
        window.dispatchEvent(new StorageEvent("storage", { key: PINNED_USAGE_ACCOUNTS_KEY, newValue: '["claude"]' }));
      });
      expect(stripBtn().textContent).toContain("Claude Max");
      expect(stripBtn().textContent).not.toContain("Antigravity");
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  it("falls back to automatic ranking when all pinned accounts are offline or expired, and lets the user reset", () => {
    localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, '["offline-agy"]');
    const strip = renderToStaticMarkup(<UsageBars accounts={sampleAccounts()} now={NOW} />);
    expect(strip).toContain("Codex Pro");
    expect(strip).toContain("Claude Max");
    expect(strip).toContain("Antigravity");
    expect(strip).toContain("CNY 12.34");

    const popover = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={sampleAccounts()} now={NOW} />);
    expect(popover).toContain("固定账号暂不可用");
    expect(popover).toContain("恢复默认");
  });

  it.each([
    ["en", "Pin Antigravity to sidebar", "Unpin Antigravity from sidebar", "Reset to automatic"],
    ["zh-Hans", "将 Antigravity 固定到侧栏", "取消将 Antigravity 固定到侧栏", "恢复默认"],
  ])("localizes pin controls and reset action in %s", async (lang, pinLabel, unpinLabel, resetLabelText) => {
    await initI18n(lang);
    try {
      const live = [account("agy", 20, 30, { provider: "agy", name: "Antigravity" })];
      const unpinned = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={live} now={NOW} />);
      expect(unpinned).toContain(`aria-label="${pinLabel}"`);
      expect(unpinned).not.toContain(resetLabelText);

      localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, '["agy"]');
      const pinned = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={live} now={NOW} />);
      expect(pinned).toContain(`aria-label="${unpinLabel}"`);
      expect(pinned).toContain(resetLabelText);
    } finally {
      localStorage.removeItem(PINNED_USAGE_ACCOUNTS_KEY);
      await initI18n("zh-Hans");
    }
  });
});

describe("provider cards with a reset timeline (#13173)", () => {
  it("draws one card per provider with every account, 5h before 7d, and a timeline under each account", () => {
    const claude = (id: string, name: string, h7: number): UsageAccount => ({
      ...account(id, 10, 20, { provider: "claude", name }),
      windows: [
        { label: "7d", window_minutes: 10080, used_percent: 20, resets_at: iso(h7 * H) },
        { label: "5h", window_minutes: 300, used_percent: 10, resets_at: iso(3 * H) },
      ],
    });
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[claude("1", "Later", 100), claude("2", "Sooner", 30), account("3", 1, 1)]} now={NOW} />);
    expect(html.match(/data-usage-provider="/g)).toHaveLength(2);
    expect(html).toContain("2 个账号");
    expect(html.indexOf("Sooner")).toBeLessThan(html.indexOf("Later"));
    expect(html.match(/data-usage-timeline/g)).toHaveLength(2); // one chart per card, not per account
    expect(html.match(/data-timeline-row="/g)).toHaveLength(3);
    const first = html.slice(html.indexOf("Sooner"));
    expect(first.indexOf(">5h<")).toBeLessThan(first.indexOf(">7d<"));
    expect(html).toContain("额度重置时间线");
    // the chart's rows follow the quota list's order
    const chart = html.slice(html.indexOf('data-timeline-row="2"'));
    expect(chart.indexOf('data-timeline-row="2"')).toBeLessThan(chart.indexOf('data-timeline-row="1"'));
  });
  it("draws no timeline for a card whose accounts have no reset time", () => {
    const a = account("a", 1, 1);
    a.windows.forEach((w) => delete w.resets_at);
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a]} now={NOW} />)).not.toContain("data-usage-timeline");
  });
  it("draws a protection line, flag and zone on a window that carries protect_percent, and nothing without it", () => {
    const a = account("a", 10, 20);
    a.windows[1].protect_percent = 95;
    const html = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a]} now={NOW} />);
    expect(html.match(/data-protect-line/g)).toHaveLength(1);
    expect(html).toContain("保护 95%");
    expect(html).toContain("data-protect-zone");
    expect(html).toContain("保护线在 95%");
    expect(renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[account("b", 10, 20)]} now={NOW} />)).not.toContain("data-protect");
  });
  it("renders usage bars and popover typography with named text tokens instead of hard-coded pixel classes (#13211)", () => {
    const a = account("a", 40, 65, {
      provider: "claude",
      name: "Work Claude",
      plan: "Max",
      sources: ["Relay"],
      problem: "unreachable",
    });
    a.windows[1].protect_percent = 90;
    a.windows.push({ label: "7d", window_minutes: 10080, used_percent: 50, resets_at: iso(30 * H), model: "Sonnet" });
    const stripHtml = renderToStaticMarkup(<UsageBars accounts={[a, balanceAccount("ds", "12.34")]} now={NOW} />);
    const popoverHtml = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[a, balanceAccount("ds", "12.34")]} now={NOW} />);
    const arbitraryPxFont = /text-\[(?:length:)?\d+(?:\.\d+)?px\]/;
    expect(stripHtml).not.toMatch(arbitraryPxFont);
    expect(popoverHtml).not.toMatch(arbitraryPxFont);
    expect(stripHtml).toContain("text-submeta");
    expect(popoverHtml).toContain("text-meta");
    expect(popoverHtml).toContain("text-label");
    expect(popoverHtml).toContain("text-submeta");
  });

  it("switches the mode by keyboard, folds the reset timeline, and names its controls in tooltips", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    try {
      await act(async () => root.render(<UsagePopover initialView="detailed" accounts={[account("a", 40, 65, { provider: "codex" })]} now={NOW} />));
      const dialog = host.querySelector<HTMLElement>("[role=dialog]")!;

      const modeSwitch = dialog.querySelector<HTMLElement>('header [role="radiogroup"]')!;
      expect(modeSwitch).not.toBeNull();
      const detailedRadio = Array.from(modeSwitch.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find((b) => b.textContent === "详细")!;
      const compactRadio = Array.from(modeSwitch.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find((b) => b.textContent === "紧凑")!;
      expect(detailedRadio.getAttribute("aria-checked")).toBe("true");
      expect(compactRadio.getAttribute("aria-checked")).toBe("false");

      // the reset timeline is in the page, out of reach, until it is opened
      const timeline = dialog.querySelector<HTMLElement>("[data-usage-timeline]")!;
      const trigger = timeline.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
      const panel = host.ownerDocument.getElementById(trigger.getAttribute("aria-controls")!)!;
      expect(trigger.getAttribute("aria-expanded")).toBe("false");
      expect(panel.querySelector("[inert]")).not.toBeNull();
      await act(async () => trigger.click());
      expect(trigger.getAttribute("aria-expanded")).toBe("true");
      expect(panel.querySelector("[inert]")).toBeNull();

      // Shared tooltip backs refresh + pin controls without breaking aria-label (portaled to document.body)
      expect(document.querySelectorAll('[role="tooltip"]').length).toBeGreaterThanOrEqual(1);
      expect(dialog.querySelector('[data-usage-pin="a"]')?.getAttribute("aria-label")).toContain("固定到侧栏");

      // Keyboard ArrowRight switches mode and moves the focus
      detailedRadio.focus();
      await act(async () => {
        detailedRadio.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
      });
      expect(compactRadio.getAttribute("aria-checked")).toBe("true");
      expect(dialog.querySelector("[data-usage-provider]")).toBeNull();
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  it("renders Antigravity model-group windows including untouched 0% buckets without a reset clock", () => {
    const agyAccount: UsageAccount = {
      id: "agy-local",
      provider: "agy",
      name: "Antigravity",
      sampled_at: iso(-30_000),
      local: true,
      machines: ["Workstation"],
      windows: [
        { label: "5h", window_minutes: 300, used_percent: 5, resets_at: iso(4 * H), model: "Gemini Models" },
        { label: "5h", window_minutes: 300, used_percent: 0, model: "Claude and GPT models" },
        { label: "7d", window_minutes: 10080, used_percent: 7, resets_at: iso(6 * 24 * H), model: "Gemini Models" },
        { label: "7d", window_minutes: 10080, used_percent: 10, resets_at: iso(25 * H), model: "Claude and GPT models" },
      ],
    };
    const strip = renderToStaticMarkup(<UsageBars accounts={[agyAccount]} now={NOW} />);
    expect(strip).toContain("Antigravity");
    expect(strip).toContain("10%");
    const popover = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[agyAccount]} now={NOW} />);
    expect(popover).toContain("Antigravity");
    expect(popover).toContain("Gemini Models");
    expect(popover).toContain("Claude and GPT models");
    expect(popover).toContain("0%");
    expect(popover).toContain("10%");
  });

  it("renders gateway quota groups, notes, notice-only accounts, Kimi balances, and filters hidden launchers", () => {
    const gatewayAcct: UsageAccount = {
      id: "gw-1",
      provider: "team-relay",
      name: "Team Relay",
      plan: "dev-key",
      headline: "Backup Pool: cooling down",
      sampled_at: iso(-20_000),
      sources: ["Team Relay"],
      launchers: ["work-claude"],
      windows: [
        { label: "30d", window_minutes: 43200, used_percent: 62, title: "Monthly budget", note: "$49.60 / $80.00", resets_at: iso(10 * 24 * H) },
        { label: "5h", window_minutes: 300, used_percent: 35, group: "Anthropic Pool", note: "3 seats active", resets_at: iso(3 * H) },
      ],
    };
    const noticeAcct: UsageAccount = {
      id: "gw-2",
      provider: "corp-gw",
      name: "Corp Gateway",
      notice: "Unlimited key",
      sampled_at: iso(-15_000),
      sources: ["Corp Gateway"],
      launchers: ["corp-gw"],
      windows: [],
    };
    const kimiUnreachable: UsageAccount = {
      id: "kimi-1",
      provider: "kimi",
      name: "Kimi",
      sampled_at: iso(-10_000),
      windows: [],
      balance_account: true,
      problem: "unreachable",
      launchers: ["kimi"],
    };

    const strip = renderToStaticMarkup(<UsageBars accounts={[gatewayAcct, noticeAcct, kimiUnreachable]} now={NOW} />);
    expect(strip).toContain("Team Relay");
    expect(strip).toContain("62%");
    expect(strip).toContain("Corp Gateway");
    expect(strip).toContain("Unlimited key");
    expect(strip).toContain("Kimi");

    const popover = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[gatewayAcct, noticeAcct, kimiUnreachable]} now={NOW} />);
    expect(popover).toContain("Backup Pool: cooling down");
    expect(popover).toContain("Monthly budget");
    expect(popover).toContain("$49.60 / $80.00");
    expect(popover).toContain("Anthropic Pool");
    expect(popover).toContain("3 seats active");
    expect(popover).toContain("Unlimited key");
    expect(popover).toContain("暂时连不上 Kimi");
    // Custom gateway providers show human display names instead of raw slugs like "Team-relay" / "Corp-gw",
    // without repeating the heading name as a visible source label
    expect(popover).not.toContain(">Team-relay<");
    expect(popover).not.toContain(">Corp-gw<");
    expect(popover).toContain(">Team Relay<");
    expect(popover).toContain(">Corp Gateway<");
    expect(popover).toMatch(/data-usage-provider="corp-gw"[\s\S]*?data-usage-source="true" class="[^"]*sr-only/);

    const unconnected = unconnectedUsageProviders(
      [
        { name: "work-claude", agent: "claude", base_url: "https://relay.example.com" },
        { name: "hidden-gw", agent: "claude", base_url: "https://hidden.example.com", hidden: true },
        { name: "unwired-gw", display_name: "Unwired", agent: "claude", base_url: "https://unwired.example.com" },
      ],
      [gatewayAcct],
    );
    expect(unconnected).toEqual([{ id: "unwired-gw", title: "Unwired", agent: "claude" }]);
  });

  it("pairs compact reset countdown with the displayed fullest window, disambiguates grouped meter aria-labels, and points launcher rejections to Settings", () => {
    const relay: UsageAccount = {
      id: "gw-pair",
      provider: "team-relay",
      name: "Team Relay",
      sampled_at: iso(-20_000),
      sources: ["Team Relay"],
      launchers: ["work-claude"],
      windows: [
        { label: "5h", window_minutes: 300, used_percent: 35, group: "Anthropic Pool", resets_at: iso(3 * H) },
        { label: "5h", window_minutes: 300, used_percent: 20, group: "Backup Pool", resets_at: iso(4 * H) },
        { label: "30d", window_minutes: 43200, used_percent: 62, title: "Monthly budget", resets_at: iso(12 * 24 * H) },
        { label: "", window_minutes: 0, used_percent: 15 },
      ],
    };
    const rejectedLauncher: UsageAccount = {
      id: "gw-rejected",
      provider: "work-gw",
      name: "Work Gateway",
      sampled_at: iso(-10_000),
      windows: [],
      launchers: ["work-gw"],
      problem: "rejected",
      stale: true,
    };

    // Compact row shows 62% paired with the 30d window's 12d reset (NOT the 5h window's 13:00 reset)
    const compact = renderToStaticMarkup(<UsagePopover initialView="compact" accounts={[relay, rejectedLauncher]} now={NOW} />);
    expect(compact).toContain("62%");
    expect(compact).toContain("12 天后重置");
    expect(compact).not.toContain("13:00 重置");
    expect(compact).toContain("设置 → 模型供应商");
    expect(compact).not.toContain("管理界面 → 用量来源");
    expect(compact).not.toContain("上次的数字");

    // Detailed view disambiguates two 5h meters by pool name in aria-label and falls back empty window labels to localized Usage
    const detailed = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[relay, rejectedLauncher]} now={NOW} />);
    expect(detailed).toContain("Team Relay · Anthropic Pool 5h 已用 35%");
    expect(detailed).toContain("Team Relay · Backup Pool 5h 已用 20%");
    expect(detailed).toContain(">用量<");
    expect(detailed).toContain("设置 → 模型供应商");

    // A gateway configured via Admin usage.sources that also merged a local launcher reading still points to Admin → Usage sources
    const rejectedAdminSource: UsageAccount = {
      id: "gw-admin-rejected",
      provider: "admin-gw",
      name: "Admin Gateway",
      sampled_at: iso(-10_000),
      windows: [],
      sources: ["Admin Gateway"],
      launchers: ["admin-gw"],
      problem: "rejected",
      stale: true,
    };
    const adminRejectedHtml = renderToStaticMarkup(<UsagePopover initialView="detailed" accounts={[rejectedAdminSource]} now={NOW} />);
    expect(adminRejectedHtml).toContain("管理界面 → 用量来源");
    expect(adminRejectedHtml).not.toContain("设置 → 模型供应商");

    // Zero-reading failed gateway strip summary does not append "Data is out of date"
    const stripFailed = renderToStaticMarkup(<UsageBars accounts={[rejectedLauncher]} now={NOW} />);
    expect(stripFailed).not.toContain("数据已过期");
  });
});
