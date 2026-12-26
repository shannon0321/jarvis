// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import wire from "../../../../../spec/fixtures/wire/wiring.json";
import { formatList, t } from "../../../i18n";
import enWiring from "../../../i18n/locales/en/wiring.json";
import zhWiring from "../../../i18n/locales/zh-Hans/wiring.json";
import { prefillPersona } from "../../../lib/outbox";
import { resetState, set } from "../../../lib/store-state";
import { toast } from "../../../lib/toast";
import type { Wiring, WiringBrick } from "../../../lib/types";
import { pauseWiring, readWiring, readWiringBrick, reloadWiringSource } from "../../../lib/wiring";
import { WIRING_FEATURE } from "../nav";
import { WiringPage } from "./WiringPage";
import { kb, toolName } from "./words";

vi.mock("../../../lib/wiring", () => ({
  WIRING_DRY_RUN_MAX_BYTES: 8 * 1024,
  readWiring: vi.fn(), readWiringBrick: vi.fn(), readWiringTrace: vi.fn(), pauseWiring: vi.fn(async () => ({})),
  reloadWiringSource: vi.fn(async () => ({ id: "demo", tools: [] })),
  dryRunWiring: vi.fn(), preflightWiringImport: vi.fn(), setContribution: vi.fn(async () => ({})), retryInboxRun: vi.fn(async () => ({})),
}));
vi.mock("../../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
vi.mock("../../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../../lib/toast")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });

const sample = <T,>(name: string): T => structuredClone((wire as unknown as { name: string; input: T }[]).find((s) => s.name === name)!.input);

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  resetState();
  set({ features: [WIRING_FEATURE] });
  history.replaceState(null, "", "/settings?tab=wiring");
  for (const f of [readWiring, readWiringBrick, pauseWiring, reloadWiringSource, prefillPersona, toast]) vi.mocked(f).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const $ = <E extends Element = HTMLElement>(css: string) => host.querySelector<E>(css);
const rowButton = (id: string) => $<HTMLButtonElement>(`[data-wiring-row="${id}"] button[aria-expanded]`)!;
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
};

describe("ToolsTab overflow tone grading", () => {
  it("renders normal auto on-demand folding calmly in neutral ink with no orange alert or attention chip", async () => {
    const data = sample<Wiring>("wiring_tools");
    data.alerts.overflow_roles = 0;
    data.exceptions = [];
    const role = data.tools!.roles[0];
    role.launcher = "antigravity";
    role.budget_applies = true;
    role.eager_bytes = 22_400;
    role.overflow = [];
    role.overflow_count = 3;
    const [source] = role.server_summaries;

    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockResolvedValue({
      row: source,
      tools: {
        kind: "main",
        items: [
          { name: "todo_update", exposure: "eager", approval: "allow", overflow: true, bytes: 2076 },
          { name: "agent_archive", exposure: "eager", approval: "allow", overflow: true, bytes: 1518 },
        ],
        total: 2,
        folded_lazy_count: 0,
        page: 1,
        total_pages: 1,
      },
    } as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    // Zero top orange alert banner for automatic on-demand folding.
    expect($("[data-wiring-alerts]")).toBeNull();

    // Progress bar stays neutral bg-ink-3, never bg-amber.
    const bar = $<HTMLElement>("[data-wiring-budget] [aria-hidden] > div")!;
    expect(bar.className).toContain("bg-ink-3");
    expect(bar.className).not.toContain("bg-amber");

    // Explanatory line uses calm text-ink-2 copy, never text-attention.
    const budget = $("[data-wiring-budget]")!;
    const overLine = [...budget.querySelectorAll("p")].find((p) => p.textContent?.includes(kb(18_800)))!;
    expect(overLine).toBeTruthy();
    expect(overLine.textContent).toBe(t("wiring.budget_auto_now", { cap: kb(18_800), count: 3 }));
    expect(overLine.className).toContain("text-ink-2");
    expect(overLine.className).not.toContain("text-attention");

    // Expanded tool list stays recessed (bg-inset shadow-hairline) and auto-folded tools get neutral Auto on-demand chip.
    await click(rowButton(source.id));
    const toolList = $(`[data-wiring-row="${source.id}"] ul`)!;
    expect(toolList.className).toContain("bg-inset");
    expect(toolList.className).toContain("shadow-hairline");
    const chips = [...toolList.querySelectorAll("span.rounded-chip")];
    const autoChips = chips.filter((c) => c.textContent === t("wiring.auto_on_demand"));
    expect(autoChips).toHaveLength(2);
    for (const chip of autoChips) {
      expect(chip.className).toContain("text-ink-2");
      expect(chip.className).not.toContain("text-attention");
    }
    expect(chips.some((c) => c.textContent === t("wiring.over_limit"))).toBe(false);
  });

  it("raises attention tone and names exact pushed-out pinned tools while keeping co-occurring auto-folded tools neutral", async () => {
    const data = sample<Wiring>("wiring_tools");
    data.alerts.overflow_roles = 1;
    data.exceptions = [{ kind: "overflow_roles", count: 1, links: [{ type: "section", id: "tools" }] }];
    const role = data.tools!.roles[0];
    role.launcher = "antigravity";
    role.budget_applies = true;
    role.eager_bytes = 21_200;
    role.overflow = ["todo_update", "demo_search"];
    role.overflow_count = 3; // 2 pinned + 1 auto-folded
    const [source] = role.server_summaries;

    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockResolvedValue({
      row: source,
      tools: {
        kind: "main",
        items: [
          { name: "demo_search", exposure: "eager", approval: "allow", override: true, overflow: true, bytes: 1400 },
          { name: "todo_update", exposure: "eager", approval: "allow", override: true, overflow: true, bytes: 2076 },
          { name: "agent_archive", exposure: "eager", approval: "allow", overflow: true, bytes: 1518 },
        ],
        total: 3,
        folded_lazy_count: 0,
        page: 1,
        total_pages: 1,
      },
    } as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    // Top compact attention Notice reports pinned tools pushed out.
    const alertBar = $("[data-wiring-alerts]")!;
    expect(alertBar.getAttribute("data-notice-tone")).toBe("attention");
    expect(alertBar.textContent).toContain(t("wiring.alert_overflow_roles", { count: 1 }));

    // Progress bar switches to bg-amber and summary uses restrained text-attention naming exact pinned tools.
    const bar = $<HTMLElement>("[data-wiring-budget] [aria-hidden] > div")!;
    expect(bar.className).toContain("bg-amber");
    const tools = formatList(["todo_update", "demo_search"].map(toolName), { type: "conjunction", style: "narrow" });
    const want = t("wiring.budget_pinned_now_more", { over: kb(2_400), tools, count: 1 });
    const overLine = [...$("[data-wiring-budget]")!.querySelectorAll("p")].find((p) => p.textContent === want)!;
    expect(overLine).toBeTruthy();
    expect(overLine.className).toContain("text-attention");

    // Expanded tools: pinned tools get attention Pushed on demand chip; auto-folded tool stays neutral Auto on-demand.
    await click(rowButton(source.id));
    const items = [...$(`[data-wiring-row="${source.id}"] ul`)!.querySelectorAll("li")];
    const chipsOf = (li: HTMLElement) => [...li.querySelectorAll("span.rounded-chip")];

    const pinnedChip0 = chipsOf(items[0]).find((c) => c.textContent === t("wiring.over_limit"))!;
    expect(pinnedChip0.className).toContain("text-attention");
    const pinnedChip1 = chipsOf(items[1]).find((c) => c.textContent === t("wiring.over_limit"))!;
    expect(pinnedChip1.className).toContain("text-attention");

    const autoChip2 = chipsOf(items[2]).find((c) => c.textContent === t("wiring.auto_on_demand"))!;
    expect(autoChip2.className).toContain("text-ink-2");
    expect(autoChip2.className).not.toContain("text-attention");
    expect(chipsOf(items[2]).some((c) => c.textContent === t("wiring.over_limit"))).toBe(false);
  });

  it("stays quiet when Antigravity budget does not apply on the current launcher and covers exact bilingual copy", async () => {
    const data = sample<Wiring>("wiring_tools");
    data.alerts.overflow_roles = 0;
    data.exceptions = [];
    const role = data.tools!.roles[0];
    role.launcher = "claude";
    role.budget_applies = false;
    role.eager_bytes = 21_200;
    role.overflow = ["demo_search"];
    role.overflow_count = 1;
    const [source] = role.server_summaries;

    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockResolvedValue({
      row: source,
      tools: {
        kind: "main",
        items: [{ name: "demo_search", exposure: "eager", approval: "allow", override: true, overflow: true, bytes: 1400 }],
        total: 1,
        folded_lazy_count: 0,
        page: 1,
        total_pages: 1,
      },
    } as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    expect($("[data-wiring-alerts]")).toBeNull();
    const bar = $<HTMLElement>("[data-wiring-budget] [aria-hidden] > div")!;
    expect(bar.className).toContain("bg-ink-3");
    expect(bar.className).not.toContain("bg-amber");

    const want = t("wiring.budget_pinned_other", { tools: toolName("demo_search"), count: 1 });
    const overLine = [...$("[data-wiring-budget]")!.querySelectorAll("p")].find((p) => p.textContent === want)!;
    expect(overLine).toBeTruthy();
    expect(overLine.className).toContain("text-ink-3");
    expect(overLine.className).not.toContain("text-attention");

    await click(rowButton(source.id));
    const chip = [...$(`[data-wiring-row="${source.id}"] ul`)!.querySelectorAll("span.rounded-chip")]
      .find((c) => c.textContent === t("wiring.over_limit"))!;
    expect(chip.className).toContain("text-ink-2");
    expect(chip.className).not.toContain("text-attention");

    expect(enWiring.auto_on_demand).toBe("Auto on-demand");
    expect(zhWiring.auto_on_demand).toBe("自动按需");
    expect(enWiring.over_limit).toBe("Pushed on demand");
    expect(zhWiring.over_limit).toBe("被挤出");
  });
});

describe("ToolsTab S6b reload, loopback transport and 1-click connect", () => {
  it("labels computer-hosted HTTP sources as Local loopback (HTTP) and keeps manager HTTP as Remote service (HTTP)", async () => {
    const data = sample<Wiring>("wiring_tools");
    const role = data.tools!.roles[0];
    const [demo, github] = role.server_summaries;
    const loopback = {
      ...demo,
      id: "s_bG9vcGJhY2s",
      title: "Local phone",
      name: "Local phone",
      server_id: "loopback",
      transport: "streamable-http" as const,
      run_on: "computers" as const,
      state: "ready",
      health: "ready",
      partition: "regular" as const,
      activation_state: "active" as const,
      active_revision: 1,
      pending_revision: undefined,
    };
    role.server_summaries = [loopback, demo, github];

    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockImplementation(async (id) => ({
      row: role.server_summaries.find((r) => r.id === id)!,
      tools: { kind: "main", items: [], total: 0, folded_lazy_count: 0, page: 1, total_pages: 1 },
    }) as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    await click(rowButton(loopback.id));
    expect($(`[data-wiring-row="${loopback.id}"] dl`)!.textContent).toContain(t("wiring.transport_loopback"));

    await click(rowButton(demo.id));
    expect($(`[data-wiring-row="${demo.id}"] dl`)!.textContent).toContain(t("wiring.transport_streamable"));
  });

  it("reloads an active custom MCP source with busy state, refreshes list and brick, and hides reload on builtin or paused rows", async () => {
    const data = sample<Wiring>("wiring_tools");
    const role = data.tools!.roles[0];
    const [demo, github] = role.server_summaries;
    const pausedCustom = { ...demo, id: "s_cGF1c2Vk", title: "Paused MCP", server_id: "paused", paused: true, state: "paused" };
    const unapprovedCustom = { ...demo, id: "s_cGVuZGluZw", title: "Pending MCP", server_id: "pending", active_revision: undefined, pending_revision: 1, activation_state: "awaiting_approval" as const };
    role.server_summaries = [demo, pausedCustom, unapprovedCustom, github];

    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockImplementation(async (id) => ({
      row: role.server_summaries.find((r) => r.id === id)!,
      tools: { kind: "main", items: [{ name: "demo_search", exposure: "lazy", approval: "ask", bytes: 420 }], total: 1, folded_lazy_count: 0, page: 1, total_pages: 1 },
    }) as WiringBrick);

    let finishReload!: (v: { id: string; tools: string[] }) => void;
    vi.mocked(reloadWiringSource).mockImplementationOnce(() => new Promise((r) => { finishReload = r; }));

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    // Builtin, paused, and never-approved sources do not render Reload.
    for (const id of [github.id, pausedCustom.id, unapprovedCustom.id]) {
      await click(rowButton(id));
      const btns = [...$(`[data-wiring-row="${id}"]`)!.querySelectorAll("button")].map((b) => b.textContent);
      expect(btns).not.toContain(t("wiring.reload_source"));
    }

    // Active approved custom MCP source renders Reload, shows busy while running, refreshes and toasts on completion.
    await click(rowButton(demo.id));
    const readsBefore = vi.mocked(readWiring).mock.calls.length;
    const brickReadsBefore = vi.mocked(readWiringBrick).mock.calls.length;
    const reloadBtn = [...$(`[data-wiring-row="${demo.id}"]`)!.querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent === t("wiring.reload_source"))!;
    expect(reloadBtn).toBeTruthy();

    await click(reloadBtn);
    expect(reloadWiringSource).toHaveBeenCalledWith(demo.id);
    expect(reloadBtn.disabled).toBe(true);
    expect(reloadBtn.getAttribute("aria-busy")).toBe("true");

    await act(async () => finishReload({ id: "demo", tools: ["demo_search", "demo_list"] }));
    expect(reloadBtn.disabled).toBe(false);
    expect(vi.mocked(readWiring).mock.calls.length).toBe(readsBefore + 1);
    expect(vi.mocked(readWiringBrick).mock.calls.length).toBe(brickReadsBefore + 1);
    expect(toast).toHaveBeenCalledWith(t("wiring.reloaded_toast", { count: 2 }), "ok");
  });

  it("offers a quiet 1-click Connect in Main chat prefill action on ToolsTab", async () => {
    vi.mocked(readWiring).mockResolvedValue(sample<Wiring>("wiring_tools"));
    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    const connectBtn = $<HTMLButtonElement>("[data-wiring-connect]")!;
    expect(connectBtn).toBeTruthy();
    expect(connectBtn.textContent).toContain(t("wiring.connect_source"));
    await click(connectBtn);
    expect(prefillPersona).toHaveBeenCalledWith(t("wiring.connect_source_text"));
  });
});
