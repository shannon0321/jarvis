// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { InboxViewItem } from "../../lib/types";

const lib = vi.hoisted(() => ({ list: vi.fn(), open: vi.fn(), mark: vi.fn(), task: vi.fn() }));
vi.mock("../../lib/inbox-view", async (importActual) => ({
  ...(await importActual<typeof import("../../lib/inbox-view")>()),
  listInbox: lib.list, openInboxItem: lib.open, markInboxItem: lib.mark,
}));
vi.mock("../../lib/peer-a2a", async (importActual) => ({ ...(await importActual<typeof import("../../lib/peer-a2a")>()), getA2ATask: lib.task }));
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { InboxPage } from "./InboxPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function item(over: Partial<InboxViewItem>): InboxViewItem {
  return { id: "http:a", source: "chat-bridge", adapter_id: "chat-bridge", conversation: "发布群", sender: "Alice",
    title: "请看一下发布单", preview: "prod 发布单等你确认", trust_level: "external_untrusted",
    started_at: "2026-12-10T04:00:00Z", updated_at: "2026-12-10T04:00:00Z", ...over };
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
});

async function render() {
  await act(async () => root.render(<InboxPage />));
}

const click = async (el: Element | null | undefined) => act(async () => (el as HTMLElement).click());
const byText = (scope: ParentNode, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === text);

describe("the Inbox page", () => {
  it("lists what channels sent, with its source, conversation and sender, and marks outside text as such", async () => {
    lib.list.mockResolvedValue({ items: [item({}), item({ id: "http:b", source: "ci-alerts", conversation: undefined, trust_level: undefined })] });
    await render();
    expect(host.querySelector("h1")?.textContent).toBe("收件箱");
    expect(lib.list).toHaveBeenCalledWith("open", undefined);
    const a = host.querySelector('[data-inbox-id="http:a"]')!;
    expect(a.textContent).toContain("chat-bridge · 在「发布群」 · Alice");
    expect(a.textContent).toContain("外部");
    expect(host.querySelector('[data-inbox-id="http:b"]')?.textContent).not.toContain("外部");
    expect(host.querySelector('select[aria-label="来源"]')).not.toBeNull();
  });

  it("marks an item handled or archived", async () => {
    lib.list.mockResolvedValue({ items: [item({ state: "open" })] });
    lib.mark.mockResolvedValue(item({ state: "handled" }));
    await render();
    const row = () => host.querySelector('[data-inbox-id="http:a"]')!;
    await click(byText(row(), "标记已处理"));
    expect(lib.mark).toHaveBeenLastCalledWith("http:a", "handled");
    await click(byText(row(), "归档"));
    expect(lib.mark).toHaveBeenLastCalledWith("http:a", "archived");
  });

  it("switches between the open, handled, archived and all tabs, each with its count", async () => {
    lib.list.mockResolvedValue({ items: [], counts: { open: 0, handled: 2, archived: 1, all: 3 } });
    await render();
    expect(host.textContent).toContain("收件箱里没有待处理的消息");
    const tab = (id: string) => host.querySelector(`[data-inbox-tab="${id}"]`)!;
    expect([tab("open"), tab("handled"), tab("archived"), tab("all")].map((t) => t.textContent)).toEqual(["待处理0", "已处理2", "已归档1", "全部3"]);
    await click(tab("handled"));
    expect(lib.list).toHaveBeenLastCalledWith("handled", undefined);
    await click(tab("archived"));
    expect(lib.list).toHaveBeenLastCalledWith("archived", undefined);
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
    const row = (id: string) => host.querySelector(`[data-inbox-id="${id}"]`)!;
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
    expect(row("http:o").querySelector("[data-triage-note]")).toBeNull();
    expect(row("http:h").querySelector('[data-linked-todo="todo_7"]')?.getAttribute("href")).toBe("/todos?id=todo_7");
    await click(row("http:h").querySelector('[data-linked-task="xa2a_1"]'));
    expect(lib.task).toHaveBeenCalledWith("xa2a_1");
    const detail = row("http:h").querySelector('[data-task-detail="xa2a_1"]')!;
    expect(detail.textContent).toContain("已完成");
    expect(detail.querySelector("a")?.getAttribute("href")).toBe("/todos?view=external&task=xa2a_1");
    expect(detail.textContent).toContain("已在群里回复");
    expect(byText(row("http:h"), "标记已处理")).toBeUndefined();
    await click(byText(row("http:h"), "移回待处理"));
    expect(lib.mark).toHaveBeenLastCalledWith("http:h", "open");
  });

  it("reads an item of a manager before triage by whether it was filed", async () => {
    lib.list.mockResolvedValue({ items: [item({ done_at: "2026-12-10T05:00:00Z" })] });
    await render();
    expect(host.querySelector('[data-inbox-id="http:a"]')?.getAttribute("data-inbox-state")).toBe("archived");
  });
});

describe("rows past the first page", () => {
  const page = (from: number) => ({ items: Array.from({ length: 2 }, (_, i) => item({ id: `http:${from + i}` })), next_before: "older" });
  const ids = () => [...host.querySelectorAll<HTMLElement>("[data-inbox-id]")].map((el) => el.dataset.inboxId);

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
});
