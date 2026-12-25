import { afterEach, describe, expect, it, vi } from "vitest";
import { loadLaunchers, LaunchersTimeout, rcFilesOf, runtimeLauncher, syncStateText, type ListedLauncher } from "./launcher-list";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const rc = (name: string, files?: string[], extra: Partial<ListedLauncher> = {}): ListedLauncher => ({ name, source: "zshrc", rc_files: files, ...extra });

describe("runtimeLauncher", () => {
  it("is a launcher whose source names a runtime, whichever runtime it is", () => {
    expect(runtimeLauncher({ source: "agy" })).toBe(true);
    expect(runtimeLauncher({ source: "custom-runtime" })).toBe(true);
    for (const source of ["", "zshrc", "path", "builtin", "persona", "jarvis"]) expect(runtimeLauncher({ source })).toBe(false);
  });
});

it("knows the rc files a launcher came from, an older hub's being ~/.zshrc", () => {
  expect([rcFilesOf(rc("a", ["~/.bashrc", "~/.zshrc"])), rcFilesOf(rc("a"))]).toEqual([["~/.bashrc", "~/.zshrc"], ["~/.zshrc"]]);
});

describe("syncStateText", () => {
  const now = Date.parse("2026-11-05T10:00:00Z");
  const before = "2026-11-05T09:55:00Z";

  it("names the file a synced machine's list came from", () => {
    expect(syncStateText({ machine: "m1", state: "ok", rc_file: "~/.bashrc" }, now)).toEqual({ label: "已同步", detail: "~/.bashrc", tone: "green" });
  });

  it("says an offline machine shows its last list, or that there is none", () => {
    const s = syncStateText({ machine: "m1", state: "offline", synced_at: before }, now);
    expect(s.label).toBe("离线");
    expect(s.detail).toMatch(/^显示上次同步的结果（.*5.*）$/);
    expect(syncStateText({ machine: "m1", state: "offline" }, now).detail).toBe("从未同步");
  });

  it("marks a timeout and a failure", () => {
    expect(syncStateText({ machine: "m1", state: "timeout", synced_at: before }, now)).toMatchObject({ label: "超时", tone: "orange" });
    expect(syncStateText({ machine: "m1", state: "timeout" }, now).detail).toBe("从未同步");
    expect(syncStateText({ machine: "m1", state: "error", error: "zsh: not found" }, now)).toEqual({ label: "失败", detail: "zsh: not found", tone: "red" });
  });
});

describe("loadLaunchers", () => {
  it("returns the list and the sync state, and works without sync (older hubs)", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "jd_test" });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ launchers: [rc("a")] }), { status: 200 })));
    expect(await loadLaunchers()).toEqual({ launchers: [rc("a")], sync: undefined });
  });

  it("gives up after the deadline instead of loading forever", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "jd_test" });
    vi.stubGlobal(
      "fetch",
      vi.fn(
        (_url: string, init: RequestInit) =>
          new Promise((_resolve, reject) => init.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")))),
      ),
    );
    const err = await loadLaunchers(20).catch((e) => e);
    expect(err).toBeInstanceOf(LaunchersTimeout);
    expect(err.message).toContain("没有回应");
  });
});
