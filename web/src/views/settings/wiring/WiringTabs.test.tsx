// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import wire from "../../../../../spec/fixtures/wire/wiring.json";
import { t } from "../../../i18n";
import enWiring from "../../../i18n/locales/en/wiring.json";
import zhWiring from "../../../i18n/locales/zh-Hans/wiring.json";
import { duration } from "../../../lib/format";
import type { Wiring, WiringBrick, WiringDryRun, WiringTrace } from "../../../lib/types";
import { dryRunWiring, pauseWiring, readWiring, readWiringBrick, readWiringTrace, retryInboxRun, setContribution } from "../../../lib/wiring";
import { HooksTab } from "./HooksTab";
import { InboxTab } from "./InboxTab";
import { TraceTab } from "./TraceTab";
import { eventName, originName, stageName, traceDuration, transportName } from "./words";

vi.mock("../../../lib/wiring", () => ({
  readWiring: vi.fn(), readWiringBrick: vi.fn(), readWiringTrace: vi.fn(), pauseWiring: vi.fn(async () => ({})),
  dryRunWiring: vi.fn(), setContribution: vi.fn(async () => ({})), retryInboxRun: vi.fn(async () => ({})),
}));
vi.mock("../../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
vi.mock("../../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../../lib/toast")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });

const sample = <T,>(name: string): T => structuredClone((wire as unknown as { name: string; input: T }[]).find((s) => s.name === name)!.input);

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  history.replaceState(null, "", "/settings?tab=wiring");
  vi.mocked(readWiring).mockImplementation(async (p) => sample<Wiring>(p.section === "inbox" ? "wiring_inbox" : "wiring_hooks"));
  vi.mocked(readWiringBrick).mockImplementation(async (id) => sample<WiringBrick>(id.startsWith("f_") ? "wiring_brick_flow" : "wiring_brick_rule"));
  vi.mocked(readWiringTrace).mockImplementation(async () => sample<WiringTrace>("wiring_trace"));
  for (const f of [pauseWiring, dryRunWiring, setContribution, retryInboxRun, readWiring, readWiringBrick, readWiringTrace]) vi.mocked(f).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.useRealTimers();
  host.remove();
});

const $ = <E extends Element = HTMLElement>(css: string) => host.querySelector<E>(css);
const rowButton = (id: string) => $<HTMLButtonElement>(`[data-wiring-row="${id}"] button[aria-expanded]`)!;
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
};

describe("wiring words", () => {
  it("labels local scripts, node loopback HTTP and remote HTTP honestly", () => {
    expect(transportName("script")).toBe(t("wiring.transport_script"));
    expect(transportName("script", "computers")).toBe(t("wiring.transport_script"));
    expect(transportName("script")).not.toBe("—");
    expect(transportName("streamable-http", "computers")).toBe(t("wiring.transport_loopback"));
    expect(transportName("streamable_http", "computers")).toBe(t("wiring.transport_loopback"));
    expect(transportName("streamable-http", "manager")).toBe(t("wiring.transport_streamable"));
    expect(transportName("streamable_http", "manager")).toBe(t("wiring.transport_streamable"));
    expect(transportName("streamable-http")).toBe(t("wiring.transport_streamable"));
    expect(transportName("stdio")).toBe(t("wiring.transport_stdio"));
    expect(transportName("unknown")).toBe("—");
    expect(enWiring.transport_script).toBe("Local script");
    expect(zhWiring.transport_script).toBe("本地脚本");
    expect(enWiring.transport_loopback).toBe("Local loopback (HTTP)");
    expect(zhWiring.transport_loopback).toBe("本地回环（HTTP）");
  });

  it("maps custom_mcp origin and all S5.3/S5.4/S5.5 + trace events in both languages", () => {
    expect(originName("custom_mcp")).toBe(t("wiring.from_custom_mcp"));
    expect(enWiring.from_custom_mcp).toBe("Custom MCP");
    expect(zhWiring.from_custom_mcp).toBe("自定义 MCP");

    const requiredEvents = [
      "A2ASend", "A2AReceived", "ChannelReceived", "ChannelSend", "PreCompact", "NodeUpgrade",
      "PreToolCall", "PostToolCall", "pause", "resume", "InboxDelivery", "AgentMessage",
    ] as const;
    for (const ev of requiredEvents) {
      expect(eventName(ev), ev).not.toBe(t("wiring.event_other"));
      expect(enWiring[`event_${ev}`], `en event_${ev}`).toBeTruthy();
      expect(zhWiring[`event_${ev}`], `zh-Hans event_${ev}`).toBeTruthy();
    }
    expect(eventName("BeforeToolCall")).toBe(t("wiring.event_PreToolCall"));
    expect(eventName("AfterToolCall")).toBe(t("wiring.event_PostToolCall"));
    expect(eventName("UnknownFutureEvent")).toBe(t("wiring.event_other"));
  });

  it("maps trace and hook stages to human words and eliminates 0s durations", () => {
    for (const stage of ["owner", "policy", "source", "run", "decision", "deliver", "send"] as const) {
      expect(stageName(stage), stage).toBe(t(`wiring.stage_${stage}`));
      expect(stageName(stage), stage).not.toBe(stage);
    }
    expect(stageName("gate")).toBe(t("wiring.mode_gate"));
    expect(stageName("observe")).toBe(t("wiring.mode_observe"));
    expect(stageName("pre_tool")).toBe(t("wiring.event_PreToolCall"));
    expect(stageName("post_tool")).toBe(t("wiring.event_PostToolCall"));
    expect(stageName("after_tool")).toBe(t("wiring.event_PostToolCall"));
    expect(stageName("")).toBe("—");
    expect(stageName("future_stage")).toBe("future_stage");

    expect(traceDuration(undefined)).toBe("");
    expect(traceDuration(0)).toBe("");
    expect(traceDuration(-10)).toBe("");
    expect(traceDuration(4)).toBe("4 ms");
    expect(traceDuration(12)).toBe("12 ms");
    expect(traceDuration(999)).toBe("999 ms");
    expect(traceDuration(1000)).toBe(duration(1000));
    expect(traceDuration(4200)).toBe(duration(4200));
  });
});

describe("TraceTab details", () => {
  it("shows human event/stage names, drops 0s noise and keeps offline computer links", async () => {
    const trace = sample<WiringTrace>("wiring_trace");
    trace.items.push({
      seq: 4, at: trace.items[0].at, domain: "hook", event: "A2ASend", plane: "manager",
      stage: "pre_tool", rule_id: "guard-a2a", duration_ms: 0, outcome: "denied",
    });
    vi.mocked(readWiringTrace).mockResolvedValue(trace);

    await act(async () => root.render(<TraceTab turn={0} />));

    // Offline node link from W3-WIRE-A stays clickable to /machines/<id>
    const link = $<HTMLAnchorElement>("[data-wiring-coverage] a")!;
    expect([link.textContent, link.getAttribute("href")]).toEqual(["laptop", "/machines/m_laptop"]);

    // Seq 1 has PreToolCall + stage "run" + duration_ms 12 -> human words + "12 ms" (no raw enum, no 0s/0秒)
    await click(rowButton("t1"));
    const t1 = $('[data-wiring-row="t1"]')!.textContent!;
    expect(t1).toContain(t("wiring.event_PreToolCall"));
    expect(t1).toContain(t("wiring.stage_run"));
    expect(t1).toContain("12 ms");
    expect(t1).not.toContain("PreToolCall");
    expect(t1).not.toContain(duration(0));

    // Seq 4 has A2ASend + stage "pre_tool" + duration_ms 0 -> duration row omitted completely
    await click(rowButton("t4"));
    const t4 = $('[data-wiring-row="t4"]')!.textContent!;
    expect(t4).toContain(t("wiring.event_A2ASend"));
    expect(t4).toContain(t("wiring.event_PreToolCall"));
    expect(t4).not.toContain("pre_tool");
    expect(t4).not.toContain(t("wiring.detail_duration"));
    expect(t4).not.toContain(duration(0));

    // Seq 2 has duration_ms 4200 -> formatted via duration(4200)
    await click(rowButton("t2"));
    const t2 = $('[data-wiring-row="t2"]')!.textContent!;
    expect(t2).toContain(t("wiring.stage_policy"));
    expect(t2).toContain(duration(4200));
  });
});

describe("HooksTab recessed dry-run", () => {
  it("renders DryRun in a recessed bg-inset shadow-hairline well with smooth Collapse verdict and zero scale", async () => {
    const hooks = sample<Wiring>("wiring_hooks");
    hooks.hooks = { phase: "all", phase_counts: { all: 8, tools: 4, a2a: 2, inbox: 1, session: 1 } };
    hooks.list.items!.push({
      ...hooks.list.items![0], id: "h_a2a", rule_id: "guard-a2a", title: "guard-a2a", event: "A2ASend", summary: "",
    });
    vi.mocked(readWiring).mockResolvedValue(hooks);
    vi.mocked(dryRunWiring).mockResolvedValue(sample<WiringDryRun>("wiring_dry_run"));

    const onOpenTab = vi.fn();
    await act(async () => root.render(<HooksTab turn={0} onHeader={() => {}} onOpenTab={onOpenTab} />));

    expect($('[data-wiring-row="h_a2a"]')!.textContent).toContain(t("wiring.event_A2ASend"));
    await click(rowButton(hooks.list.items![0].id));
    const form = $("[data-wiring-dry-run]")!;
    expect(form.className).toContain("bg-inset");
    expect(form.className).toContain("shadow-hairline");
    expect(form.className).not.toContain("border-line");
    expect(form.className).not.toContain("scale");

    await click(form.querySelector('button[type="submit"]'));
    expect($("[data-wiring-verdict]")!.textContent).toBeTruthy();

    // A2A phase external link has hover:underline
    const a2aBtn = [...host.querySelectorAll("button")].find((b) => b.textContent?.startsWith(t("wiring.phase_a2a")))!;
    await click(a2aBtn);
    const extBtn = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(t("wiring.external_link")))!;
    expect(extBtn.className).toContain("hover:underline");
  });
});

describe("InboxTab 24h rhythm bar and recessed runs", () => {
  it("renders responsive 24h flow metrics and recessed non-empty runs", async () => {
    await act(async () => root.render(<InboxTab turn={0} onHeader={() => {}} />));

    const flowLink = $<HTMLAnchorElement>("[data-wiring-flow] a")!;
    expect(flowLink.className).toContain("hover:underline");

    const metrics = $("[data-wiring-flow-metrics]")!;
    expect(metrics.className).toContain("grid-cols-2");
    expect(metrics.className).toContain("sm:grid-cols-3");
    expect(metrics.className).toContain("bg-inset");
    expect(metrics.className).toContain("shadow-hairline");
    expect(metrics.querySelectorAll("li")).toHaveLength(6);
    expect(metrics.textContent).toContain(t("wiring.flow_attention", { count: 1 }));

    const firstFlow = sample<Wiring>("wiring_inbox").inbox!.flows[0];
    await click(rowButton(firstFlow.id));
    const runs = $("[data-wiring-runs]")!;
    expect(runs.className).toContain("bg-inset");
    expect(runs.className).toContain("shadow-hairline");
    expect(runs.querySelectorAll("li")).toHaveLength(1);
  });

  it("omits empty recessed runs container when a rule has no recent deliveries", async () => {
    vi.mocked(readWiringBrick).mockResolvedValue({ ...sample<WiringBrick>("wiring_brick_flow"), flow: { runs: [] } });
    await act(async () => root.render(<InboxTab turn={0} onHeader={() => {}} />));
    const firstFlow = sample<Wiring>("wiring_inbox").inbox!.flows[0];
    await click(rowButton(firstFlow.id));
    expect($("[data-wiring-runs]")).toBeNull();
  });
});
