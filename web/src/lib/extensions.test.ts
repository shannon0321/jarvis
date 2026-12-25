import { expect, it } from "vitest";
import { nodeStatusNote, type NodeStatusSummary } from "./extensions";

it("says an extension's program across its computers, and nothing when it has none there", () => {
  const note = (status: string, counts: Partial<NodeStatusSummary>) =>
    nodeStatusNote({ status, node_status: { total: 2, running: 0, starting: 0, stopped: 0, offline: 0, abnormal: 0, ...counts } });
  expect(note("running", { running: 2 })).toBe("在 2 台机器上运行");
  expect(note("running", { running: 1, abnormal: 1 })).toBe("在 1 台机器上运行 · 1 台机器异常");
  expect(note("running", { total: 3, running: 2, offline: 1 })).toBe("在 2 台机器上运行 · 1 台机器离线");
  expect(note("error", { offline: 1, abnormal: 1 })).toBe("1 台机器异常 · 1 台机器离线");
  expect(note("starting", { total: 1, starting: 1 })).toBe("正在 1 台机器上启动");
  expect(note("stopped", { stopped: 2 })).toBe("2 台机器已停止");
  expect(note("stopped", { total: 1, offline: 1 })).toBe("1 台机器离线"); // never "Stopped on 0"
  expect(note("stopped", { stopped: 1, offline: 1 })).toBe("1 台机器已停止 · 1 台机器离线");
  // without a summary, or in a state it does not speak for, the extension's own status stands
  expect(nodeStatusNote({ status: "stopped" })).toBeNull();
  expect(note("stopped", { total: 0 })).toBeNull();
  expect(note("needs_setup", {})).toBeNull();
});
