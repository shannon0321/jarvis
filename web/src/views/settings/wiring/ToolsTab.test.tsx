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
import type { Machine, Wiring, WiringAndroidStatus, WiringBrick, WiringRow } from "../../../lib/types";
import {
  ANDROID_SOURCE_ID,
  pauseWiring,
  readWiring,
  readWiringAndroidStatus,
  readWiringBrick,
  reloadWiringSource,
  setWiringSourceMachine,
  WIRING_ANDROID_STATUS_FEATURE,
  WIRING_SOURCE_MACHINES_FEATURE,
} from "../../../lib/wiring";
import { WIRING_FEATURE } from "../nav";
import { WiringPage } from "./WiringPage";
import { kb, sourceTitle, toolDisplayName, toolName } from "./words";

vi.mock("../../../lib/wiring", () => ({
  WIRING_DRY_RUN_MAX_BYTES: 8 * 1024,
  WIRING_SOURCE_MACHINES_FEATURE: "wiring_source_machines_v1",
  WIRING_ANDROID_STATUS_FEATURE: "wiring_android_status_v1",
  ANDROID_SOURCE_ID: "s_YW5kcm9pZA",
  readWiring: vi.fn(), readWiringBrick: vi.fn(), readWiringTrace: vi.fn(), pauseWiring: vi.fn(async () => ({})),
  setWiringSourceMachine: vi.fn(async () => ({ target: "source_machine", paused: false, all_hooks_paused: false, machines: [] })),
  readWiringAndroidStatus: vi.fn(async () => ({ source_id: "s_YW5kcm9pZA", machines: [], statuses: {} })),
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
  for (const f of [readWiring, readWiringBrick, pauseWiring, setWiringSourceMachine, readWiringAndroidStatus, reloadWiringSource, prefillPersona, toast]) vi.mocked(f).mockClear();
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
    const cap = role.budget_bytes!;
    role.launcher = "antigravity";
    role.budget_applies = true;
    role.eager_bytes = cap + 3_600;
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
    const overLine = [...budget.querySelectorAll("p")].find((p) => p.textContent?.includes(kb(cap)))!;
    expect(overLine).toBeTruthy();
    expect(overLine.textContent).toBe(t("wiring.budget_auto_now", { cap: kb(cap), count: 3 }));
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
    const cap = role.budget_bytes!;
    role.launcher = "antigravity";
    role.budget_applies = true;
    role.eager_bytes = cap + 2_400;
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

describe("ToolsTab R1 tool deduplication, per-computer Android controls and ext links", () => {
  const machines: Machine[] = [
    { id: "m_mac", name: "MacBook Pro", online: true, os: "darwin" },
    { id: "m_mini", name: "Mac mini", online: true, os: "darwin" },
    { id: "m_work", name: "Work Laptop", online: true, os: "darwin", trust: "work" },
    { id: "m_off", name: "Offline Box", online: false, os: "linux" },
    { id: "m_pending", name: "Pending Mac", online: false, os: "darwin", trust: "pending" },
  ];

  const androidRow = (over: Partial<WiringRow> = {}): WiringRow => ({
    id: ANDROID_SOURCE_ID,
    kind: "tool_source",
    title: "Android phone",
    name: "Android phone",
    server_id: "android",
    transport: "builtin",
    run_on: "computers",
    origin: "builtin",
    enabled: true,
    state: "unobserved",
    health: "unobserved",
    partition: "regular",
    coverage: "unobserved",
    machines: ["m_mac"],
    machine_scope: "source_machine",
    configurable_by_machine: true,
    lazy: 29,
    ...over,
  });

  it("formats undocumented tool names without repeating identical raw identifiers on two lines (R1)", async () => {
    expect(sourceTitle(androidRow())).toBe(t("wiring.source_android"));
    expect(enWiring.source_android).toBe("Android phone");
    expect(zhWiring.source_android).toBe("安卓手机");
    expect(toolDisplayName("android_mobile_take_screenshot", "android")).toBe("Take screenshot");
    expect(toolDisplayName("android_mobile_open_url", "android")).toBe("Open URL");
    expect(toolDisplayName("demo_search", "demo")).toBe("Search");
    expect(toolDisplayName("todo_update", "persona")).toBe(t("wiring.tool_todo_update"));
    expect(toolDisplayName("Bash", "persona")).toBe("Bash");

    const data = sample<Wiring>("wiring_tools");
    const row = androidRow();
    data.tools!.roles[0].server_summaries = [row];
    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockResolvedValue({
      row,
      tools: {
        kind: "main",
        items: [
          { name: "todo_update", exposure: "eager", approval: "allow", bytes: 2076 },
          { name: "android_mobile_take_screenshot", exposure: "lazy", approval: "allow", bytes: 420 },
          { name: "ping", exposure: "lazy", approval: "ask", bytes: 300 },
          { name: "Bash", exposure: "eager", approval: "ask", bytes: 500 },
        ],
        total: 4,
        folded_lazy_count: 0,
        page: 1,
        total_pages: 1,
      },
    } as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));
    await click(rowButton(row.id));

    const items = [...$(`[data-wiring-row="${row.id}"] ul`)!.querySelectorAll("li")];
    // 1) Catalog-translated tool: 2 lines (translation + mono wire name + bytes)
    const dictLines = [...items[0].firstElementChild!.children].map((c) => c.textContent);
    expect(dictLines).toEqual([t("wiring.tool_todo_update"), `todo_update · ${kb(2076)}`]);

    // 2) Undocumented snake_case tool: 2 distinct lines (human phrase + mono wire name + bytes), never duplicated
    const androidLines = [...items[1].firstElementChild!.children].map((c) => c.textContent);
    expect(androidLines).toEqual(["Take screenshot", `android_mobile_take_screenshot · ${kb(420)}`]);
    expect(androidLines[0]).not.toBe("android_mobile_take_screenshot");

    // 3) Single-word tools matching formatted form render on 1 line with bytes quietly at the end
    const pingNameBox = items[2].firstElementChild!;
    expect(pingNameBox.className).toContain("flex");
    expect([...pingNameBox.children].map((c) => c.textContent)).toEqual(["ping", kb(300)]);
    expect(items[2].textContent!.match(/ping/gi)).toHaveLength(1);

    const bashNameBox = items[3].firstElementChild!;
    expect(bashNameBox.className).toContain("flex");
    expect([...bashNameBox.children].map((c) => c.textContent)).toEqual(["Bash", kb(500)]);
    expect(items[3].textContent!.match(/Bash/g)).toHaveLength(1);
  });

  it("shows human computer names for run_on=computers sources and honest empty text when configurable_by_machine has none", async () => {
    set({ features: [WIRING_FEATURE, WIRING_SOURCE_MACHINES_FEATURE], machines });
    const data = sample<Wiring>("wiring_tools");
    const one = androidRow({ id: "s_one", machines: ["m_mac"] });
    const two = androidRow({ id: "s_two", server_id: "cua", title: "Computer use", machines: ["m_mac", "m_mini"], configurable_by_machine: true });
    const three = androidRow({ id: "s_three", server_id: "ego", title: "Browser", machines: ["m_mac", "m_mini", "m_off"], configurable_by_machine: true });
    const none = androidRow({ id: "s_none", machines: [] });
    data.tools!.roles[0].server_summaries = [one, two, three, none];
    vi.mocked(readWiring).mockResolvedValue(data);
    vi.mocked(readWiringBrick).mockImplementation(async (id) => ({
      row: data.tools!.roles[0].server_summaries.find((r) => r.id === id)!,
      tools: { kind: "main", items: [], total: 0, folded_lazy_count: 0, page: 1, total_pages: 1 },
    }) as WiringBrick);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));

    expect($('[data-wiring-row="s_one"]')!.textContent).toContain(t("wiring.runs_on_machines", { machines: "MacBook Pro" }));
    expect($('[data-wiring-row="s_two"]')!.textContent).toContain(
      t("wiring.runs_on_machines", { machines: formatList(["MacBook Pro", "Mac mini"], { type: "conjunction", style: "narrow" }) }),
    );
    expect($('[data-wiring-row="s_three"]')!.textContent).toContain(t("wiring.runs_on_machine_count", { count: 3 }));
    expect($('[data-wiring-row="s_none"]')!.textContent).toContain(t("wiring.no_machines_enabled"));

    // Expanding cua / ego lists enabled computers with direct #computer / #browser links (no source_machine switches).
    await click(rowButton("s_two"));
    const cuaLinks = [...$('[data-wiring-row="s_two"] [data-wiring-ext-machines]')!.querySelectorAll<HTMLAnchorElement>("a")];
    expect(cuaLinks.map((a) => a.getAttribute("href"))).toEqual(["/machines/m_mac#computer", "/machines/m_mini#computer"]);
    expect($('[data-wiring-row="s_two"] [data-wiring-machines]')).toBeNull();

    await click(rowButton("s_three"));
    const egoLinks = [...$('[data-wiring-row="s_three"] [data-wiring-ext-machines]')!.querySelectorAll<HTMLAnchorElement>("a")];
    expect(egoLinks.map((a) => a.getAttribute("href"))).toEqual(["/machines/m_mac#browser", "/machines/m_mini#browser", "/machines/m_off#browser"]);
  });

  it("enables Android from InactiveRows and sync-reloads both lists, then lazily probes live phone statuses only while expanded and enabled", async () => {
    set({ features: [WIRING_FEATURE, WIRING_SOURCE_MACHINES_FEATURE, WIRING_ANDROID_STATUS_FEATURE], machines });
    let enabledMachines: string[] = [];

    const makeWiring = (status?: string): Wiring => {
      const data = sample<Wiring>("wiring_tools");
      const activeAndroid = androidRow({ enabled: true, machines: enabledMachines, state: "unobserved", health: "unobserved", partition: "regular" });
      const offAndroid = androidRow({ enabled: false, machines: [], state: "disabled", health: "disabled", partition: "inactive" });
      if (status === "inactive") {
        data.tools!.roles[0].server_summaries = enabledMachines.length === 0 ? [offAndroid] : [];
        data.list.counts = { total: 4, exceptions: 0, regular: 3, inactive: enabledMachines.length === 0 ? 1 : 0 };
      } else {
        data.tools!.roles[0].server_summaries = enabledMachines.length > 0
          ? [...data.tools!.roles[0].server_summaries, activeAndroid]
          : data.tools!.roles[0].server_summaries;
        data.list.counts = { total: 4, exceptions: 0, regular: 3 + (enabledMachines.length > 0 ? 1 : 0), inactive: enabledMachines.length === 0 ? 1 : 0 };
      }
      return data;
    };

    vi.mocked(readWiring).mockImplementation(async (p) => makeWiring(p.status as string | undefined));
    vi.mocked(readWiringBrick).mockResolvedValue({
      row: androidRow({ enabled: false, machines: [] }),
      tools: { kind: "main", items: [], total: 0, folded_lazy_count: 0, page: 1, total_pages: 1 },
    } as WiringBrick);
    vi.mocked(setWiringSourceMachine).mockImplementation(async (_id, mid, on) => {
      enabledMachines = on ? [...new Set([...enabledMachines, mid])] : enabledMachines.filter((x) => x !== mid);
      return { target: "source_machine", id: ANDROID_SOURCE_ID, paused: false, all_hooks_paused: false, machines: enabledMachines };
    });
    vi.mocked(readWiringAndroidStatus).mockResolvedValue({
      source_id: ANDROID_SOURCE_ID,
      machines: ["m_mac"],
      statuses: {
        m_mac: { enabled: true, ready: true, state: "ready", model: "Pixel 9", connection: "usb" },
      },
    } as WiringAndroidStatus);

    await act(async () => root.render(<WiringPage onOpenTab={() => {}} />));
    // Collapsed: 0 probes
    expect(readWiringAndroidStatus).not.toHaveBeenCalled();

    // Open InactiveRows and expand off Android row: still 0 probes because machines is empty
    await click($("[data-wiring-folded] > button"));
    await click(rowButton(ANDROID_SOURCE_ID));
    expect(readWiringAndroidStatus).not.toHaveBeenCalled();

    // Pending machine is omitted; work and offline-off switches are disabled; online personal machine is switchable
    expect($('[data-wiring-machine="m_pending"]')).toBeNull();
    expect($<HTMLButtonElement>('[data-wiring-machine="m_work"] [role="switch"]')!.disabled).toBe(true);
    expect($('[data-wiring-machine="m_work"]')!.textContent).toContain(t("wiring.machine_work_blocked"));
    expect($<HTMLButtonElement>('[data-wiring-machine="m_off"] [role="switch"]')!.disabled).toBe(true);
    expect($('[data-wiring-machine="m_off"]')!.textContent).toContain(t("wiring.machine_offline"));

    // Flip MacBook Pro ON from InactiveRows -> calls setWiringSourceMachine, reloads active list & moves Android up
    const macSwitch = $<HTMLButtonElement>('[data-wiring-machine="m_mac"] [role="switch"]')!;
    expect(macSwitch.disabled).toBe(false);
    await click(macSwitch);

    expect(setWiringSourceMachine).toHaveBeenCalledWith(ANDROID_SOURCE_ID, "m_mac", true);
    expect(toast).toHaveBeenCalledWith(
      t("wiring.machine_enabled_toast", { source: t("wiring.source_android"), machine: "MacBook Pro" }),
      "ok",
    );
    // Android moved out of InactiveRows into the active sources list and probed live phone status once
    expect($("[data-wiring-folded]")).toBeNull();
    expect($(`[data-wiring-row="${ANDROID_SOURCE_ID}"]`)!.textContent).toContain("Pixel 9");
    expect($(`[data-wiring-row="${ANDROID_SOURCE_ID}"]`)!.textContent).toContain("USB");
    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(1);

    // Recheck button probes again
    const recheckBtn = [...$(`[data-wiring-row="${ANDROID_SOURCE_ID}"]`)!.querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent === t("machines-androidsection.recheck"))!;
    await click(recheckBtn);
    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(2);
  });
});
