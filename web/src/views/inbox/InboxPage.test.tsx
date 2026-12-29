// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { resetState, set } from "../../lib/store-state";
import type { InboxDeliverySummary, InboxViewItem } from "../../lib/types";

const lib = vi.hoisted(() => ({ list: vi.fn(), open: vi.fn(), mark: vi.fn(), task: vi.fn(), deliver: vi.fn(), retry: vi.fn(), link: vi.fn(), toast: vi.fn() }));
vi.mock("../../lib/inbox-view", async (importActual) => ({
  ...(await importActual<typeof import("../../lib/inbox-view")>()),
  listInbox: lib.list, openInboxItem: lib.open, markInboxItem: lib.mark, deliverInboxItem: lib.deliver, retryInboxRun: lib.retry,
}));
vi.mock("../../lib/peer-a2a", async (importActual) => ({ ...(await importActual<typeof import("../../lib/peer-a2a")>()), getA2ATask: lib.task }));
vi.mock("../../lib/links", async (importActual) => ({ ...(await importActual<typeof import("../../lib/links")>()), openLink: lib.link }));
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: lib.toast }));

import { InboxPage } from "./InboxPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function item(over: Partial<InboxViewItem>): InboxViewItem {
  return { id: "http:a", source: "chat-bridge", adapter_id: "chat-bridge", conversation: "发布群", sender: "Alice",
    title: "请看一下发布单", preview: "prod 发布单等你确认", trust_level: "external_untrusted",
    started_at: "2026-12-10T04:00:00Z", updated_at: "2026-12-10T04:00:00Z", ...over };
}

function delivery(over: Partial<InboxDeliverySummary>): InboxDeliverySummary {
  return { rule_id: "builtin/owner-send", item_id: "http:a", version: "v1", state: "delivered", run_id: "inbox-run-1",
    not_before: "2026-12-10T04:00:00Z", created_at: "2026-12-10T04:00:00Z", ...over };
}

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
  resetState();
  history.replaceState(null, "", "/");
});

async function render() {
  await act(async () => root.render(<InboxPage />));
}

const click = async (el: Element | null | undefined) => act(async () => (el as HTMLElement).click());
const byText = (scope: ParentNode, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === text);
const row = (id: string) => host.querySelector<HTMLElement>(`[data-inbox-id="${id}"]`)!;
const strip = (id: string) => row(id).querySelector<HTMLElement>("[data-inbox-strip]");
const menuItems = () => [...document.querySelectorAll('[role="menu"] [role="menuitem"]')];
// a row's words, without the icon and the letter that are drawn beside them
const labelOf = (el: Element) => [...el.children].filter((child) => !child.hasAttribute("aria-hidden")).map((child) => child.textContent).join("");
const menuLabels = () => menuItems().map(labelOf);
const menuItem = (label: string) => menuItems().find((el) => labelOf(el) === label);
async function openMenu(id: string) {
  await click(row(id).querySelector("[data-row-menu]"));
}
async function choose(id: string, label: string) {
  await openMenu(id);
  await click(menuItem(label));
}
const ids = () => [...host.querySelectorAll<HTMLElement>("[data-inbox-id]")].map((el) => el.dataset.inboxId);
const bar = () => host.querySelector<HTMLElement>("[data-inbox-bulk]");
const box = (id: string) => row(id).querySelector<HTMLInputElement>('input[type="checkbox"]')!;
const allBox = () => bar()!.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
const inBar = (text: string) => byText(bar()!, text);
const press = async (key: string, at: Element = document.activeElement!, init: KeyboardEventInit = {}) =>
  act(async () => { at.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, ...init })); });
const four = () => [1, 2, 3, 4].map((n) => item({ id: `http:${n}`, state: "open" }));

describe("the Inbox page", () => {
  it("lists what channels sent, with its source, conversation and sender, and marks outside text as such", async () => {
    lib.list.mockResolvedValue({ items: [item({}), item({ id: "http:b", source: "ci-alerts", conversation: undefined, trust_level: undefined })] });
    await render();
    expect(host.querySelector("h1")?.textContent).toBe("收件箱");
    expect(lib.list).toHaveBeenCalledWith("open", undefined);
    expect(row("http:a").textContent).toContain("chat-bridge · 在「发布群」 · Alice");
    expect(row("http:a").textContent).toContain("外部");
    expect(row("http:b").textContent).not.toContain("外部");
    expect(host.querySelector('[role=combobox][aria-label="来源"]')).not.toBeNull();
  });

  it("files an item from its menu, with Undo, and keeps no button row under it", async () => {
    lib.list.mockResolvedValue({ items: [item({ state: "open", deep_link: "https://example.com/m/1" })] });
    lib.mark.mockResolvedValue(item({ state: "handled" }));
    await render();
    expect(byText(row("http:a"), "归档")).toBeUndefined();
    await openMenu("http:a");
    expect(menuLabels()).toEqual(["交给主对话", "标记已处理", "归档", "打开原消息"]);
    await click(menuItem("打开原消息"));
    expect(lib.link).toHaveBeenLastCalledWith("https://example.com/m/1", "请看一下发布单");
    await choose("http:a", "标记已处理");
    expect(lib.mark).toHaveBeenLastCalledWith("http:a", "handled");
    await choose("http:a", "归档");
    expect(lib.mark).toHaveBeenLastCalledWith("http:a", "archived");
    const [text, tone, undo] = lib.toast.mock.calls.at(-1)!;
    expect([text, tone, undo.label]).toEqual(["已归档", "ok", "撤销"]);
    await act(async () => undo.run());
    expect(lib.mark).toHaveBeenLastCalledWith("http:a", "open");
  });

  it("switches between the four tabs, each with its count, by click and by arrow keys", async () => {
    lib.list.mockResolvedValue({ items: [], counts: { open: 0, handled: 2, archived: 1, all: 3 } });
    await render();
    expect(host.textContent).toContain("收件箱里没有待处理的消息");
    const tab = (id: string) => host.querySelector<HTMLElement>(`[data-inbox-tab="${id}"]`)!;
    expect([tab("open"), tab("handled"), tab("archived"), tab("all")].map((t) => t.textContent)).toEqual(["待处理0", "已处理2", "已归档1", "全部3"]);
    await click(tab("handled"));
    expect(lib.list).toHaveBeenLastCalledWith("handled", undefined);
    await act(async () => { tab("handled").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true })); });
    expect(lib.list).toHaveBeenLastCalledWith("archived", undefined);
    expect(tab("archived").getAttribute("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(tab("archived"));
    await act(async () => { tab("archived").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true })); });
    expect(lib.list).toHaveBeenLastCalledWith("handled", undefined);
  });

  it("never shows one tab's messages under another that did not load", async () => {
    lib.list.mockResolvedValueOnce({ items: [item({})], counts: { open: 1, handled: 1, archived: 0, all: 2 } });
    await render();
    expect(row("http:a")).not.toBeNull();
    lib.list.mockRejectedValue(new Error("503"));
    await click(host.querySelector('[data-inbox-tab="handled"]'));
    expect(host.querySelector("[data-inbox-id]")).toBeNull();
    expect(host.textContent).toContain("收件箱没能打开");
    // a refresh of the same tab that fails keeps what it showed
    lib.list.mockResolvedValueOnce({ items: [item({ id: "http:h", state: "handled" })] });
    await click(byText(host, t("inbox.try_again")));
    expect(row("http:h")).not.toBeNull();
    lib.list.mockRejectedValueOnce(new Error("503"));
    await act(async () => { window.dispatchEvent(new Event("focus")); });
    expect(row("http:h")).not.toBeNull();
    expect(host.textContent).toContain("收件箱没能打开");
  });

  it("opens a message in place only when there is more to read, one request at a time", async () => {
    let answer!: (value: unknown) => void;
    lib.open.mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
    lib.list.mockResolvedValue({ items: [item({ title: "OK", preview: "OK" }), item({ id: "http:b", title: "Weekly report", preview: "Weekly report: all green, see the details…", more: true })] });
    await render();
    // the preview that only repeats the title is not said twice, and there is nothing to open
    expect(row("http:a").querySelector("[data-inbox-body]")?.textContent).toBe("OK");
    expect(row("http:a").querySelector("[aria-expanded]:not([data-row-menu])")).toBeNull();
    const body = () => row("http:b").querySelector("[data-inbox-body]")!;
    const toggle = () => body().querySelector("button[aria-expanded]")!;
    expect(body().querySelector("p")?.textContent).toBe(": all green, see the details…");
    await click(body().querySelector("p"));
    await click(toggle());
    expect(lib.open).toHaveBeenCalledTimes(1);
    expect(toggle().getAttribute("aria-busy")).toBe("true");
    await act(async () => answer({ content: "Weekly report: all green.\nNothing to do." }));
    expect(body().querySelector("p")?.textContent).toBe("Weekly report: all green.\nNothing to do.");
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    await click(toggle());
    expect(toggle().getAttribute("aria-expanded")).toBe("false");
    expect(lib.open).toHaveBeenCalledTimes(1);
  });

  it("shows whom an item addresses, how it was handled and what it led to", async () => {
    lib.list.mockResolvedValue({ items: [
      item({ id: "http:h", state: "handled", addressed_to: "both", handled_by: "assistant", triage_note: "已回复：今晚发布",
        linked_a2a_task_id: "xa2a_1", linked_todo_id: "todo_7", done_at: "2026-12-10T05:00:00Z" }),
      item({ id: "http:p", state: "handled", addressed_to: "assistant", handled_by: "peer:helper", triage_note: "已在群里提醒" }),
      item({ id: "http:c", state: "open", addressed_to: "cc" }),
      item({ id: "http:o", state: "open", addressed_to: "owner" }),
    ] });
    lib.task.mockResolvedValue({ task_id: "xa2a_1", peer_id: "helper", state: "completed", summary: "已在群里回复", events: [] });
    lib.mark.mockResolvedValue(item({ state: "open" }));
    await render();
    expect(row("http:h").querySelector("[data-addressed-to]")?.textContent).toBe("@我 · @分身");
    // under a tab for one state no item repeats it
    expect(row("http:h").querySelector("[data-state]")).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-inbox-tab="all"]')!.click());
    expect(row("http:h").querySelector("[data-state]")?.textContent).toBe("已处理");
    expect(row("http:h").querySelector("[data-triage-note]")?.textContent).toBe("秘书已处理 · 已回复：今晚发布");
    expect(row("http:p").querySelector("[data-triage-note]")?.textContent).toBe("外部协作 helper 已处理 · 已在群里提醒");
    expect(row("http:p").querySelector("[data-addressed-to]")?.textContent).toBe("@分身");
    expect(row("http:c").querySelector("[data-addressed-to]")?.textContent).toBe("抄送");
    expect(row("http:o").querySelector("[data-addressed-to]")?.textContent).toBe("@我");
    expect(strip("http:o")).toBeNull();
    expect(row("http:h").querySelector('[data-linked-todo="todo_7"]')?.getAttribute("href")).toBe("/todos?id=todo_7");
    await click(row("http:h").querySelector('[data-linked-task="xa2a_1"]'));
    expect(lib.task).toHaveBeenCalledWith("xa2a_1");
    const detail = row("http:h").querySelector('[data-task-detail="xa2a_1"]')!;
    expect(detail.textContent).toContain("已完成");
    expect(detail.querySelector("a")?.getAttribute("href")).toBe("/todos?view=external&task=xa2a_1");
    expect(detail.textContent).toContain("已在群里回复");
    await openMenu("http:h");
    expect(menuLabels()).not.toContain("标记已处理");
    await click(menuItem("移回待处理"));
    expect(lib.mark).toHaveBeenLastCalledWith("http:h", "open");
  });

  it("reads an item of a manager before triage by whether it was filed", async () => {
    lib.list.mockResolvedValue({ items: [item({ done_at: "2026-12-10T05:00:00Z" })] });
    await render();
    expect(row("http:a").getAttribute("data-inbox-state")).toBe("archived");
  });
});

describe("what became of a message", () => {
  const soon = new Date(Date.now() + 5 * 60_000 - 1000).toISOString();
  const states: [string, Partial<InboxViewItem>, string | null, string?][] = [
    ["refused", { deliveries: [delivery({ state: "failed", error: "还没有可以接收的主对话。", outcome: "还没有可以接收的主对话。" })] }, "failed", "没送到主对话 · 还没有可以接收的主对话。重试"],
    ["failed", { deliveries: [delivery({ state: "failed", error: "rpc: connection closed" })] }, "failed", "没送到主对话重试"],
    ["uncertain", { deliveries: [delivery({ state: "uncertain" })] }, "uncertain", "不确定是否送达重试"],
    ["running", { deliveries: [delivery({ state: "running" })] }, "running", "正在交给主对话…"],
    ["queued", { deliveries: [delivery({ state: "pending" })] }, "running", "正在交给主对话…"],
    ["retrying", { deliveries: [delivery({ state: "pending", error: "offline", not_before: soon })] }, "waiting", "暂时没送到，5分钟后再试"],
    ["scheduled", { deliveries: [delivery({ rule_id: "digest", state: "pending", not_before: soon })] }, "waiting", "计划投递：5分钟后"],
    ["delivered", { deliveries: [delivery({ ref: "session:m1/s1" })] }, "delivered", "已交给主对话查看"],
    ["rule", { deliveries: [delivery({ rule_id: "alerts", outcome: "Saved to the log", ref: "https://example.com/run/1" })] }, "delivered", "Saved to the log查看"],
    ["gate", { state: "archived", deliveries: [delivery({ rule_id: "fold", reason: "gate_archived" })] }, "filed", "已按规则归档"],
    ["quota", { deliveries: [delivery({ rule_id: "builtin/deliver-to-main", state: "skipped", reason: "quota", run_id: undefined })] }, null],
    ["triaged and delivered", { state: "handled", handled_by: "assistant", triage_note: "已处理好", deliveries: [delivery({ ref: "session:m1/s1" })] }, "triage", "秘书已处理 · 已处理好查看"],
    ["failed after triage", { state: "handled", handled_by: "owner", triage_note: "稍后", deliveries: [delivery({ state: "failed" })] }, "failed", "没送到主对话重试"],
  ];

  it.each(states)("says one line for %s", async (_name, over, kind, text) => {
    lib.list.mockResolvedValue({ items: [item(over)] });
    await render();
    expect(row("http:a").querySelectorAll("[data-inbox-strip]")).toHaveLength(kind ? 1 : 0);
    if (!kind) return;
    expect(strip("http:a")?.dataset.inboxStrip).toBe(kind);
    expect(strip("http:a")?.textContent).toBe(text);
  });

  it("keeps the raw error out of the line, under details on the opened row", async () => {
    lib.list.mockResolvedValue({ items: [item({ state: "open", deliveries: [delivery({ state: "uncertain", error: "rpc: connection closed" })] })] });
    lib.open.mockResolvedValue({ content: "全文" });
    await render();
    expect(row("http:a").textContent).not.toContain("rpc:");
    await click(row("http:a").querySelector("[data-inbox-body] button"));
    expect(row("http:a").querySelector("[data-error-detail]")?.textContent).toBe("错误详情：rpc: connection closed");
  });

  it("links to where a delivery went", async () => {
    lib.list.mockResolvedValue({ items: [item({ deliveries: [delivery({ ref: "session:m1/s1" })] })] });
    await render();
    expect(strip("http:a")?.querySelector("a[data-delivery-ref]")?.getAttribute("href")).toBe("/s/m1/s1");
  });

  it("sends an item to the main conversation and offers it no second time", async () => {
    lib.list.mockResolvedValueOnce({ items: [item({ state: "open" })] });
    lib.list.mockResolvedValue({ items: [item({ state: "open", deliveries: [delivery({ state: "running" })] })] });
    lib.deliver.mockResolvedValue(delivery({ state: "pending" }));
    await render();
    await choose("http:a", "交给主对话");
    expect(lib.deliver).toHaveBeenCalledWith("http:a");
    expect(lib.toast).toHaveBeenLastCalledWith("正在交给主对话", "info");
    expect(strip("http:a")?.textContent).toBe("正在交给主对话…");
    await openMenu("http:a");
    expect(menuLabels()).not.toContain("交给主对话");
  });

  it("sends a failed run again, from the line or from the menu", async () => {
    lib.list.mockResolvedValue({ items: [item({ state: "open", deliveries: [delivery({ state: "uncertain", run_id: "inbox-run-9" })] })] });
    lib.retry.mockResolvedValue({ runs: [delivery({ state: "pending", run_id: "inbox-run-9" })] });
    await render();
    await click(byText(strip("http:a")!, "重试"));
    expect(lib.retry).toHaveBeenLastCalledWith("inbox-run-9");
    await openMenu("http:a");
    expect(menuLabels()).not.toContain("交给主对话");
    await click(menuItem("重试"));
    expect(lib.retry).toHaveBeenCalledTimes(2);
  });

  it("offers Send to Main for a push that was only over quota", async () => {
    lib.list.mockResolvedValue({ items: [item({ state: "open", deliveries: [delivery({ rule_id: "builtin/deliver-to-main", state: "skipped", reason: "quota" })] })] });
    await render();
    await openMenu("http:a");
    expect(menuLabels()).toContain("交给主对话");
  });

  it("reads the list again soon while a delivery is under way", async () => {
    vi.useFakeTimers();
    try {
      lib.list.mockResolvedValueOnce({ items: [item({ deliveries: [delivery({ state: "running" })] })] });
      lib.list.mockResolvedValue({ items: [item({ deliveries: [delivery({})] })] });
      await render();
      expect(lib.list).toHaveBeenCalledTimes(1);
      await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
      expect(lib.list).toHaveBeenCalledTimes(2);
      expect(strip("http:a")?.textContent).toContain("已交给主对话");
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
      expect(lib.list).toHaveBeenCalledTimes(2);
    } finally { vi.useRealTimers(); }
  });
});

describe("marking several at once", () => {
  it("is offered on the open tab from four rows on, and Done, Esc or another tab ends it", async () => {
    lib.list.mockImplementation(async (filter: string) => ({ items: filter === "open" ? four() : [1, 2, 3, 4].map((n) => item({ id: `http:${n}`, state: "handled" })) }));
    await render();
    expect(host.querySelector('[data-inbox-bulk], input[type="checkbox"]')).toBeNull();
    const toggle = byText(host, "多选")!;
    await click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(toggle.textContent).toBe("完成");
    expect(box("http:1").getAttribute("aria-label")).toBe("选择“请看一下发布单”");
    expect(bar()!.textContent).toBe("全选 4 条全部标记已处理全部归档");
    await click(toggle);
    expect(bar()).toBeNull();
    expect(host.querySelector('input[type="checkbox"]')).toBeNull();

    await click(toggle);
    await press("Escape", document.body);
    expect(bar()).toBeNull();

    await click(toggle);
    await click(box("http:2"));
    await click(host.querySelector('[data-inbox-tab="handled"]'));
    expect(bar()).toBeNull();
    expect(byText(host, "多选")).toBeUndefined();
    await click(host.querySelector('[data-inbox-tab="open"]'));
    expect(bar()).toBeNull();
  });

  it("does not come back by itself once the list has emptied", async () => {
    vi.useFakeTimers();
    try {
      lib.list.mockResolvedValueOnce({ items: four() });
      lib.list.mockResolvedValue({ items: [] });
      await render();
      await click(byText(host, "多选"));
      await click(host.querySelector('button[aria-label="刷新"]'));
      expect(ids()).toEqual([]);
      lib.list.mockResolvedValue({ items: four() });
      await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
      expect(ids()).toHaveLength(4);
      expect(bar()).toBeNull();
    } finally { vi.useRealTimers(); }
  });

  it("is not offered for three rows", async () => {
    lib.list.mockResolvedValue({ items: four().slice(0, 3) });
    await render();
    expect(byText(host, "多选")).toBeUndefined();
  });

  it("marks every shown row when none is ticked, and Undo moves them all back", async () => {
    lib.list.mockResolvedValueOnce({ items: four() });
    lib.list.mockResolvedValue({ items: [] });
    lib.mark.mockImplementation(async (id: string, state: string) => ({ ...item({ id }), state, content: "" }));
    await render();
    await click(byText(host, "多选"));
    await click(inBar("全部标记已处理"));
    expect(lib.mark.mock.calls).toEqual([["http:1", "handled"], ["http:2", "handled"], ["http:3", "handled"], ["http:4", "handled"]]);
    expect(bar()).toBeNull();
    expect(ids()).toEqual([]);
    const [text, tone, undo] = lib.toast.mock.calls.at(-1)!;
    expect([text, tone, undo.label]).toEqual(["4 条已标记为已处理", "ok", "撤销"]);
    lib.mark.mockClear();
    lib.list.mockResolvedValue({ items: four() });
    await act(async () => undo.run());
    expect(lib.mark.mock.calls).toEqual([["http:1", "open"], ["http:2", "open"], ["http:3", "open"], ["http:4", "open"]]);
    expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
  });

  it("marks the ticked rows alone, with the select-all box for the rest", async () => {
    lib.list.mockResolvedValueOnce({ items: four() });
    lib.list.mockResolvedValue({ items: four().slice(1, 3) });
    lib.mark.mockImplementation(async (id: string, state: string) => ({ ...item({ id }), state, content: "" }));
    await render();
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await click(box("http:4"));
    expect(bar()!.textContent).toBe("已选 2 条标记已处理归档");
    expect([allBox().checked, allBox().indeterminate]).toEqual([false, true]);
    await click(allBox());
    expect(bar()!.textContent).toBe("已选 4 条标记已处理归档");
    await click(allBox());
    expect(bar()!.textContent).toBe("全选 4 条全部标记已处理全部归档");
    await click(box("http:1"));
    await click(box("http:4"));
    await click(inBar("归档"));
    expect(lib.mark.mock.calls).toEqual([["http:1", "archived"], ["http:4", "archived"]]);
    expect(lib.toast.mock.calls.at(-1)![0]).toBe("2 条已归档");
    expect(bar()).toBeNull();
    expect(ids()).toEqual(["http:2", "http:3"]);
  });

  it("says what was refused, keeps only those ticked, and does not read the list again under them", async () => {
    lib.list.mockResolvedValueOnce({ items: four() });
    lib.list.mockResolvedValue({ items: [] });
    lib.mark.mockImplementation(async (id: string, state: string) => {
      if (id === "http:2" && state === "archived") throw new Error("那台电脑离线了");
      return { ...item({ id }), state, content: "" };
    });
    await render();
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await click(box("http:2"));
    await click(inBar("归档"));
    expect(lib.toast.mock.calls.map((call) => call[0])).toEqual(["1 条没能更新：那台电脑离线了", "1 条已归档"]);
    expect(ids()).toEqual(["http:2", "http:3", "http:4"]);
    expect(box("http:2").checked).toBe(true);
    expect(bar()!.textContent).toBe("已选 1 条标记已处理归档");
    // Undo brings the row back without its tick
    await act(async () => lib.toast.mock.calls.at(-1)![2].run());
    expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
    expect([1, 2, 3, 4].map((n) => box(`http:${n}`).checked)).toEqual([false, true, false, false]);
  });

  it("drops a row's tick once the row is dealt with on its own", async () => {
    lib.list.mockResolvedValue({ items: four() });
    lib.mark.mockImplementation(async (id: string, state: string) => ({ ...item({ id }), state, content: "" }));
    await render();
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await click(box("http:2"));
    await choose("http:1", "归档");
    expect(bar()!.textContent).toBe("已选 1 条标记已处理归档");
    await act(async () => lib.toast.mock.calls.at(-1)![2].run());
    expect([box("http:1").checked, box("http:2").checked]).toEqual([false, true]);
  });

  it("holds the list still while rows are picked", async () => {
    vi.useFakeTimers();
    try {
      lib.list.mockResolvedValue({ items: four() });
      await render();
      await click(byText(host, "多选"));
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000); window.dispatchEvent(new Event("focus")); });
      expect(lib.list).toHaveBeenCalledTimes(1);
      await click(byText(host, "完成"));
      await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
      expect(lib.list).toHaveBeenCalledTimes(2);
    } finally { vi.useRealTimers(); }
  });
});

describe("where the keyboard goes when picking ends", () => {
  const menuButton = (id: string) => row(id).querySelector<HTMLButtonElement>("[data-row-menu]")!;
  const tab = () => host.querySelector('[data-inbox-tab][aria-selected="true"]');
  const five = () => [1, 2, 3, 4, 5].map((n) => item({ id: `http:${n}`, state: "open" }));
  /** A key press on a bar button or a tick box starts with the keyboard on it. */
  const keyClick = async (el: HTMLElement) => act(async () => { el.focus(); el.click(); });
  beforeEach(() => {
    lib.mark.mockImplementation(async (id: string, state: string) => ({ ...item({ id }), state, content: "" }));
  });

  it("is the button after Escape from the bar, and the row's menu after Escape from its tick box", async () => {
    lib.list.mockResolvedValue({ items: four() });
    await render();
    const toggle = byText(host, "多选")!;
    await click(toggle);
    inBar("全部归档")!.focus();
    await press("Escape");
    expect(bar()).toBeNull();
    expect(document.activeElement).toBe(toggle);

    await click(toggle);
    box("http:3").focus();
    await press("Escape");
    expect(bar()).toBeNull();
    expect(document.activeElement).toBe(menuButton("http:3"));
  });

  it("is the first row that is left when fewer than four are, and the button leaves", async () => {
    lib.list.mockResolvedValueOnce({ items: four() });
    lib.list.mockResolvedValue({ items: four().slice(1) });
    await render();
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await keyClick(inBar("归档")!);
    expect(byText(host, "多选")).toBeUndefined();
    expect(document.activeElement).toBe(menuButton("http:2"));
  });

  it("is the button while four rows or more are left, and the tab when none is", async () => {
    lib.list.mockResolvedValueOnce({ items: five() });
    lib.list.mockResolvedValue({ items: five().slice(1) });
    await render();
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await keyClick(inBar("归档")!);
    expect(document.activeElement).toBe(byText(host, "多选"));

    lib.list.mockResolvedValue({ items: [] });
    await click(byText(host, "多选"));
    await keyClick(inBar("全部归档")!);
    expect(ids()).toEqual([]);
    expect(document.activeElement).toBe(tab());
  });

  it("is a row when Done is pressed with fewer than four left", async () => {
    lib.list.mockResolvedValue({ items: four() });
    await render();
    await click(byText(host, "多选"));
    await choose("http:1", "归档");
    const done = byText(host, "完成")!;
    await keyClick(done);
    expect(byText(host, "多选")).toBeUndefined();
    expect(document.activeElement).toBe(menuButton("http:2"));
  });
});

describe("the e key", () => {
  const menuButton = (id: string) => row(id).querySelector<HTMLButtonElement>("[data-row-menu]")!;

  it("marks the row the keyboard is at handled and goes on to the next", async () => {
    lib.list.mockResolvedValueOnce({ items: four() });
    lib.list.mockResolvedValue({ items: four().slice(1) });
    lib.mark.mockResolvedValue(item({ id: "http:1", state: "handled" }));
    await render();
    menuButton("http:1").focus();
    await press("e");
    expect(lib.mark.mock.calls).toEqual([["http:1", "handled"]]);
    expect(lib.toast.mock.calls.at(-1)![0]).toBe("已标记为已处理");
    expect(document.activeElement).toBe(menuButton("http:2"));
  });

  it("goes to the tab after the last open row", async () => {
    lib.list.mockResolvedValueOnce({ items: four().slice(0, 1) });
    lib.list.mockResolvedValue({ items: [] });
    lib.mark.mockResolvedValue(item({ id: "http:1", state: "handled" }));
    await render();
    menuButton("http:1").focus();
    await press("e");
    expect(ids()).toEqual([]);
    expect(document.activeElement).toBe(host.querySelector('[data-inbox-tab="open"]'));
  });

  it("is left to an input method, to another handler and to a tick box", async () => {
    lib.list.mockResolvedValue({ items: four() });
    await render();
    await click(byText(host, "多选"));
    menuButton("http:1").focus();
    await press("e", menuButton("http:1"), { isComposing: true });
    const used = new KeyboardEvent("keydown", { key: "e", bubbles: true, cancelable: true });
    used.preventDefault();
    await act(async () => { menuButton("http:1").dispatchEvent(used); });
    await press("e", box("http:1"));
    expect(lib.mark).not.toHaveBeenCalled();
  });

  it("is left alone with a modifier, held down, or on a row that is not open", async () => {
    lib.list.mockResolvedValue({ items: [item({ id: "http:1", state: "open" }), item({ id: "http:2", state: "handled" })] });
    await render();
    menuButton("http:1").focus();
    await press("e", menuButton("http:1"), { metaKey: true });
    await press("e", menuButton("http:1"), { ctrlKey: true });
    await press("E", menuButton("http:1"), { shiftKey: true });
    await press("e", menuButton("http:1"), { repeat: true });
    await press("x", menuButton("http:1"));
    await press("e", menuButton("http:2"));
    expect(lib.mark).not.toHaveBeenCalled();
  });

  it("is named on the menu's row, which the same letter chooses", async () => {
    lib.list.mockResolvedValue({ items: [item({ id: "http:1", state: "open" })] });
    lib.mark.mockResolvedValue(item({ id: "http:1", state: "handled" }));
    await render();
    await openMenu("http:1");
    expect(menuItem("标记已处理")!.getAttribute("aria-keyshortcuts")).toBe("e");
    await press("e", menuButton("http:1"));
    expect(lib.mark.mock.calls).toEqual([["http:1", "handled"]]);
  });
});

describe("the rules over the Inbox", () => {
  const link = () => host.querySelector<HTMLAnchorElement>("[data-inbox-rules]");

  it("are linked from the head, only where the hub serves Capabilities", async () => {
    lib.list.mockResolvedValue({ items: [] });
    await render();
    expect(link()).toBeNull();
    await act(async () => set({ features: ["settings_wiring_v1"] }));
    expect(link()!.textContent).toBe("流转规则 ›");
    expect(link()!.getAttribute("href")).toBe("/settings?tab=wiring&section=inbox");
    await click(link());
    expect(location.pathname + location.search).toBe("/settings?tab=wiring&section=inbox");
  });
});

describe("rows past the first page", () => {
  const page = (from: number) => ({ items: Array.from({ length: 2 }, (_, i) => item({ id: `http:${from + i}` })), next_before: "older" });

  it("stay while the page refreshes by itself, and a late page never lands under another tab", async () => {
    vi.useFakeTimers();
    try {
      lib.list.mockImplementation(async (_filter: string, _source: string | undefined, before?: string) => before ? page(3) : page(1));
      await render();
      await click(byText(host, t("inbox.more")));
      expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000); window.dispatchEvent(new Event("focus")); });
      expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);

      let late!: (value: unknown) => void;
      lib.list.mockImplementation((filter: string, _source: string | undefined, before?: string) => before ? new Promise((resolve) => { late = resolve; }) : Promise.resolve(filter === "handled" ? { items: [item({ id: "http:done" })] } : page(1)));
      await click(byText(host, t("inbox.more")));
      await click(host.querySelector('[data-inbox-tab="handled"]'));
      await act(async () => late(page(5)));
      expect(ids()).toEqual(["http:done"]);
    } finally { vi.useRealTimers(); }
  });

  it("stay when one below the first page is marked: that row leaves its tab, and Undo puts it back", async () => {
    const at = (n: number) => item({ id: `http:${n}`, updated_at: `2026-12-10T04:${String(60 - n).padStart(2, "0")}:00Z` });
    lib.list.mockImplementation(async (_filter: string, _source: string | undefined, before?: string) => before ? { items: [at(3), at(4)], next_before: "older" } : { items: [at(1), at(2)], next_before: "older" });
    lib.mark.mockImplementation(async (_id: string, state: string) => ({ ...at(3), state, content: "" }));
    await render();
    await click(byText(host, t("inbox.more")));
    await choose("http:3", "标记已处理");
    expect(ids()).toEqual(["http:1", "http:2", "http:4"]);
    await act(async () => lib.toast.mock.calls.at(-1)![2].run());
    expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
  });

  it("stay when several are marked at once, and are read again only when none is left", async () => {
    const at = (n: number) => item({ id: `http:${n}`, updated_at: `2026-12-10T04:${String(60 - n).padStart(2, "0")}:00Z` });
    lib.list.mockImplementation(async (_filter: string, _source: string | undefined, before?: string) => before ? { items: [at(3), at(4)], next_before: "older" } : { items: [at(1), at(2)], next_before: "older" });
    lib.mark.mockImplementation(async (id: string, state: string) => ({ ...at(Number(id.split(":")[1])), state, content: "" }));
    await render();
    await click(byText(host, t("inbox.more")));
    await click(byText(host, "多选"));
    await click(box("http:1"));
    await click(box("http:3"));
    await click(inBar("归档"));
    expect(ids()).toEqual(["http:2", "http:4"]);
    await act(async () => lib.toast.mock.calls.at(-1)![2].run());
    expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
    await click(byText(host, "多选"));
    await click(inBar("全部归档"));
    // nothing of what More brought is left: the first page is read again
    expect(ids()).toEqual(["http:1", "http:2"]);
  });

  it("show the tab the owner went on to when a mark is answered after it", async () => {
    let answer!: (value: unknown) => void;
    lib.list.mockImplementation(async (filter: string) => ({ items: [item({ id: filter === "handled" ? "http:done" : "http:1" })] }));
    lib.mark.mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
    await render();
    await choose("http:1", "标记已处理");
    await click(host.querySelector('[data-inbox-tab="handled"]'));
    await act(async () => answer({ ...item({ id: "http:1" }), state: "handled", content: "" }));
    expect(ids()).toEqual(["http:done"]);
  });

  it("are read one by one while a delivery of theirs is under way", async () => {
    vi.useFakeTimers();
    try {
      lib.list.mockImplementation(async (_filter: string, _source: string | undefined, before?: string) => before ? page(3) : page(1));
      lib.deliver.mockResolvedValue(delivery({ item_id: "http:3", state: "pending" }));
      lib.open.mockResolvedValue({ ...item({ id: "http:3", deliveries: [delivery({ item_id: "http:3" })] }), content: "" });
      await render();
      await click(byText(host, t("inbox.more")));
      await choose("http:3", "交给主对话");
      expect(strip("http:3")?.textContent).toContain("正在交给主对话…");
      await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
      expect(lib.open).toHaveBeenCalledWith("http:3");
      expect(strip("http:3")?.textContent).toContain("已交给主对话");
      expect(ids()).toEqual(["http:1", "http:2", "http:3", "http:4"]);
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
      expect([lib.open.mock.calls.length, lib.list.mock.calls.length]).toEqual([1, 2]);
    } finally { vi.useRealTimers(); }
  });
});
