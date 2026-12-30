// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import feedSamples from "../../../../spec/fixtures/wire/feed.json";
import { t } from "../../i18n";
import { displayLines, type FeedItem } from "../../lib/feed";
import { decodeFeedPage } from "../../lib/feed-wire";
import { changeKnowledgeRule } from "../../lib/knowledge-store";
import { openPanel } from "../../lib/panel";
import { navigate } from "../../lib/router";

const hub = vi.hoisted(() => ({ listeners: new Map<string, ((m: Record<string, unknown>) => void)[]>() }));
vi.mock("../../lib/store", async (orig) => ({
  ...(await orig<typeof import("../../lib/store")>()),
  onHubEvent: (type: string, l: (m: Record<string, unknown>) => void) => {
    hub.listeners.set(type, [...(hub.listeners.get(type) ?? []), l]);
    return () => {};
  },
}));
vi.mock("../../lib/knowledge-store", () => ({
  changeKnowledgeRule: vi.fn(async () => ({ rules: [], ended: [] })),
}));
vi.mock("../../lib/panel", async (orig) => ({
  ...(await orig<typeof import("../../lib/panel")>()),
  openPanel: vi.fn(),
}));
vi.mock("../../lib/router", async (orig) => ({
  ...(await orig<typeof import("../../lib/router")>()),
  navigate: vi.fn(),
}));

import { forgetExpanded } from "./expanded";
import { MemoryRuleGroup, MemoryRuleReceipt } from "./MemoryRuleReceipt";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.mocked(changeKnowledgeRule).mockClear();
  vi.mocked(openPanel).mockClear();
  vi.mocked(navigate).mockClear();
  forgetExpanded();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const ruleItem = (id: string, rule: string, applies_to = "global", action: "added" | "replaced" | "ended" | "undone" = "added", old?: string[]): FeedItem => ({
  id,
  conversation: "c1",
  at: "2026-12-25T10:00:00Z",
  kind: "rule",
  body: { action, rule, applies_to, ...(old ? { old } : {}), pages: [] },
});

const memoryItem = (id: string, overrides: Record<string, unknown> = {}): FeedItem => ({
  id,
  conversation: "c1",
  at: "2026-12-25T10:05:00Z",
  kind: "memory",
  body: {
    action: "added",
    title: "桌面浏览器自动化",
    summary: "桌面浏览器自动化默认优先使用轻量模式，常驻服务保持不重启。",
    domain: "preferences",
    category: "工作偏好",
    kind: "runbook",
    page: "runbook:browser-check",
    ...overrides,
  },
});

const icons = () => [...host.querySelectorAll("svg")].map((svg) => svg.dataset.icon);
const singleDisclosure = (mark: string) => {
  expect(icons()).toEqual([mark, "chevron"]);
  expect(host.querySelectorAll("button[aria-expanded=false]")).toHaveLength(1);
  expect(host.querySelector("[data-memory-view]")).toBeNull();
};
const toggle = () => host.querySelector<HTMLButtonElement>("[data-receipt-toggle]")!;
const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === label);

describe("MemoryRuleReceipt (L1 frameless whisper-light)", () => {
  it("renders a single replaced rule framelessly, anchors Undo top-right, and marks undone in place", async () => {
    const line = ruleItem("feed_1", "Use the tiers in Settings.", "repo:persona", "replaced", ["Use the old model."]);
    await act(async () => root.render(<MemoryRuleReceipt item={line} />));

    const el = host.querySelector('[data-testid="rule-line"]')!;
    expect(el.querySelector("svg")!.dataset.icon).toBe("bookmark"); // a rule is a marked page, never a shield
    expect(el.className).not.toContain("text-center");
    expect(el.className).not.toContain("border");
    expect(el.textContent).toContain(t("knowledge-settings.receipt_rule_updated"));
    expect(el.textContent).toContain("persona");
    expect(el.textContent).not.toContain("repo:");
    expect(el.textContent).toContain("Use the tiers in Settings.");
    expect(el.textContent).toContain(t("knowledge-settings.line_replaces", { old: "Use the old model." }));

    const undo = [...host.querySelectorAll("button")].find((b) => b.textContent === t("knowledge-settings.line_undo"))!;
    await act(async () => undo.click());
    expect(changeKnowledgeRule).toHaveBeenCalledWith({ op: "undo", line: "feed_1" });

    act(() => hub.listeners.get("assistant_feed")?.forEach((l) => l({
      type: "assistant_feed",
      conversation: "c1",
      item: { ...line, id: "feed_2", ref: "feed_1", body: { action: "undone", rule: "Use the tiers in Settings.", applies_to: "repo:persona" } },
    })));
    expect(button(t("knowledge-settings.line_undo"))).toBeUndefined();
    expect(host.querySelector('[data-receipt-status="undone"]')?.textContent).toBe(t("knowledge-settings.receipt_undone"));
    expect(el.getAttribute("data-receipt-undone")).toBe("true");
  });

  it("opens a single rule from the start, and folds it to one line that keeps Undo", async () => {
    await act(async () => root.render(<MemoryRuleReceipt item={ruleItem("feed_fold", "Subtract before adding.")} />));
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector("[data-receipt-rail]")!.textContent).toBe("Subtract before adding.");
    expect(host.querySelector("[data-receipt-preview]")).toBeNull();
    expect(toggle().contains(button(t("knowledge-settings.line_undo"))!)).toBe(false); // no button inside a button

    await act(async () => toggle().click());
    expect(toggle().getAttribute("aria-expanded")).toBe("false");
    singleDisclosure("bookmark");
    expect(host.querySelector("[data-receipt-preview]")!.textContent).toContain("Subtract before adding.");
    await act(async () => button(t("knowledge-settings.line_undo"))!.click());
    expect(changeKnowledgeRule).toHaveBeenCalledWith({ op: "undo", line: "feed_fold" });
    expect(toggle().getAttribute("aria-expanded")).toBe("false"); // Undo does not fold or unfold
  });

  it("has no empty disclosure when neither a page nor details are available", async () => {
    await act(async () => root.render(<MemoryRuleReceipt item={memoryItem("bare", { summary: "", page: "../broken" })} />));
    expect(host.querySelector("[aria-expanded]")).toBeNull();
    expect(icons()).toEqual(["book"]);
    expect(host.textContent).toContain("桌面浏览器自动化");
  });

  it.each(["", "桌面浏览器自动化"])("keeps a title-only page accessible inside its disclosure (%s)", async (summary) => {
    await act(async () => root.render(<MemoryRuleReceipt item={memoryItem("title", { summary })} />));
    singleDisclosure("book");
    await act(async () => toggle().click());
    expect(host.querySelector("[data-receipt-rail] [data-memory-view]")).not.toBeNull();
    expect(host.textContent?.match(/桌面浏览器自动化/g)).toHaveLength(1);
  });

  it.each(["added", "updated"])("shows one chevron for a page %s and opens it from inside the rail", async (action) => {
    const mem = memoryItem("mem_1", { action });
    await act(async () => root.render(<MemoryRuleReceipt item={mem} />));

    const el = host.querySelector('[data-testid="memory-line"]')!;
    expect(el.querySelector("svg")!.dataset.icon).toBe("book");
    expect(el.textContent).toContain(t(action === "updated" ? "knowledge-settings.receipt_memory_updated" : "knowledge-settings.receipt_memory_added"));
    expect(el.textContent).toContain("工作偏好");
    expect(el.textContent).not.toContain(t("knowledge-settings.line_undo"));
    expect(el.textContent).not.toContain("knowledge/entities");

    singleDisclosure("book");
    expect(toggle().getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector("[data-receipt-preview]")!.textContent).toContain("桌面浏览器自动化");
    expect(el.textContent).not.toContain("轻量模式");
    await act(async () => toggle().click());
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector("[data-receipt-rail]")!.className).toContain("border-tool-rail");
    expect(host.querySelector("[data-receipt-rail]")!.textContent).toContain("轻量模式");
    expect(toggle().textContent).not.toContain("桌面浏览器自动化"); // said once, under the rail
    const view = host.querySelector<HTMLButtonElement>("[data-receipt-rail] [data-memory-view]")!;
    expect(view.textContent).toBe(t("knowledge-settings.receipt_memory_view"));
    expect(view.classList.contains("text-link")).toBe(true);
    expect(icons()).toEqual(["book", "chevron"]);
    await act(async () => view.click());
    expect(openPanel).toHaveBeenCalledWith({
      kind: "knowledge",
      ref: "runbook:browser-check",
      title: "桌面浏览器自动化",
      category: "工作偏好",
    });
  });

  it("decodes the shared feed_memory_receipt wire sample and renders it without Undo", async () => {
    const sample = feedSamples.find((entry) => entry.name === "feed_memory_receipt");
    expect(sample).toBeDefined();
    const page = decodeFeedPage(sample!.input);
    expect(page?.items).toHaveLength(1);
    expect(page!.items[0].kind).toBe("memory");

    await act(async () => root.render(<MemoryRuleReceipt item={page!.items[0]} />));
    expect(host.querySelector('[data-testid="memory-line"]')?.textContent).toContain("问答记忆");
    singleDisclosure("book");
    await act(async () => toggle().click());
    expect(host.querySelectorAll("button:not([data-receipt-toggle])")).toHaveLength(1);
    expect(host.querySelector("[data-memory-view]")).not.toBeNull();
  });

  it("labels a rule about handing out work", async () => {
    await act(async () => root.render(<MemoryRuleReceipt item={ruleItem("d_1", "Name the area.", "dispatch")} />));
    expect(host.querySelector('[data-testid="rule-line"]')?.textContent).toContain(t("knowledge-settings.dispatch_scope"));
  });

  it("folds >=2 rules into one collapsed row, expands onto a 1px rail with aligned Undo and Settings link", async () => {
    const items = [
      ...Array.from({ length: 7 }, (_, i) => ruleItem(`g_${i}`, `Global rule ${i}`, "global")),
      ...Array.from({ length: 5 }, (_, i) => ruleItem(`p_${i}`, `Persona rule ${i}`, "repo:persona")),
    ];
    const undoneEvent: FeedItem = {
      id: "u_1",
      conversation: "c1",
      at: "2026-12-25T10:01:00Z",
      kind: "rule",
      ref: "g_2",
      body: { action: "undone", rule: "Global rule 2", applies_to: "global" },
    };
    const rows = displayLines([], [...items, undoneEvent]).filter((r) => r.kind === "rule_group");
    expect(rows).toHaveLength(1);
    const group = rows[0];
    expect(group.kind).toBe("rule_group");
    if (group.kind !== "rule_group") return;
    expect(group.items).toHaveLength(12);
    expect(group.items[2].undone).toBe(true);

    await act(async () => root.render(<MemoryRuleGroup receiptKind={group.receiptKind} items={group.items} />));

    const toggle = host.querySelector<HTMLButtonElement>("[data-receipt-group-toggle]")!;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    singleDisclosure("bookmark");
    expect(toggle.textContent).toContain(t("knowledge-settings.receipt_rule_group_added", { count: 12 }));
    expect(toggle.textContent).toContain(`${t("knowledge-settings.receipt_scope_global")} 7`);
    expect(toggle.textContent).toContain("persona 5");
    expect(host.querySelector("[data-receipt-rail]")).toBeNull();

    await act(async () => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("true");

    const rail = host.querySelector("[data-receipt-rail]")!;
    expect(rail.className).toContain("border-tool-rail");
    expect(rail.querySelectorAll("[data-receipt-row]")).toHaveLength(12);
    expect(rail.querySelector('[data-receipt-row="g_2"]')?.getAttribute("data-receipt-undone")).toBe("true");
    expect(rail.querySelector('[data-receipt-row="g_2"] [data-receipt-status="undone"]')?.textContent).toBe(t("knowledge-settings.receipt_undone"));

    const undoFirst = rail.querySelector<HTMLButtonElement>('[data-receipt-row="g_0"] button')!;
    await act(async () => undoFirst.click());
    expect(changeKnowledgeRule).toHaveBeenCalledWith({ op: "undo", line: "g_0" });

    const manage = rail.querySelector<HTMLButtonElement>("[data-manage-rules]")!;
    await act(async () => manage.click());
    expect(navigate).toHaveBeenCalledWith("/settings?tab=rules");
  });

  it("folds >=2 memories into one collapsed row and expands with View links only (zero Undo buttons)", async () => {
    const items = [
      memoryItem("m_1", { title: "浏览器偏好", summary: "浏览器偏好优先使用轻量模式。", category: "工作偏好", page: "qa:browser" }),
      memoryItem("m_2", { title: "发布流程", summary: "发布流程先跑 tier0 门禁。", category: "流程手册", page: "runbook:release" }),
      memoryItem("m_3", { title: "设计底色", summary: "设计底色遵循纯黑灰中性色。", category: "工作偏好", page: "decision:palette" }),
    ];
    const rows = displayLines([], items).filter((r) => r.kind === "rule_group");
    expect(rows).toHaveLength(1);
    const group = rows[0];
    if (group.kind !== "rule_group") return;
    expect(group.receiptKind).toBe("memory");

    await act(async () => root.render(<MemoryRuleGroup receiptKind={group.receiptKind} items={group.items} />));

    const toggle = host.querySelector<HTMLButtonElement>("[data-receipt-group-toggle]")!;
    singleDisclosure("book");
    expect(toggle.textContent).toContain(t("knowledge-settings.receipt_memory_group_added", { count: 3 }));
    expect(toggle.textContent).toContain("工作偏好 2");
    expect(toggle.textContent).toContain("流程手册 1");

    await act(async () => toggle.click());
    const rail = host.querySelector("[data-receipt-rail]")!;
    expect(rail.querySelectorAll("[data-receipt-row]")).toHaveLength(3);
    expect(rail.querySelectorAll("[data-memory-view]")).toHaveLength(3);
    expect(rail.querySelector("[data-manage-rules]")).toBeNull();
    expect(rail.textContent).not.toContain(t("knowledge-settings.line_undo"));

    await act(async () => rail.querySelectorAll<HTMLButtonElement>("[data-memory-view]")[1].click());
    expect(openPanel).toHaveBeenCalledWith({
      kind: "knowledge",
      ref: "runbook:release",
      title: "发布流程",
      category: "流程手册",
    });
  });
});
