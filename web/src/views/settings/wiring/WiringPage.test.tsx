// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import wire from "../../../../../spec/fixtures/wire/wiring.json";
import { t } from "../../../i18n";
import { prefillPersona } from "../../../lib/outbox";
import { resetState, set } from "../../../lib/store-state";
import { toast } from "../../../lib/toast";
import type { Wiring, WiringBrick, WiringDryRun, WiringRow, WiringTrace } from "../../../lib/types";
import { dryRunWiring, pauseWiring, preflightWiringImport, readWiring, readWiringBrick, readWiringTrace, reloadWiringSource, retryInboxRun, setContribution } from "../../../lib/wiring";
import { WIRING_FEATURE } from "../nav";
import { WiringPage } from "./WiringPage";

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
// jsdom has no ResizeObserver, which the sliding rows watch themselves with
vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });

/** A sample of the wire, as the assistant sends it (spec/fixtures/wire/wiring.json). */
const sample = <T,>(name: string): T => structuredClone((wire as unknown as { name: string; input: T }[]).find((s) => s.name === name)!.input);
const toolsSample = () => sample<Wiring>("wiring_tools");
const hooksSample = () => sample<Wiring>("wiring_hooks");

/** `n` hooks, the first `wanting` of which want a look, paged as the assistant pages them: exceptions first, and ten
 *  to a page past twelve. */
function hooks(n: number, wanting: number, page: number): Wiring {
  const rows: WiringRow[] = Array.from({ length: n }, (_, i) => ({
    id: `h_${i}`, kind: "hook", title: `rule-${String(i).padStart(3, "0")}`, enabled: true, state: i < wanting ? "tripped" : "active",
    partition: i < wanting ? "exception" : "regular", coverage: "partial", event: "PreToolCall", plane: "node", mode: "gate",
    handler: "declarative", action: "ask_owner", pausable: true,
  }) as WiringRow);
  const limit = n <= 12 ? 12 : 10;
  const shown = rows.slice((page - 1) * limit, page * limit);
  const data = hooksSample();
  data.hooks = { ...data.hooks!, phase: "all", phase_counts: { all: n, tools: n } };
  data.list = {
    ...data.list, name: "hooks", counts: { total: n, exceptions: wanting, regular: n - wanting, inactive: 0 },
    page, total_pages: Math.ceil(n / limit), has_more: page * limit < n,
    exceptions: shown.filter((r) => r.partition === "exception"), items: shown.filter((r) => r.partition !== "exception"),
  };
  return data;
}

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  resetState();
  set({ features: [WIRING_FEATURE] });
  history.replaceState(null, "", "/settings?tab=wiring");
  vi.mocked(readWiring).mockImplementation(async (p) => sample<Wiring>(p.section === "inbox" ? "wiring_inbox" : p.section === "hooks" ? "wiring_hooks" : "wiring_tools"));
  vi.mocked(readWiringBrick).mockImplementation(async (id) => {
    if (id.startsWith("h_")) return sample<WiringBrick>("wiring_brick_rule");
    if (id.startsWith("f_")) return sample<WiringBrick>("wiring_brick_flow");
    return { row: toolsSample().tools!.roles[0].server_summaries[0], tools: { items: [{ name: "demo_search", exposure: "lazy", approval: "ask", bytes: 900 }], total: 1, folded_lazy_count: 2, page: 1, total_pages: 1 } } as unknown as WiringBrick;
  });
  vi.mocked(readWiringTrace).mockImplementation(async () => sample<WiringTrace>("wiring_trace"));
  for (const f of [pauseWiring, reloadWiringSource, dryRunWiring, preflightWiringImport, setContribution, retryInboxRun, prefillPersona, toast, readWiring, readWiringBrick, readWiringTrace]) vi.mocked(f).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.useRealTimers();
  host.remove();
  document.body.querySelectorAll("[role=menu]").forEach((m) => m.remove());
});

const onOpenTab = vi.fn();
const mount = async (section?: string) => {
  if (section) history.replaceState(null, "", `/settings?tab=wiring&section=${section}`);
  await act(async () => root.render(<WiringPage onOpenTab={onOpenTab} />));
};
const $ = <E extends Element = HTMLElement>(css: string) => host.querySelector<E>(css);
const all = (css: string) => [...host.querySelectorAll<HTMLElement>(css)];
const button = (text: string) => [...document.querySelectorAll<HTMLElement>("button")].find((b) => b.textContent === text)!;
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
};
const tab = (section: string) => $<HTMLButtonElement>(`[data-wiring-tab="${section}"]`)!;
const rowButton = (id: string) => $<HTMLButtonElement>(`[data-wiring-row="${id}"] button[aria-expanded]`)!;
const switchOf = (id: string) => $<HTMLButtonElement>(`[data-wiring-row="${id}"] [role="switch"]`);
const type = async (input: HTMLInputElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
};

describe("Settings › Capabilities", () => {
  it("says a server without the feature cannot show it, and asks it nothing", async () => {
    set({ features: ["web_push"] });
    await mount();
    expect(host.textContent).toContain(t("wiring.unsupported"));
    expect(readWiring).not.toHaveBeenCalled();
  });

  it("opens on tools: the budget, a row per source, what wants a look and what always holds", async () => {
    await mount();
    expect(readWiring).toHaveBeenCalledWith({ section: "tools", kind: "main", page: 1 }, expect.anything());
    expect(tab("tools").getAttribute("aria-pressed")).toBe("true");
    expect($("[data-wiring-budget]")!.textContent).toContain("7.6 KB");
    expect(all("[data-wiring-tools] [data-wiring-row]")).toHaveLength(3);
    const alerts = all("[data-wiring-alerts] button").map((b) => b.textContent);
    expect(alerts).toEqual(["awaiting_approval", "offline_nodes", "uncertain_inbox"].map((k) => t(`wiring.alert_${k}`, { count: 1 })));
    expect($("[data-wiring-invariants]")!.textContent).toContain(t("wiring.invariant_floor_tools"));
    // an alert goes where it can be seen, and the address says so
    await click(button(t("wiring.alert_uncertain_inbox", { count: 1 })));
    expect(tab("inbox").getAttribute("aria-pressed")).toBe("true");
    expect(location.search).toContain("section=inbox");
  });

  it("opens one source at a time, its tools read-only", async () => {
    await mount();
    const [first, second] = toolsSample().tools!.roles[0].server_summaries;
    await click(rowButton(first.id));
    expect(readWiringBrick).toHaveBeenLastCalledWith(first.id, { kind: "main", include_lazy: undefined, page: 1 }, expect.anything());
    expect($(`[data-wiring-row="${first.id}"]`)!.textContent).toContain("demo_search");
    expect(all("input, textarea, select, [contenteditable=true]")).toEqual([]);
    await click(button(t("wiring.more_lazy", { count: 2 })));
    expect(readWiringBrick).toHaveBeenLastCalledWith(first.id, { kind: "main", include_lazy: "1", page: 1 }, expect.anything());
    await click(rowButton(second.id));
    expect(all('[data-wiring-row] button[aria-expanded="true"]')).toEqual([rowButton(second.id)]);
    await click(button(t("wiring.ask_change")));
    expect(prefillPersona).toHaveBeenCalledOnce();
  });

  it("pauses the one source it may and undoes it from the toast", async () => {
    await mount();
    const [demo, github] = toolsSample().tools!.roles[0].server_summaries;
    expect(switchOf(github.id)).toBeNull();
    await click(switchOf(demo.id));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "source", id: demo.id, paused: true });
    const undo = vi.mocked(toast).mock.calls[0][2] as { run: () => void };
    await act(async () => undo.run());
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "source", id: demo.id, paused: false });
  });

  it.each([
    { n: 5, wanting: 0, rows: 5, filters: false, pages: null },
    { n: 20, wanting: 2, rows: 10, filters: true, pages: 2 },
    { n: 100, wanting: 3, rows: 10, filters: true, pages: 10 },
  ])("shows $n hooks without growing past a page", async ({ n, wanting, rows, filters, pages }) => {
    vi.mocked(readWiring).mockImplementation(async (p) => hooks(n, wanting, Number(p.page ?? 1)));
    await mount("hooks");
    expect(all("[data-wiring-hooks] [data-wiring-row]")).toHaveLength(rows);
    expect($("[data-wiring-hooks] input") !== null).toBe(filters);
    expect($(`[role="group"][aria-label="${t("wiring.phases")}"]`) !== null).toBe(filters);
    if (!pages) return expect($("[data-wiring-pages]")).toBeNull();
    expect($("[data-wiring-pages]")!.textContent).toContain(t("wiring.page_status", { page: 1, pages, count: n }));
    // the ones that want a look stand first, once
    expect(all("[data-wiring-hooks] [data-wiring-row]").slice(0, wanting).map((r) => r.dataset.wiringRow)).toEqual(Array.from({ length: wanting }, (_, i) => `h_${i}`));
    await click(button(t("wiring.next")));
    expect(readWiring).toHaveBeenLastCalledWith({ section: "hooks", phase: "all", q: "", page: 2 }, expect.anything());
    expect($(`[data-wiring-row="h_0"]`)).toBeNull();
  });

  it("holds every hook from the menu and lets go of them from the notice", async () => {
    let held = false;
    vi.mocked(pauseWiring).mockImplementation(async (req) => {
      if (req.target !== "all_hooks") throw new Error("Expected an all-hooks pause request");
      held = req.paused;
      return { target: req.target, paused: req.paused, all_hooks_paused: held };
    });
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      data.alerts.all_hooks_paused = held;
      return data;
    });
    await mount("hooks");
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    await click([...document.querySelectorAll<HTMLElement>("[role=menu] [role^=menuitem]")].find((m) => m.textContent?.includes(t("wiring.pause_all"))));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "all_hooks", paused: true });
    expect($("[data-wiring-paused]")!.textContent).toContain(t("wiring.paused_all"));
    await click(button(t("wiring.resume")));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "all_hooks", paused: false });
  });

  it("switches off only a rule it may, and tries one without running it", async () => {
    await mount("hooks");
    const [file, extension] = hooksSample().list.items!;
    expect(switchOf(file.id)).toBeNull();
    expect(switchOf(extension.id)!.getAttribute("aria-checked")).toBe("false");
    await click(switchOf(extension.id));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "hook", id: extension.id, paused: false });

    await click(rowButton(file.id));
    expect($("[data-wiring-dry-run]")).toBeTruthy();
    vi.mocked(dryRunWiring).mockResolvedValue({ ...sample<WiringDryRun>("wiring_dry_run"), matches: [sample<WiringDryRun>("wiring_dry_run").matches[1]] });
    const [tool, command] = all("[data-wiring-dry-run] input") as HTMLInputElement[];
    await type(tool, "Bash");
    await type(command, "git push");
    await click(button(t("wiring.dry_run")));
    expect(dryRunWiring).toHaveBeenCalledWith({ event: "PreToolCall", rule_id: "ask-before-push", tool_name: "Bash", command: "git push", path: "git push" });
    expect($("[data-wiring-verdict]")!.textContent).toBe(t("wiring.dry_hit", { effect: t("wiring.effect_ask_owner") }));
    await type(command, "git status");
    expect($("[data-wiring-verdict]")).toBeNull();
    expect(host.textContent).toContain(t("wiring.file_rule"));
  });

  it("holds a tripped rule's switch while every hook is paused", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      const rule = data.list.items![0];
      data.alerts.all_hooks_paused = true;
      data.list = { ...data.list, items: [], exceptions: [{ ...rule, state: "tripped", paused: true, pausable: true, partition: "exception" }] };
      return data;
    });
    await mount("hooks");
    expect(switchOf(hooksSample().list.items![0].id)!.disabled).toBe(true);
  });

  it("shows a tripped gate that still refuses as on, lifted by its switch or retried", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      const rule = data.list.items![0];
      data.list = { ...data.list, items: [], exceptions: [{ ...rule, origin: "store", state: "tripped", paused: true, pausable: true, closed: true, partition: "exception" }] };
      return data;
    });
    await mount("hooks");
    const id = hooksSample().list.items![0].id;
    expect(switchOf(id)!.getAttribute("aria-checked")).toBe("true");
    await click(switchOf(id));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "hook", id, paused: true });
    await click(rowButton(id));
    expect(host.textContent).toContain(t("wiring.tripped_closed"));
    await click(button(t("wiring.untrip")));
    expect(pauseWiring).toHaveBeenLastCalledWith({ target: "hook", id, paused: false });
  });

  it("says what the record cannot hold before its rows, and pages back on request", async () => {
    await mount("trace");
    const coverage = $("[data-wiring-coverage]")!.textContent!;
    expect(coverage).toContain("laptop");
    expect(coverage).toContain(t("wiring.coverage_receipts", { days: 30 }));
    expect(coverage).toContain(t("wiring.coverage_unobserved"));
    expect(all("[data-wiring-trace] [data-wiring-row]")).toHaveLength(3);
    await click(rowButton("t1"));
    await click(button(t("wiring.ask_trace")));
    expect(prefillPersona).toHaveBeenCalledOnce();

    const first = sample<WiringTrace>("wiring_trace");
    first.next_cursor = "older";
    first.coverage.ring_wrapped = true;
    const second = sample<WiringTrace>("wiring_trace");
    second.items = [
      { seq: 0, at: first.items[0].at, domain: "inbox", event: "InboxDelivery", plane: "manager", stage: "deliver", rule_id: "builtin/deliver-to-main", outcome: "delivered" },
      { seq: -1, at: first.items[0].at, domain: "a2a", source_id: "a2a_send", event: "AgentMessage", plane: "manager", stage: "send", outcome: "sent" },
      { seq: -2, at: first.items[0].at, domain: "wiring", event: "pause", plane: "manager", stage: "owner", rule_id: "*", outcome: "resumed" },
    ];
    second.coverage.resnapshot_required = true;
    vi.mocked(readWiringTrace).mockImplementation(async (p) => (p.cursor ? second : first));
    await click(button(t("wiring.filter_blocked")));
    expect($("[data-wiring-coverage]")!.textContent).toContain(t("wiring.coverage_wrapped"));
    await click(button(t("wiring.load_older")));
    expect(readWiringTrace).toHaveBeenLastCalledWith({ outcome: "denied,asked,allowed", cursor: "older" });
    expect(all("[data-wiring-trace] [data-wiring-row]")).toHaveLength(6);
    expect(host.textContent).toContain(t("wiring.trace_inbox", { rule: t("wiring.rule_deliver_to_main"), outcome: t("wiring.outcome_delivered") }));
    expect(host.textContent).toContain(t("wiring.trace_call", { tool: t("wiring.tool_a2a_send"), outcome: t("wiring.outcome_sent") }));
    expect(host.textContent).toContain(t("wiring.reset_notice"));
    const reads = vi.mocked(readWiringTrace).mock.calls.length;
    await click(button(t("wiring.show_latest")));
    expect(vi.mocked(readWiringTrace).mock.calls.length).toBe(reads + 1);
    expect(all("[data-wiring-trace] [data-wiring-row]")).toHaveLength(3);
  });

  it("switches a chat channel, and sends an uncertain run again only where the Inbox can", async () => {
    await mount("inbox");
    expect($("[data-wiring-flow]")!.textContent).toContain(t("wiring.flow_received", { count: 5 }));
    const inbox = sample<Wiring>("wiring_inbox").inbox!;
    const chat = inbox.channels!.find((c) => c.class === "chat_plugins")!;
    await click(switchOf(chat.id));
    expect(setContribution).toHaveBeenCalledWith({ extension: "example-chat", point: "channel", id: "example" }, false);
    const uncertain = inbox.flows[0];
    await click(rowButton(uncertain.id));
    await click(button(t("wiring.retry")));
    expect(retryInboxRun).toHaveBeenCalledWith("http-inbox-0011");

    vi.mocked(readWiring).mockImplementation(async () => {
      const data = sample<Wiring>("wiring_inbox");
      data.capabilities.inbox_retry = false;
      return data;
    });
    act(() => root.unmount());
    root = createRoot(host);
    await mount("inbox");
    await click(rowButton(uncertain.id));
    expect(button(t("wiring.retry"))).toBeUndefined();
  });

  it("folds many ways in into one card that still says which want a look, and lists a class on request", async () => {
    vi.mocked(readWiring).mockImplementation(async (p) => {
      const data = sample<Wiring>("wiring_inbox");
      if (p.list === "channels") {
        data.list = { ...data.list, name: "channels", items: data.inbox!.channels!.filter((c) => c.class === p.class) };
        return data;
      }
      data.inbox!.groups = [{ class: "chat_plugins", count: 2 }, { class: "connectors", count: 9, attention: 2 }, { class: "http_push", count: 30 }];
      delete data.inbox!.channels;
      return data;
    });
    await mount("inbox");
    expect(all("[data-wiring-ways]").map((li) => li.dataset.wiringWays)).toEqual(["chat_plugins", "connectors", "http_push"]);
    expect($('[data-wiring-ways="connectors"]')!.textContent).toContain(t("wiring.ways_attention", { count: 2 }));
    expect($('[data-wiring-ways="chat_plugins"]')!.textContent).not.toContain(t("wiring.ways_attention", { count: 2 }));
    await click($('[data-wiring-ways="connectors"] button'));
    expect(readWiring).toHaveBeenLastCalledWith({ section: "inbox", list: "channels", class: "connectors", page: 1 }, expect.anything());
    expect($("[data-wiring-inbox]")!.textContent).toContain("GitHub");
    await click(button(t("wiring.back_to_rules")));
    expect(all("[data-wiring-ways]")).toHaveLength(3);
  });

  it("shows each group's first five rules and the rest on request", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = sample<Wiring>("wiring_inbox");
      const rule = data.inbox!.flows[1];
      data.inbox!.flows = Array.from({ length: 8 }, (_, i) => ({ ...rule, id: `f_${i}`, rule_id: `demo/r${i}`, title: `demo/r${i}` }));
      return data;
    });
    await mount("inbox");
    expect(all("[data-wiring-inbox] li[data-wiring-row^=f_]")).toHaveLength(5);
    await click(button(t("wiring.more_rules", { count: 3 })));
    expect(all("[data-wiring-inbox] li[data-wiring-row^=f_]")).toHaveLength(8);
  });

  it("says how many tools a source has in all, not how many stand on its page", async () => {
    vi.mocked(readWiringBrick).mockImplementation(async () => ({
      row: toolsSample().tools!.roles[0].server_summaries[0],
      tools: { kind: "main", items: [{ name: "demo_search", exposure: "eager", approval: "allow" }], total: 45, folded_lazy_count: 0, page: 1, total_pages: 3 },
    }) as unknown as WiringBrick);
    await mount();
    await click(rowButton(toolsSample().tools!.roles[0].server_summaries[0].id));
    expect($("[data-wiring-pages]")!.textContent).toContain(t("wiring.page_status", { page: 1, pages: 3, count: 45 }));
  });

  it("keeps one rule open across the list and its switched-off fold, which pages and counts its own", async () => {
    vi.mocked(readWiring).mockImplementation(async (p) => {
      const data = hooks(p.status === "inactive" ? 13 : 2, 0, Number(p.page ?? 1));
      data.list.counts = { total: 15, exceptions: 0, regular: 2, inactive: 13 };
      if (p.status === "inactive") data.list.items = data.list.items!.map((r) => ({ ...r, id: `off_${r.id}`, enabled: false, state: "disabled" }));
      return data;
    });
    await mount("hooks");
    await click(rowButton("h_0"));
    await click(button(t("wiring.inactive", { count: 13 })));
    expect(readWiring).toHaveBeenLastCalledWith({ section: "hooks", phase: "all", q: "", status: "inactive", page: 1 }, expect.anything());
    await click(rowButton("off_h_0"));
    expect(all('[data-wiring-row] button[aria-expanded="true"]')).toEqual([rowButton("off_h_0")]);
    // switched off by its definition: nothing to pause, nothing it could match
    expect(switchOf("off_h_0")).toBeNull();
    expect($('[data-wiring-row="off_h_0"] [data-wiring-dry-run]')).toBeNull();
    const fold = $("[data-wiring-folded]")!;
    expect(fold.textContent).toContain(t("wiring.page_status", { page: 1, pages: 2, count: 13 }));
    await click([...fold.querySelectorAll("button")].find((b) => b.textContent === t("wiring.next")));
    expect(readWiring).toHaveBeenLastCalledWith({ section: "hooks", phase: "all", q: "", status: "inactive", page: 2 }, expect.anything());
  });

  it("folds the switched-off ways under a class's list, where they can be switched on again", async () => {
    const chat = sample<Wiring>("wiring_inbox").inbox!.channels!.find((c) => c.class === "chat_plugins")!;
    vi.mocked(readWiring).mockImplementation(async (p) => {
      const data = sample<Wiring>("wiring_inbox");
      if (p.list !== "channels") {
        data.inbox!.groups = [{ class: "chat_plugins", count: 14 }];
        delete data.inbox!.channels;
        return data;
      }
      const off = p.status === "inactive";
      data.list = { ...data.list, name: "channels", counts: { total: 2, exceptions: 0, regular: 1, inactive: 1 }, exceptions: [],
        items: [off ? { ...chat, id: "off", title: "Demo Chat", enabled: false, state: "disabled", partition: "inactive" } : chat] };
      return data;
    });
    await mount("inbox");
    await click($('[data-wiring-ways="chat_plugins"] button'));
    await click(button(t("wiring.inactive", { count: 1 })));
    expect(readWiring).toHaveBeenLastCalledWith({ section: "inbox", list: "channels", class: "chat_plugins", status: "inactive", page: 1 }, expect.anything());
    const reads = vi.mocked(readWiring).mock.calls.length;
    await click(switchOf("off"));
    expect(setContribution).toHaveBeenCalledWith(chat.toggle, true);
    // the list and the fold are both read again
    expect(vi.mocked(readWiring).mock.calls.length).toBe(reads + 2);
  });

  it("keeps a pushing source's own name for the opened rule", async () => {
    await mount("inbox");
    const [, digest] = sample<Wiring>("wiring_inbox").inbox!.flows;
    expect(rowButton(digest.id).textContent).not.toContain("github");
    await click(rowButton(digest.id));
    expect($(`[data-wiring-row="${digest.id}"]`)!.textContent).toContain(`${t("wiring.detail_from")}github`);
  });

  it("stands the brake over the record when the record is opened by its address", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      data.alerts.all_hooks_paused = true;
      return data;
    });
    await mount("trace");
    expect(readWiring).toHaveBeenCalledWith({ section: "hooks", limit: 1 }, expect.anything());
    expect($("[data-wiring-paused]")).toBeTruthy();
    expect($("[data-wiring-invariants]")).toBeTruthy();
    const reads = vi.mocked(readWiring).mock.calls.length;
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    expect(vi.mocked(readWiring).mock.calls.length).toBe(reads);
  });

  it.each([["declarative", "transform_payload", "file"], ["agent", "", "agent"]] as const)("describes the %s inbox handler", async (handler, action, effect) => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      data.list = { ...data.list, exceptions: [], items: [{ ...data.list.items![0], summary: "", event: "InboxReceived", handler, action }] };
      return data;
    });
    vi.mocked(readWiringBrick).mockImplementation(async () => {
      const brick = sample<WiringBrick>("wiring_brick_rule");
      brick.hook = { ...brick.hook!, event: "InboxReceived" };
      return brick;
    });
    await mount("hooks");
    const id = hooksSample().list.items![0].id;
    expect($(`[data-wiring-row="${id}"]`)!.textContent).toContain(t("wiring.sentence", { moment: t("wiring.event_InboxReceived"), effect: t(`wiring.effect_${effect}`) }));
    await click(rowButton(id));
    expect($("[data-wiring-dry-run]")).toBeNull();
  });

  // A row's fold shrinks what is under it, so that stays in the page until the fold has shut: taken out at the press,
  // the row snapped shut and an empty box did the folding.
  it.each([
    { section: "tools", id: toolsSample().tools!.roles[0].server_summaries[0].id, inside: "demo_search" },
    { section: "hooks", id: hooksSample().list.items![0].id, inside: t("wiring.ask_hook") },
    { section: "inbox", id: sample<Wiring>("wiring_inbox").inbox!.flows[0].id, inside: t("wiring.retry") },
    { section: "trace", id: "t1", inside: t("wiring.ask_trace") },
  ])("keeps an opened $section row drawn until it has folded shut, and reads nothing before it opens", async ({ section, id, inside }) => {
    await mount(section);
    const row = () => $(`[data-wiring-row="${id}"]`)!;
    expect(readWiringBrick).not.toHaveBeenCalled();
    expect(row().textContent).not.toContain(inside);
    await click(rowButton(id));
    expect(row().textContent).toContain(inside);
    const reads = vi.mocked(readWiringBrick).mock.calls.length;
    vi.useFakeTimers();
    await click(rowButton(id));
    expect(rowButton(id).getAttribute("aria-expanded")).toBe("false");
    expect(row().textContent).toContain(inside);
    await act(async () => vi.advanceTimersByTime(500));
    expect(row().textContent).not.toContain(inside);
    expect(vi.mocked(readWiringBrick).mock.calls).toHaveLength(reads);
  });

  it("keeps the switched-off rows drawn until their fold has shut", async () => {
    vi.mocked(readWiring).mockImplementation(async (p) => {
      const data = toolsSample();
      data.list.counts = { ...data.list.counts, inactive: 1 };
      const [first] = data.tools!.roles[0].server_summaries;
      if (p.status === "inactive") data.tools!.roles[0].server_summaries = [{ ...first, id: "off_source", enabled: false, state: "disabled", partition: "inactive" }];
      return data;
    });
    await mount();
    const toggle = () => $("[data-wiring-folded] > button")!;
    const reads = () => vi.mocked(readWiring).mock.calls.filter(([p]) => p.status === "inactive").length;
    expect(reads()).toBe(0);
    await click(toggle());
    expect($('[data-wiring-row="off_source"]')).toBeTruthy();
    vi.useFakeTimers();
    await click(toggle());
    expect(toggle().getAttribute("aria-expanded")).toBe("false");
    expect($('[data-wiring-row="off_source"]')).toBeTruthy();
    await act(async () => vi.advanceTimersByTime(500));
    expect($('[data-wiring-row="off_source"]')).toBeNull();
    expect(reads()).toBe(1);
  });

  it("folds the ask bar open and shut", async () => {
    await mount();
    expect($("#wiring-build")).toBeNull();
    await click(button(t("wiring.ask_build")));
    expect(document.activeElement).toBe($("#wiring-build input"));
    vi.useFakeTimers();
    await click(button(t("wiring.ask_build")));
    expect($("#wiring-build")).toBeTruthy();
    await act(async () => vi.advanceTimersByTime(500));
    expect($("#wiring-build")).toBeNull();
  });

  it("lets a tool's chips wrap under its name instead of running off a narrow card", async () => {
    const [source] = toolsSample().tools!.roles[0].server_summaries;
    vi.mocked(readWiringBrick).mockImplementation(async () => ({
      row: source,
      tools: { kind: "main", items: [{ name: "demo_search", exposure: "eager", approval: "ask", floor: true, override: true, overflow: true }], total: 1, folded_lazy_count: 0, page: 1, total_pages: 1 },
    }) as unknown as WiringBrick);
    await mount();
    await click(rowButton(source.id));
    const [name, chips] = [...$(`[data-wiring-row="${source.id}"] ul > li`)!.children] as HTMLElement[];
    expect(chips.children).toHaveLength(5);
    expect(name.className.split(" ")).toEqual(expect.arrayContaining(["min-w-0", "max-w-full", "flex-1", "basis-48"]));
    expect(chips.className.split(" ")).toEqual(expect.arrayContaining(["flex", "max-w-full", "flex-wrap"]));
  });

  const offlineAlert = (count: number) => all("[data-wiring-alerts] :is(a, button)").find((e) => e.textContent === t("wiring.alert_offline_nodes", { count }))!;

  it("names an offline computer by a link to its page, and from the record the alert goes straight there", async () => {
    await mount();
    expect(offlineAlert(1).tagName).toBe("BUTTON");
    await click(offlineAlert(1));
    expect(tab("trace").getAttribute("aria-pressed")).toBe("true");
    const link = $("[data-wiring-coverage] a")!;
    expect([link.textContent, link.getAttribute("href")]).toEqual(["laptop", "/machines/m_laptop"]);
    expect(offlineAlert(1).getAttribute("href")).toBe("/machines/m_laptop");
    await click(link);
    expect(location.pathname).toBe("/machines/m_laptop");
  });

  it("names each of several offline computers on the record, and its alert goes to no single one", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = toolsSample();
      data.exceptions = [{ kind: "offline_nodes", count: 2, links: [{ type: "node", id: "m_laptop" }, { type: "node", id: "m_desk" }] }];
      return data;
    });
    vi.mocked(readWiringTrace).mockImplementation(async () => {
      const page = sample<WiringTrace>("wiring_trace");
      page.coverage.offline_nodes = [{ id: "m_laptop", name: "laptop" }, { id: "m_desk", name: "desk" }];
      return page;
    });
    await mount("trace");
    expect(all("[data-wiring-coverage] a").map((a) => [a.textContent, a.getAttribute("href")])).toEqual([["laptop", "/machines/m_laptop"], ["desk", "/machines/m_desk"]]);
    // the sentences stand apart as they did before the names became links: a Chinese full stop needs no space after it
    const receipts = t("wiring.coverage_receipts", { days: 30 });
    const gap = receipts.endsWith("。") ? "" : " ";
    expect($("[data-wiring-coverage]")!.textContent).toContain([receipts, t("wiring.coverage_offline", { name: "laptop" }), t("wiring.coverage_offline", { name: "desk" })].join(gap));
    expect(offlineAlert(2).tagName).toBe("BUTTON");
  });

  it("reads the header for the record only when no section holds it, or after a brake or a refresh", async () => {
    const headerReads = () => vi.mocked(readWiring).mock.calls.filter(([p]) => p.section === "hooks" && p.limit === 1).length;
    await mount();
    await click(tab("trace"));
    expect(headerReads()).toBe(0);
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    await click([...document.querySelectorAll<HTMLElement>("[role=menu] [role^=menuitem]")].find((m) => m.textContent?.includes(t("wiring.refresh"))));
    expect(headerReads()).toBe(1);
  });

  it("takes one line of what to build to the main conversation", async () => {
    await mount();
    await click(button(t("wiring.ask_build")));
    const field = $<HTMLInputElement>("#wiring-build input")!;
    await type(field, "read my demo tracker");
    await click(button(t("wiring.build_send")));
    expect(prefillPersona).toHaveBeenCalledWith(t("wiring.build_text", { what: "read my demo tracker" }));
  });

  it("gates motion-arrive to active tab switches and reuses the page SWR cache on revisit without flashing a loader", async () => {
    await mount();
    // Initial entry skips motion-arrive so it does not stack with Settings.tsx's outer fade-up.
    expect($("[data-wiring-tools]")!.className).not.toContain("motion-arrive");

    await click(tab("hooks"));
    expect($("[data-wiring-hooks]")!.className).toContain("motion-arrive");
    expect($("[data-wiring-hooks]")!.className).toContain("motion-reduce:animate-none!");

    // Returning to tools with a pending revalidation still shows cached tools immediately with 0 spinner.
    let resolveRevalidate!: (w: Wiring) => void;
    vi.mocked(readWiring).mockImplementationOnce(() => new Promise<Wiring>((r) => { resolveRevalidate = r; }));
    await click(tab("tools"));
    expect($("[data-wiring-tools]")!.className).toContain("motion-arrive");
    expect($("[data-wiring-budget]")!.textContent).toContain("7.6 KB");
    expect($("[data-spinner]")).toBeNull();

    await act(async () => resolveRevalidate(toolsSample()));
    // Refresh clears the page SWR cache so visiting another tab reads fresh data instead of stale cache.
    let resolveFreshHooks!: (w: Wiring) => void;
    vi.mocked(readWiring).mockImplementation((p) => {
      if (p.section === "hooks") return new Promise<Wiring>((r) => { resolveFreshHooks = r; });
      return Promise.resolve(toolsSample());
    });
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    await click([...document.querySelectorAll<HTMLElement>("[role=menu] [role^=menuitem]")].find((m) => m.textContent?.includes(t("wiring.refresh"))));
    await click(tab("hooks"));
    expect($("[data-wiring-hooks]")).toBeNull();
    expect($("[data-spinner]")).toBeNull();
    await act(async () => resolveFreshHooks(hooksSample()));
    expect($("[data-wiring-hooks]")).toBeTruthy();
  });

  it("keeps role budget and rows mounted across role switches, dims only after 150ms, and slides the budget bar via translateX", async () => {
    vi.useFakeTimers();
    let resolveSupervisor!: (w: Wiring) => void;
    const supervisor = toolsSample();
    supervisor.tools!.kind = "supervisor";
    supervisor.tools!.roles[0].kind = "supervisor";
    supervisor.tools!.roles[0].eager_bytes = 3072;
    supervisor.tools!.roles[0].overflow_count = 0;

    await mount();
    const bar = $<HTMLElement>("[data-wiring-budget] [aria-hidden] > div")!;
    expect(bar.style.transitionProperty).toBe("transform, background-color");
    expect(bar.style.transitionTimingFunction).toBe("var(--ease-out-strong)");
    expect(bar.style.transform).toMatch(/^translateX\(/);

    vi.mocked(readWiring).mockImplementationOnce(() => new Promise<Wiring>((r) => { resolveSupervisor = r; }));
    await click(button(t("wiring.kind_supervisor")));

    // Top chip highlights supervisor immediately while budget & rows stay atomically on main (no unmount/spinner).
    expect(button(t("wiring.kind_supervisor")).getAttribute("aria-pressed")).toBe("true");
    expect($("[data-wiring-budget]")!.textContent).toContain(t("wiring.kind_main"));
    expect($("[data-spinner]")).toBeNull();
    const body = $("[data-wiring-tools] [aria-busy]")!;
    expect(body.getAttribute("aria-busy")).toBe("true");
    expect(body.className).not.toContain("opacity-70");

    await act(async () => vi.advanceTimersByTime(160));
    expect(body.className).toContain("opacity-70");

    await act(async () => resolveSupervisor(supervisor));
    expect($("[data-wiring-budget]")!.textContent).toContain(t("wiring.kind_supervisor"));
    expect($("[data-wiring-tools] [aria-busy]")).toBeNull();

    // Switching back to main hits SWR cache immediately with zero aria-busy wait.
    vi.mocked(readWiring).mockImplementationOnce(() => new Promise<Wiring>(() => {}));
    await click(button(t("wiring.kind_main")));
    expect($("[data-wiring-budget]")!.textContent).toContain(t("wiring.kind_main"));
    expect($("[data-wiring-tools] [aria-busy]")).toBeNull();
  });

  it("keeps coverage and rows mounted across trace filter changes and dims only after 150ms", async () => {
    vi.useFakeTimers();
    await mount("trace");
    const filtered = sample<WiringTrace>("wiring_trace");
    filtered.items = [filtered.items[0]];
    let resolveFiltered!: (w: WiringTrace) => void;
    vi.mocked(readWiringTrace).mockImplementationOnce(() => new Promise<WiringTrace>((r) => { resolveFiltered = r; }));

    await click(button(t("wiring.filter_blocked")));
    expect($("[data-wiring-coverage]")).toBeTruthy();
    expect(all("[data-wiring-trace] [data-wiring-row]")).toHaveLength(3);
    expect($("[data-spinner]")).toBeNull();
    const body = $("[data-wiring-trace] [aria-busy]")!;
    expect(body.className).not.toContain("opacity-70");

    await act(async () => vi.advanceTimersByTime(160));
    expect(body.className).toContain("opacity-70");

    await act(async () => resolveFiltered(filtered));
    expect(all("[data-wiring-trace] [data-wiring-row]")).toHaveLength(1);
    expect($("[data-wiring-trace] [aria-busy]")).toBeNull();
  });

  it("holds a slow row at 0fr for 120ms, delays its loader to 160ms, and reveals late tools via inner Collapse", async () => {
    vi.useFakeTimers();
    await mount();
    const [first] = toolsSample().tools!.roles[0].server_summaries;
    let resolveBrick!: (b: WiringBrick) => void;
    vi.mocked(readWiringBrick).mockImplementationOnce(() => new Promise<WiringBrick>((r) => { resolveBrick = r; }));

    await click(rowButton(first.id));
    expect(rowButton(first.id).getAttribute("aria-expanded")).toBe("true");
    const outerGrid = $<HTMLElement>(`[data-wiring-row="${first.id}"] > div:last-child > div`)!;
    expect(outerGrid.style.gridTemplateRows).toBe("0fr");
    expect($(`[data-wiring-row="${first.id}"] [data-spinner]`)).toBeNull();

    // At 120ms the outer fold opens with synchronous facts, still before the 160ms spinner delay.
    await act(async () => vi.advanceTimersByTime(125));
    expect(outerGrid.style.gridTemplateRows).toBe("1fr");
    expect($(`[data-wiring-row="${first.id}"] dl`)).toBeTruthy();
    expect($(`[data-wiring-row="${first.id}"] [data-spinner]`)).toBeNull();

    // Past 160ms the delayed loader appears.
    await act(async () => vi.advanceTimersByTime(45));
    expect($(`[data-wiring-row="${first.id}"] [data-spinner]`)).toBeTruthy();

    // When the slow brick lands at 300ms, the late tool list renders inside its inner Collapse,
    // and the loader unmounts cleanly once its Collapse folds shut (zero lingering spinners).
    await act(async () => resolveBrick({
      row: first,
      tools: { items: [{ name: "demo_search", exposure: "lazy", approval: "ask", bytes: 900 }], total: 1, folded_lazy_count: 0, page: 1, total_pages: 1 },
    } as unknown as WiringBrick));
    expect($(`[data-wiring-row="${first.id}"]`)!.textContent).toContain("demo_search");
    await act(async () => vi.advanceTimersByTime(500));
    expect($(`[data-wiring-row="${first.id}"] [data-spinner]`)).toBeNull();
  });

  it("renders unified attention Notice alerts, responsive tabs, flat filter chips and recessed tool lists", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = toolsSample();
      data.tools!.role_options = [{ kind: "main" }, { kind: "supervisor" }, { kind: "worker" }, { kind: "scheduled" }, { kind: "assistant" }];
      return data;
    });
    await mount();

    // Alerts use the shared attention Notice surface (same grammar as paused_all) with a warning icon and link buttons.
    const alertBar = $("[data-wiring-alerts]")!;
    expect(alertBar.getAttribute("role")).toBe("status");
    expect(alertBar.hasAttribute("data-notice")).toBe(true);
    expect(alertBar.getAttribute("data-notice-tone")).toBe("attention");
    expect(alertBar.querySelector("svg")).toBeTruthy();

    // Segmented tabs adapt padding and typography for 390px viewports while keeping desktop sm: tokens.
    expect(tab("tools").className.split(" ")).toEqual(expect.arrayContaining(["flex-auto", "px-1.5", "text-label", "sm:flex-1", "sm:px-3", "sm:text-meta"]));

    // Role filter chips and more_kinds trigger are flat rounded-chip controls without shadow-btn.
    const activeChip = button(t("wiring.kind_main"));
    expect(activeChip.className.split(" ")).toEqual(expect.arrayContaining(["rounded-chip", "bg-accent-tint", "font-medium", "text-ink"]));
    expect(activeChip.className).not.toContain("shadow-btn");
    expect(activeChip.className).not.toContain("rounded-control");
    const moreBtn = $(`[role="group"][aria-label="${t("wiring.kinds")}"] button[aria-haspopup="menu"]`)!;
    expect(moreBtn.className.split(" ")).toContain("rounded-chip");
    expect(moreBtn.className).not.toContain("shadow-btn");

    // Expanded source tool list steps into a recessed bg-inset well with crisp hairline chips.
    const [first] = toolsSample().tools!.roles[0].server_summaries;
    await click(rowButton(first.id));
    const toolList = $(`[data-wiring-row="${first.id}"] ul`)!;
    expect(toolList.className.split(" ")).toEqual(expect.arrayContaining(["overflow-hidden", "rounded-control", "bg-inset", "shadow-hairline"]));
    expect(toolList.className).not.toContain("border-line");
    const chip = toolList.querySelector("span.rounded-chip")!;
    expect(chip.className.split(" ")).toEqual(expect.arrayContaining(["bg-field", "shadow-hairline"]));
  });

  it("opens the lazy ImportDialog from the More menu and respects capabilities.dry_run", async () => {
    await mount();
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    const importItem = [...document.querySelectorAll<HTMLElement>("[role=menu] [role^=menuitem]")].find((m) => m.textContent?.includes(t("wiring.import_menu")))!;
    expect(importItem).toBeTruthy();
    await click(importItem);
    // Wait for lazy chunk import to resolve inside Suspense.
    await act(async () => { await Promise.resolve(); await Promise.resolve(); });
    const dlg = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dlg).toBeTruthy();
    expect(dlg.textContent).toContain(t("wiring.import_title"));
    // Clean up dialog before checking disabled state.
    await click([...dlg.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === t("wiring.import_cancel")));

    vi.mocked(readWiring).mockImplementation(async () => {
      const data = toolsSample();
      data.capabilities.dry_run = false;
      return data;
    });
    act(() => root.unmount());
    root = createRoot(host);
    await mount();
    await click($(`button[aria-label="${t("wiring.menu")}"]`));
    const disabledItem = [...document.querySelectorAll<HTMLButtonElement>("[role=menu] [role^=menuitem]")].find((m) => m.textContent?.includes(t("wiring.import_menu")))!;
    expect(disabledItem.disabled).toBe(true);
  });

  it("ignores legacy source_error exceptions while keeping row health and other global alerts", async () => {
    // Mixed-version compatibility: an older manager may still emit source_error alongside real alerts.
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = toolsSample();
      data.exceptions = [
        { kind: "awaiting_approval", count: 1, links: [] },
        { kind: "offline_nodes", count: 1, links: [{ type: "node", id: "m_laptop" }] },
        { kind: "uncertain_inbox", count: 1, links: [{ type: "section", id: "inbox" }] },
        { kind: "source_error", count: 2, links: [{ type: "section", id: "tools" }] },
      ];
      return data;
    });
    await mount();
    const alerts = all("[data-wiring-alerts] button").map((b) => b.textContent);
    expect(alerts).toEqual(["awaiting_approval", "offline_nodes", "uncertain_inbox"].map((k) => t(`wiring.alert_${k}`, { count: 1 })));
    expect($("[data-wiring-alerts]")!.textContent).not.toContain("source_error");
    expect($('[data-wiring-row="s_Z2l0aHVi"]')!.textContent).toContain(t("wiring.health_unauthenticated"));

    // When an older manager sends only source_error, the entire top alert banner stays hidden while row status stays visible.
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = toolsSample();
      data.exceptions = [{ kind: "source_error", count: 2, links: [{ type: "section", id: "tools" }] }];
      return data;
    });
    act(() => root.unmount());
    root = createRoot(host);
    await mount();
    expect($("[data-wiring-alerts]")).toBeNull();
    expect($('[data-wiring-row="s_Z2l0aHVi"]')!.textContent).toContain(t("wiring.health_unauthenticated"));
  });
});
