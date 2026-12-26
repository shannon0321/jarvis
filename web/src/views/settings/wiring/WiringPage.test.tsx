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
import { dryRunWiring, pauseWiring, readWiring, readWiringBrick, readWiringTrace, retryInboxRun, setContribution } from "../../../lib/wiring";
import { WIRING_FEATURE } from "../nav";
import { WiringPage } from "./WiringPage";

vi.mock("../../../lib/wiring", () => ({
  readWiring: vi.fn(), readWiringBrick: vi.fn(), readWiringTrace: vi.fn(), pauseWiring: vi.fn(async () => ({})),
  dryRunWiring: vi.fn(), setContribution: vi.fn(async () => ({})), retryInboxRun: vi.fn(async () => ({})),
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
  for (const f of [pauseWiring, dryRunWiring, setContribution, retryInboxRun, prefillPersona, toast, readWiring, readWiringBrick, readWiringTrace]) vi.mocked(f).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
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
    expect(alerts).toEqual(["awaiting_approval", "offline_nodes", "uncertain_inbox", "source_error"].map((k) => t(`wiring.alert_${k}`, { count: 1 })));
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

  it("says what an inbox rule does, with no match check it could not answer", async () => {
    vi.mocked(readWiring).mockImplementation(async () => {
      const data = hooksSample();
      data.list = { ...data.list, exceptions: [], items: [{ ...data.list.items![0], summary: "", event: "InboxReceived", handler: "declarative", action: "transform_payload" }] };
      return data;
    });
    vi.mocked(readWiringBrick).mockImplementation(async () => {
      const brick = sample<WiringBrick>("wiring_brick_rule");
      brick.hook = { ...brick.hook!, event: "InboxReceived" };
      return brick;
    });
    await mount("hooks");
    const id = hooksSample().list.items![0].id;
    expect($(`[data-wiring-row="${id}"]`)!.textContent).toContain(t("wiring.sentence", { moment: t("wiring.event_InboxReceived"), effect: t("wiring.effect_file") }));
    await click(rowButton(id));
    expect($("[data-wiring-dry-run]")).toBeNull();
  });

  it("takes one line of what to build to the main conversation", async () => {
    await mount();
    await click(button(t("wiring.ask_build")));
    const field = $<HTMLInputElement>("#wiring-build input")!;
    await type(field, "read my demo tracker");
    await click(button(t("wiring.build_send")));
    expect(prefillPersona).toHaveBeenCalledWith(t("wiring.build_text", { what: "read my demo tracker" }));
  });
});
