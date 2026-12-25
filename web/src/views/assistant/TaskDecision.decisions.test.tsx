// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetManagerChoice } from "../../lib/manager-choice";
import type { ExternalDecision } from "../../lib/types";

const lib = vi.hoisted(() => ({ api: vi.fn(), openTask: vi.fn() }));
vi.mock("../../lib/api", async (importActual) => ({ ...(await importActual<typeof import("../../lib/api")>()), api: lib.api }));
vi.mock("../../lib/handoff", async (importActual) => ({ ...(await importActual<typeof import("../../lib/handoff")>()), openTask: lib.openTask }));
vi.mock("../../lib/store", async (importActual) => {
  const actual = await importActual<typeof import("../../lib/store")>();
  const state = { ...actual.getState(), todos: [{ id: "todo_1", title: "上线支付回调" }] };
  return { ...actual, useStore: (pick: (s: typeof state) => unknown) => pick(state) };
});
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { DecisionCard } from "./TaskDecision";
import { resetDecisionDrafts } from "./use-decision-answers";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function decision(id: string, over: Partial<ExternalDecision> = {}): ExternalDecision {
  return {
    id, source: "release-radar", dedupe_key: id, state_hash: "h-" + id, state: "pending", resume_policy: "auto", created_at: "", updated_at: "",
    card: {
      source_label: "发布单", risk_level: "medium", title: "prod 发布 " + id, summary: "v2.1，无表结构变更",
      facts: [{ k: "申请人", v: "alice" }, { k: "环境", v: "prod" }], deep_link: "https://example.com/releases/1", recommend: "approve",
      actions: [
        { id: "approve", label: "同意执行", style: "primary", on_pick: "relay_main", confirm: true },
        { id: "later", label: "稍后", style: "quiet", on_pick: "snooze", snooze_seconds: 7200 },
        { id: "ignore", label: "忽略", style: "quiet", on_pick: "dismiss" },
      ],
    },
    ...over,
  };
}

function askDecision(id: string, title = "先灰度还是全量发布？", over: Partial<ExternalDecision> = {}): ExternalDecision {
  return decision(id, {
    source: "persona.internal",
    card: {
      title,
      summary: "灰度覆盖 5% 流量",
      recommend: "o1",
      actions: [
        { id: "o1", label: "先灰度", style: "primary", on_pick: "answer" },
        { id: "o2", label: "直接全量", style: "secondary", on_pick: "answer" },
      ],
    },
    ...over,
  });
}

let host: HTMLDivElement;
let root: Root;
let changes = 0;
const onChange = () => { changes++; };

beforeEach(() => {
  sessionStorage.clear();
  resetDecisionDrafts();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  changes = 0;
  window.addEventListener("persona:decisions", onChange);
  lib.api.mockResolvedValue({});
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  window.removeEventListener("persona:decisions", onChange);
  resetManagerChoice();
  resetDecisionDrafts();
  sessionStorage.clear();
  vi.clearAllMocks();
});

const click = async (el: Element | null | undefined) => act(async () => (el as HTMLElement).click());
const setTextarea = async (el: HTMLTextAreaElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
};
const pressKey = async (el: Element | null | undefined, key: string, init: KeyboardEventInit = {}) => {
  await act(async () => {
    (el as HTMLElement).dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init }));
  });
};

const submit = () => host.querySelector<HTMLButtonElement>('[data-testid="decision-submit"]')!;
const option = (action: string) => host.querySelector<HTMLButtonElement>(`[data-testid="decision-${action}"]`)!;
const draw = (d: ExternalDecision) => act(async () => root.render(<DecisionCard decision={d} />));
const sent = () => lib.api.mock.calls.map(([path, init]) => [path, init.json]);

describe("a decision that waits for the owner", () => {
  it.each(["current", "stored"] as const)("wraps full %s answer labels beside the recommendation and submits the original action", async (version) => {
    const d = askDecision("long");
    const labels = [
      "先让所有项目继承默认设置，确认测试结果后再逐个调整，并在下一次运行前重新检查所有待处理项目的设置，最后保存完整的验证记录。",
      "保留 automatic 和 disabled 两种模式，先验证 " + "unbroken".repeat(10) + " 的行为，再决定是否启用。",
    ];
    const stored = version === "stored";
    d.card.actions = d.card.actions.map((a, i) => ({ ...a, label: stored ? labels[i].slice(0, 23) + "…" : labels[i] }));
    if (stored) d.card.facts = [{ k: "2", v: labels[1] }, { k: "1", v: labels[0] }];
    await draw(d);
    expect(host.querySelector("dl")).toBeNull();
    const options = [...host.querySelectorAll<HTMLElement>("[data-decision-option-label]")];
    expect(options.map((el) => el.textContent)).toEqual(labels);
    for (const option of options) {
      expect(option.classList).toContain("whitespace-normal");
      expect(option.classList).toContain("[overflow-wrap:anywhere]");
      expect(option.closest(".truncate")).toBeNull();
    }
    expect(options[0].closest("button")?.querySelector("[data-key-hint]")?.textContent).toBe("1");
    expect(options[0].nextElementSibling?.textContent).toBe("推荐");
    await click(options[1]);
    expect(options[1].closest("button")?.getAttribute("aria-pressed")).toBe("true");
    await click(submit());
    expect(sent()).toEqual([["/decisions/long/resolve", { action_id: "o2", expected_state_hash: d.state_hash }]]);
  });

  it("keeps unrelated facts and reviews the full stored answer without mutating the card", async () => {
    const d = askDecision("stored");
    const label = "保留现有设置并继续验证所有平台上的不同使用场景，确认通过再切换";
    const clipped = label.slice(0, 23) + "…";
    d.card.actions[0].label = clipped;
    d.card.actions[1].label = "其他…";
    d.card.facts = [{ k: "1", v: label }, { k: "2", v: "不同的说明" }, { k: "影响范围", v: "单个项目" }];
    await draw(d);
    expect(host.querySelector("dl")?.textContent).toBe("2不同的说明影响范围单个项目");
    expect(host.querySelector('[data-testid="decision-action-o2"]')?.textContent).toContain("其他…");
    await click(host.querySelector('[data-testid="decision-action-o1"]'));
    expect(host.querySelector('[aria-pressed="true"] [data-decision-option-label]')?.textContent).toBe(label);
    expect(d.card.actions[0].label).toBe(clipped);
    expect(d.card.facts).toHaveLength(3);
  });

  // whatever the answer does (a plain answer, one that acts at once, a permission), the card works the same way
  it.each<[string, ExternalDecision, string, string]>([
    ["a plain question", askDecision("odc_plain"), "o1", "发送"],
    ["an answer that needs a confirmation", decision("odc_confirm", { todo_id: "todo_1" }), "approve", "确认并发送"],
    ["a permission", decision("odc_perm", { source: "security-gate", card: { category: "permission", title: "允许执行高危命令？", actions: [
      { id: "allow", label: "允许一次", style: "primary", on_pick: "relay_main", confirm: true },
      { id: "deny", label: "拒绝", style: "danger", on_pick: "relay_main" },
    ] } }), "allow", "确认并发送"],
    ["a pairing", decision("odc_pair", { source: "a2a.pairing", card: { category: "a2a_pairing", title: "是否允许外部对端配对？", actions: [
      { id: "approve", label: "批准配对", style: "primary", on_pick: "relay_main" },
    ] } }), "approve", "发送"],
  ])("%s: a choice only sets the answer, and the card's one main button sends it", async (_, d, pick, word) => {
    await draw(d);
    expect(host.querySelectorAll("[data-card-frame-actions]")).toHaveLength(1);
    expect(submit().textContent).toBe(word);
    expect(submit().disabled).toBe(true);
    await click(option(`action-${pick}`));
    expect(option(`action-${pick}`).getAttribute("aria-pressed")).toBe("true");
    expect(submit().disabled).toBe(false);
    // pressed again it is taken back
    await click(option(`action-${pick}`));
    expect(submit().disabled).toBe(true);
    await click(option(`action-${pick}`));
    expect(lib.api).not.toHaveBeenCalled();
    await click(submit());
    expect(sent()).toEqual([[`/decisions/${d.id}/resolve`, { action_id: pick, expected_state_hash: d.state_hash }]]);
    expect(changes).toBe(1);
    expect(host.querySelector(`[data-decision-settled="${d.id}"]`)?.textContent).toContain(`你选了「${d.card.actions[0].label}」`);
  });

  it("shows its facts and link, and marks only a high risk", async () => {
    const d = decision("odc_1");
    await draw(d);
    expect(host.textContent).not.toContain("中风险");
    expect(host.textContent).toContain("推荐");
    expect(host.querySelector("dl")?.textContent).toContain("申请人alice");
    expect(host.querySelector('a[href="https://example.com/releases/1"]')?.getAttribute("target")).toBe("_blank");
    await draw({ ...d, card: { ...d.card, risk_level: "high" } });
    expect(host.textContent).toContain("高风险");
  });

  it("takes an answer in words, and sends only one that says something", async () => {
    await draw(askDecision("first"));
    await click(option("custom-option"));
    const input = host.querySelector("textarea")!;
    expect(document.activeElement).toBe(input);
    await setTextarea(input, "  ");
    expect(submit().disabled).toBe(true);
    await setTextarea(input, "  Use plan B  ");
    await pressKey(input, "Enter");
    expect(lib.api).not.toHaveBeenCalled();
    await click(submit());
    expect(sent()).toEqual([["/decisions/first/resolve", { action_id: "__custom__", custom_text: "Use plan B", expected_state_hash: "h-first" }]]);
  });

  it("keeps what was picked while another question is open in its place", async () => {
    const a = askDecision("draft-a"), b = askDecision("draft-b");
    await draw(a);
    await click(option("action-o2"));
    await act(async () => root.render(null));
    await act(async () => root.render(<DecisionCard key="b" decision={b} />));
    expect(option("action-o2").getAttribute("aria-pressed")).toBe("false");
    await click(option("custom-option"));
    await setTextarea(host.querySelector("textarea")!, "先发灰度");
    await act(async () => root.render(<DecisionCard key="a" decision={a} />));
    expect(option("action-o2").getAttribute("aria-pressed")).toBe("true");
    await click(submit());
    await act(async () => root.render(<DecisionCard key="b2" decision={b} />));
    expect(host.querySelector("textarea")?.value).toBe("先发灰度");
    // sent, its draft is gone
    await act(async () => root.render(<DecisionCard key="a2" decision={a} />));
    expect(option("action-o2").getAttribute("aria-pressed")).toBe("false");
  });

  it("picks by number and sends by ⌘/Ctrl+Enter, but leaves the keys of a field and of an input method to them", async () => {
    await draw(askDecision("a"));
    await pressKey(option("action-o1"), "2");
    expect(option("action-o2").getAttribute("aria-pressed")).toBe("true");
    await pressKey(option("action-o1"), "3");
    const input = host.querySelector("textarea")!;
    await setTextarea(input, "Answer");
    await pressKey(input, "1");
    await pressKey(input, "Enter", { ctrlKey: true, isComposing: true });
    expect(lib.api).not.toHaveBeenCalled();
    expect(option("custom-option").getAttribute("aria-pressed")).toBe("true");
    await pressKey(input, "Enter", { ctrlKey: true });
    expect(lib.api).toHaveBeenCalledTimes(1);
  });

  it("keeps the answer with what went wrong, to send it again", async () => {
    const { ApiError } = await import("../../lib/api");
    lib.api.mockRejectedValueOnce(new ApiError(409, "changed", { code: "decision_state_changed" }));
    await draw(askDecision("b"));
    await click(option("custom-option"));
    await setTextarea(host.querySelector("textarea")!, "Keep this draft");
    await click(submit());
    expect(host.querySelector("textarea")?.value).toBe("Keep this draft");
    expect(host.querySelector("[data-decision-item-error]")?.textContent).toContain("这一项刚刚有了变化");
    await click(submit());
    expect(sent()).toHaveLength(2);
    expect(host.querySelector('[data-decision-settled="b"]')).not.toBeNull();
  });

  it("does not submit an earlier choice against the new hash of a refreshed question", async () => {
    const first = askDecision("mutable");
    await draw(first);
    await click(option("action-o2"));
    await draw({ ...first, state_hash: "updated" });
    expect(submit().disabled).toBe(true);
    await pressKey(option("action-o1"), "Enter", { ctrlKey: true });
    expect(lib.api).not.toHaveBeenCalled();
    await click(option("action-o1"));
    await click(submit());
    expect(sent()).toEqual([["/decisions/mutable/resolve", { action_id: "o1", expected_state_hash: "updated" }]]);
  });

  it("sends once, however often the button is pressed while the answer is on its way", async () => {
    let finish!: (value: unknown) => void;
    lib.api.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    await draw(askDecision("odc_1"));
    await click(option("action-o1"));
    const button = submit();
    await act(async () => { button.click(); button.click(); });
    expect(lib.api).toHaveBeenCalledTimes(1);
    expect(button.disabled).toBe(true);
    expect(option("action-o2").disabled).toBe(true);
    await act(async () => finish({}));
  });

  it("takes words only where words are an answer: not for a reminder, a pairing or a permission", async () => {
    const cards: ExternalDecision[] = [
      decision("odc_info", { card: { title: "仅提醒", actions: [{ id: "later", label: "稍后", on_pick: "snooze", snooze_seconds: 3600 }, { id: "ignore", label: "忽略", on_pick: "dismiss" }] } }),
      decision("odc_a2a", { source: "a2a.pairing" }),
      decision("odc_perm", { card: { category: "permission", title: "允许？", actions: [{ id: "allow", label: "允许一次", on_pick: "relay_main" }] } }),
    ];
    for (const d of cards) {
      await act(async () => root.render(<DecisionCard key={d.id} decision={d} />));
      expect(option("custom-option")).toBeNull();
      await pressKey(option(`action-${d.card.actions[0].id}`), String(d.card.actions.length + 1));
      expect(option("custom-input")).toBeNull();
    }
  });

  it("renders long Chinese titles, multi-line summaries, full facts, and options without silent truncation", async () => {
    const longTitle = "请确认是否合并变更单 MR #4821 并放行核心路由与缓存策略升级（覆盖移动端与桌面端全部入口）";
    const longSummary = [
      "1. 变更范围：同步更新网关路由回退规则与配置校验，涉及 3 个服务模块，无数据库结构变更。",
      "2. 验证情况：预发环境连续观测 30 分钟错误率 0.00%，P99 延迟下降 12ms。",
      "3. 风险提示：生效后旧版客户端将回退到兼容路径，需确认是否接受 5 分钟内的缓存重建峰值。",
      "4. 决策建议：推荐先灰度 10% 流量观察一轮，确认无异常后再推进全量。",
    ].join("\n");
    const longOption = "先按 10% 灰度放量并开启自动指标守护，15 分钟内无告警再推进到 100% 全量发布";
    const d = askDecision("odc_long_zh", longTitle, {
      card: {
        source_label: "变更评审",
        risk_level: "medium",
        title: longTitle,
        summary: longSummary,
        recommend: "canary",
        facts: [
          { k: "变更单", v: "MR #4821" },
          { k: "影响模块", v: "gateway / router / cache" },
          { k: "预发验证", v: "全部通过" },
          { k: "回滚预案", v: "一键切回上一版本" },
          { k: "观测窗口", v: "15 分钟" },
          { k: "补充说明", v: "第 6 条依据也必须完整可见" },
        ],
        actions: [
          { id: "canary", label: longOption, style: "primary", on_pick: "answer" },
          { id: "hold", label: "先暂缓本次发布，补充压测数据后再评估是否放行", style: "secondary", on_pick: "answer" },
        ],
      },
    });
    await draw(d);
    const card = host.querySelector<HTMLElement>('[data-decision="odc_long_zh"]')!;
    const titleEl = card.querySelector<HTMLElement>("[data-card-frame-title]")!;
    const summaryEl = card.querySelector<HTMLElement>("[data-decision-summary]")!;
    expect(titleEl.textContent).toBe(longTitle);
    expect(titleEl.className).toContain("whitespace-pre-wrap");
    expect(titleEl.className).toContain("break-words");
    expect(titleEl.className).not.toMatch(/\btruncate\b|\bline-clamp-/);
    expect(summaryEl.textContent).toBe(longSummary);
    expect(summaryEl.className).toContain("whitespace-pre-wrap");
    expect(summaryEl.className).toContain("break-words");
    expect(summaryEl.className).not.toMatch(/\btruncate\b|\bline-clamp-/);
    expect(card.querySelector("dl")?.textContent).toContain("第 6 条依据也必须完整可见");
    const optionLabels = [...card.querySelectorAll<HTMLElement>("[data-decision-option-label]")];
    expect(optionLabels[0].textContent).toBe(longOption);
    expect(optionLabels[0].className).toContain("whitespace-normal");
    expect(optionLabels[0].className).toContain("break-words");
  });
});
