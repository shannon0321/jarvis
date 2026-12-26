// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { A2ATask } from "../../lib/types";
import { ExternalDelegations } from "./ExternalDelegations";
const a2a = vi.hoisted(() => ({ tasks: vi.fn(), cancel: vi.fn(), task: vi.fn(), peers: vi.fn() }));
vi.mock("../../lib/peer-a2a", async (original) => ({
  ...(await original<typeof import("../../lib/peer-a2a")>()),
  listPeers: a2a.peers, listA2ATasks: a2a.tasks, getA2ATask: a2a.task, cancelA2ATask: a2a.cancel,
}));
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const task = (over: Partial<A2ATask>): A2ATask => ({
  task_id: "xa2a_1", idempotency_key: "k", epoch: 1, peer_id: "research", intent: "custom", instruction: "总结三篇论文",
  input: {}, constraints: { autonomous_send: false, allow_broadcast: false }, callback_ref: { kind: "todo", id: "todo_7" },
  origin_kind: "agent", state: "accepted", attempt: 1, created_at: "2026-12-10T08:00:00Z", updated_at: "2026-12-10T08:00:00Z", ...over,
});
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  a2a.tasks.mockResolvedValue({ tasks: [
    task({ binding: "standard-a2a-v1", a2a_state: "TASK_STATE_INPUT_REQUIRED", state: "accepted", artifact_count: 4, skill_hint: "summarize", updated_at: "2026-12-10T10:00:00Z" }),
    task({ task_id: "xa2a_2", peer_id: "helper", state: "accepted", updated_at: "2026-12-10T08:00:00Z" }),
    task({ task_id: "xa2a_3", binding: "standard-a2a-v1", a2a_state: "TASK_STATE_COMPLETED", state: "completed", updated_at: "2026-12-09T08:00:00Z" }),
  ] });
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
});

const render = () => act(async () => root.render(<ExternalDelegations />));
const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === text) as HTMLButtonElement;

describe("external delegations", () => {
  it("reads only external tasks, with cancellation and filters", async () => {
    await render();
    expect(a2a.peers).not.toHaveBeenCalled();
    expect(host.querySelectorAll("[data-a2a-task]")).toHaveLength(3);
    expect(host.querySelector("[data-a2a-projection], [data-a2a-peer]")).toBeNull();
    const row = host.querySelector('[data-a2a-task="xa2a_1"]')!;
    expect(row.querySelector("[data-a2a-v1-state]")?.textContent).toBe("需补充信息");
    a2a.cancel.mockResolvedValue(task({ state: "cancelled" }));
    await act(async () => button(row, "取消委托").click());
    expect(a2a.cancel).toHaveBeenCalledWith("xa2a_1");
    expect(row.textContent).toContain("已取消");
    await act(async () => button(host, "失败或拦截").click());
    expect(a2a.tasks).toHaveBeenLastCalledWith("stopped");
  });
  it("opens a task outside the first page directly", async () => {
    a2a.task.mockResolvedValue(task({ task_id: "xa2a_old" }));
    await act(async () => root.render(<ExternalDelegations focus="xa2a_old" />));
    expect(a2a.task).toHaveBeenCalledWith("xa2a_old");
    expect(a2a.tasks).not.toHaveBeenCalled();
    expect(host.querySelector('[data-a2a-task="xa2a_old"]')).not.toBeNull();
  });

  it("unfolds a delegated task's artifacts, each part drawn by its kind", async () => {
    a2a.task.mockResolvedValue({ ...task({}), events: [], artifacts: [{
      artifact_id: "summary", name: "摘要", updated_at: "", parts: [
        { kind: "text", text: "第一篇：\n  结论可靠" },
        { kind: "data", data: { papers: 3 } },
        { kind: "url", url: "https://files.example.com/summary.pdf" },
        { kind: "url", url: "javascript:alert(1)" },
        { kind: "raw", bytes: 2048 },
      ],
    }] });
    await render();
    const row = host.querySelector('[data-a2a-task="xa2a_1"]')!;
    expect(row.querySelector("[data-a2a-artifact]")).toBeNull();
    const toggle = row.querySelector('[data-testid="a2a-artifacts-toggle"]') as HTMLButtonElement;
    expect(toggle.textContent).toBe("4 个产物");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    await act(async () => toggle.click());
    expect(a2a.task).toHaveBeenCalledWith("xa2a_1");
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    const artifact = row.querySelector('[data-a2a-artifact="summary"]')!;
    expect(artifact.querySelector('[data-a2a-part="text"] p')?.textContent).toBe("第一篇：\n  结论可靠");
    expect(artifact.querySelector('[data-a2a-part="text"] p')?.className).toContain("whitespace-pre-wrap");
    expect(artifact.querySelector('[data-a2a-part="data"] pre')?.textContent).toBe('{\n  "papers": 3\n}');
    const links = artifact.querySelectorAll('[data-a2a-part="url"]');
    expect(links[0].tagName).toBe("A");
    expect(links[0].getAttribute("rel")).toBe("noopener noreferrer");
    expect(links[0].getAttribute("target")).toBe("_blank");
    expect(links[1].tagName).toBe("SPAN");
    expect(artifact.querySelector('[data-a2a-part="raw"]')?.textContent).toBe("2048 字节");
    // the cancel button stays on an active task without artifacts
    expect(button(host.querySelector('[data-a2a-task="xa2a_2"]')!, "取消委托")).toBeDefined();
  });

  it("never shows one tab's tasks under another that did not load", async () => {
    a2a.tasks.mockImplementation(async (filter: string) => {
      if (filter === "all") return { tasks: [task({ task_id: "xa2a_9" })] };
      throw new Error("offline");
    });
    await render();
    expect(host.querySelectorAll("[data-a2a-task]")).toHaveLength(1);
    await act(async () => button(host, "已完成").click());
    expect(host.querySelectorAll("[data-a2a-task]")).toHaveLength(0);
    expect(host.textContent).toContain("暂时无法加载");
    // and the next tab does not open under that tab's error
    a2a.tasks.mockImplementation(() => new Promise(() => {}));
    await act(async () => button(host, "进行中").click());
    expect(host.textContent).not.toContain("暂时无法加载");
  });

  it.each([["another tab", ["进行中"]], ["the same tab opened again", ["进行中", "全部"]]])(
    "finishes reading %s when a cancel is answered meanwhile", async (_name, path) => {
      let cancelled!: (value: unknown) => void;
      let read!: (value: unknown) => void;
      a2a.cancel.mockImplementation(() => new Promise((resolve) => { cancelled = resolve; }));
      await render();
      await act(async () => button(host, "取消委托").click());
      for (const tab of path.slice(0, -1)) await act(async () => button(host, tab).click());
      // the read of the tab the owner ends on is still out when the cancel is answered
      a2a.tasks.mockImplementation(() => new Promise((resolve) => { read = resolve; }));
      await act(async () => button(host, path.at(-1)!).click());
      await act(async () => cancelled(task({ state: "cancelled" })));
      await act(async () => read({ tasks: [task({ task_id: "xa2a_9" })] }));
      expect(host.querySelector('[data-a2a-task="xa2a_9"]')).not.toBeNull();
    });

  it("drops a refresh that was out when the cancel was answered", async () => {
    a2a.cancel.mockResolvedValue(task({ state: "cancelled" }));
    await render();
    let read!: (value: unknown) => void;
    a2a.tasks.mockImplementation(() => new Promise((resolve) => { read = resolve; }));
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="刷新"]')!.click());
    await act(async () => button(host, "取消委托").click());
    await act(async () => read({ tasks: [task({})] }));
    expect(host.querySelector('[data-a2a-task="xa2a_1"]')!.textContent).toContain("已取消");
  });
});
