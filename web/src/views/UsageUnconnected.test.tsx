// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readAssistantLaunchers, resetModelListsForTests } from "../lib/session-models";
import { getState, reset as resetStore } from "../lib/store";
import type { UnconnectedProvider, UsageAccount } from "../lib/usage-windows";

const apiMock = vi.fn();
const machineLaunchersMock = vi.fn();
let usageReadyState = true;

vi.mock("../lib/api", async (original) => ({
  ...(await original<typeof import("../lib/api")>()),
  api: (...args: unknown[]) => apiMock(...args),
}));

vi.mock("../lib/launcher-models", async (original) => ({
  ...(await original<typeof import("../lib/launcher-models")>()),
  machineLaunchers: (...args: unknown[]) => machineLaunchersMock(...args),
}));

vi.mock("../lib/usage-windows", async (original) => {
  const actual = await original<typeof import("../lib/usage-windows")>();
  return {
    ...actual,
    useUsageWindowsReady: () => usageReadyState,
    useHiddenUsageProviders: () => [],
  };
});

import { ApiError } from "../lib/api";
import { UsageUnconnected } from "./UsageUnconnected";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const flush = () => new Promise((r) => setTimeout(r, 20));

describe("UsageUnconnected bounded retries and live catalog updates", () => {
  beforeEach(() => {
    apiMock.mockReset();
    machineLaunchersMock.mockReset();
    usageReadyState = true;
    resetModelListsForTests();
    resetStore();
    Object.assign(getState(), {
      assistant: { machine_id: "box-1", main: "main", conversations: [] },
      machines: [{ id: "box-1", name: "Workstation", online: true }],
    });
  });

  afterEach(() => {
    resetModelListsForTests();
    resetStore();
  });

  it("bounds assistant launcher retries when machineLaunchers fails with 503 (no infinite loop)", async () => {
    machineLaunchersMock.mockRejectedValue(new ApiError(503, "assistant_offline", { code: "assistant_offline" }));
    apiMock.mockResolvedValue({ launchers: [] });

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    const updates: (readonly UnconnectedProvider[])[] = [];
    const onChange = (next: readonly UnconnectedProvider[]) => {
      updates.push(next);
    };

    try {
      await act(async () => {
        root.render(<UsageUnconnected accounts={[]} onChange={onChange} />);
      });
      await act(async () => {
        await flush();
        await flush();
        await flush();
      });
      // Must make exactly 1 bounded attempt per mount/transition — never loop on error state.
      expect(machineLaunchersMock).toHaveBeenCalledTimes(1);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  it("does not re-fetch /launchers on periodic usage polls, and clears removed or hidden providers when the launcher list changes", async () => {
    machineLaunchersMock.mockResolvedValueOnce({
      launchers: [
        { name: "claude", agent: "claude" },
        { name: "minimax", display_name: "MiniMax", agent: "claude", base_url: "https://api.minimax.cn/anthropic" },
        { name: "removed-gw", display_name: "Old Gateway", agent: "claude", base_url: "https://old.example.com" },
      ],
    });
    apiMock.mockResolvedValueOnce({
      launchers: [
        { name: "claude", agent_type: "claude" },
        { name: "minimax", display_name: "MiniMax", agent_type: "claude", base_url: "https://api.minimax.cn/anthropic" },
        { name: "removed-gw", display_name: "Old Gateway", agent_type: "claude", base_url: "https://old.example.com" },
      ],
    });

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    let latest: readonly UnconnectedProvider[] = [];
    const onChange = (next: readonly UnconnectedProvider[]) => {
      latest = next;
    };

    try {
      const initialAccounts: UsageAccount[] = [];
      await act(async () => {
        root.render(<UsageUnconnected accounts={initialAccounts} onChange={onChange} />);
      });
      await act(async () => {
        await flush();
      });
      expect(latest.map((p) => p.id)).toEqual(["claude", "minimax", "removed-gw"]);
      expect(apiMock).toHaveBeenCalledTimes(1);

      // A 60s usage poll delivers a new accounts array reference: must NOT re-fetch /launchers.
      const polledAccounts: UsageAccount[] = [];
      await act(async () => {
        root.render(<UsageUnconnected accounts={polledAccounts} onChange={onChange} />);
      });
      await act(async () => {
        await flush();
      });
      expect(apiMock).toHaveBeenCalledTimes(1);

      // When the assistant launcher list actually changes (provider hidden/deleted), re-read /launchers and clear immediately.
      machineLaunchersMock.mockResolvedValueOnce({
        launchers: [
          { name: "claude", agent: "claude" },
        ],
      });
      apiMock.mockResolvedValueOnce({
        launchers: [
          { name: "claude", agent_type: "claude" },
          { name: "minimax", display_name: "MiniMax", agent_type: "claude", base_url: "https://api.minimax.cn/anthropic", hidden: true },
        ],
      });
      await act(async () => {
        await readAssistantLaunchers("box-1", { again: true });
        await flush();
      });
      expect(apiMock).toHaveBeenCalledTimes(2);
      expect(latest.map((p) => p.id)).toEqual(["claude"]);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });
});
