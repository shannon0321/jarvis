// @vitest-environment jsdom
// useUsageWindows with replies that come back out of order: the tab coming back to the front starts a second
// request while the first is still out, and only the newest one may decide what the bars show.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UsageAccount } from "./usage-windows";

interface Deferred {
  path: string;
  resolve: (v: unknown) => void;
  reject: (e: unknown) => void;
}
const calls: Deferred[] = [];
const socketListeners = new Set<(connected: boolean) => void>();
vi.mock("./api", async (original) => ({
  ...(await original<typeof import("./api")>()),
  api: (path: string) =>
    new Promise((resolve, reject) => {
      calls.push({ path, resolve, reject });
    }),
}));
vi.mock("./store-socket", () => ({
  onAppSocket: (listener: (connected: boolean) => void) => {
    socketListeners.add(listener);
    return () => { socketListeners.delete(listener); };
  },
}));

import { refreshUsageWindows, useHiddenUsageProviders, useUsageWindows, useUsageWindowsReady } from "./usage-windows";
import { ApiError } from "./api";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const account = (id: string): UsageAccount => ({ id, provider: "claude", name: id, windows: [], sampled_at: new Date().toISOString() });

function Bars() {
  const accounts = useUsageWindows();
  const ready = useUsageWindowsReady();
  const hidden = useHiddenUsageProviders();
  return <p data-ready={String(ready)} data-hidden={hidden.join(",")}>{accounts.map((a) => a.id).join(",")}</p>;
}

let root: Root | undefined;
let host: HTMLDivElement;
let visibility: DocumentVisibilityState = "visible";

beforeEach(() => {
  calls.length = 0;
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  host = document.createElement("div");
  root = createRoot(host);
  act(() => root!.render(<Bars />));
});

afterEach(() => {
  act(() => root?.unmount());
  root = undefined;
  vi.restoreAllMocks();
});

const backToFront = () => act(() => document.dispatchEvent(new Event("visibilitychange")));
const settle = async (f: () => void) => act(async () => f());

describe("useUsageWindows", () => {
  it("shares the request and response across consumers", async () => {
    act(() => root!.render(<><Bars /><Bars /></>));
    expect(calls).toHaveLength(1);
    await settle(() => calls[0].resolve({ accounts: [account("A")] }));
    expect(Array.from(host.querySelectorAll("p"), (p) => p.textContent)).toEqual(["A", "A"]);
    backToFront();
    expect(calls).toHaveLength(2);
  });

  it("passes on the providers the owner hid (#13179), lowercase, and none from an old hub", async () => {
    await settle(() => calls[0].resolve({ accounts: [], hidden_providers: ["Claude", "codex"] }));
    expect(host.querySelector("p")?.getAttribute("data-hidden")).toBe("claude,codex");
    backToFront();
    await settle(() => calls[1].resolve({ accounts: [] }));
    expect(host.querySelector("p")?.getAttribute("data-hidden")).toBe("");
  });

  it("keeps the newer reply when the older one lands after it", async () => {
    expect(calls).toHaveLength(1); // the mount's request, still out
    backToFront();
    expect(calls).toHaveLength(2);
    await settle(() => calls[1].resolve({ accounts: [account("B")] }));
    expect(host.textContent).toBe("B");
    await settle(() => calls[0].resolve({ accounts: [account("A")] }));
    expect(host.textContent).toBe("B");
  });

  it("keeps the bars when an older request fails after a newer one answered", async () => {
    backToFront();
    await settle(() => calls[1].resolve({ accounts: [account("B")] }));
    await settle(() => calls[0].reject(new Error("hub unreachable")));
    expect(host.textContent).toBe("B");
  });

  it("clears the bars only on a 404: an older hub has no such route, anything else keeps them", async () => {
    await settle(() => calls[0].resolve({ accounts: [account("A")] }));
    expect(host.textContent).toBe("A");
    backToFront();
    await settle(() => calls[1].reject(new TypeError("flaky link")));
    expect(host.textContent).toBe("A");
    backToFront();
    await settle(() => calls[2].reject(new ApiError(404, "no such route", {})));
    expect(host.textContent).toBe("");
  });

  it("drops a reply that lands after unmount", async () => {
    act(() => root!.unmount());
    root = undefined;
    await settle(() => calls[0].resolve({ accounts: [account("A")] }));
    expect(host.textContent).toBe("");
  });

  it("gates useUsageWindowsReady on a supported (non-404) response", async () => {
    const ready = () => host.querySelector("p")?.getAttribute("data-ready");
    expect(ready()).toBe("false");
    await settle(() => calls[0].reject(new ApiError(503, "assistant_offline", {})));
    expect(ready()).toBe("false");
    backToFront();
    await settle(() => calls[1].resolve({ accounts: [] }));
    expect(ready()).toBe("true");
    backToFront();
    await settle(() => calls[2].reject(new ApiError(404, "no such route", {})));
    expect(ready()).toBe("false");
  });

  it("does not ask while the tab is hidden", () => {
    visibility = "hidden";
    backToFront();
    expect(calls).toHaveLength(1);
  });

  it("coalesces manual refreshes with refresh=1, retains the last sample on failure, then replaces it on retry", async () => {
    expect(calls[0].path).toBe("/usage/windows");
    await settle(() => calls[0].resolve({ accounts: [account("A")] }));
    const refresh = refreshUsageWindows();
    expect(refreshUsageWindows()).toBe(refresh);
    backToFront();
    expect(calls).toHaveLength(2);
    expect(calls[1].path).toBe("/usage/windows?refresh=1");
    await settle(() => calls[1].reject(new TypeError("flaky link")));
    expect(await refresh).toBe(false);
    expect(host.textContent).toBe("A");

    const retry = refreshUsageWindows();
    expect(calls[2].path).toBe("/usage/windows?refresh=1");
    await settle(() => calls[2].resolve({ accounts: [account("B")] }));
    expect(await retry).toBe(true);
    expect(host.textContent).toBe("B");
  });

  it("re-polls immediately when the app WebSocket reconnects and runs bounded warm-up retries on cold empty replies", async () => {
    vi.useFakeTimers();
    try {
      // Cold-start empty reply triggers a bounded 5s retry rather than waiting 60s
      await settle(() => calls[0].resolve({ accounts: [] }));
      expect(host.textContent).toBe("");
      await act(async () => { vi.advanceTimersByTime(5_000); });
      expect(calls).toHaveLength(2);
      await settle(() => calls[1].resolve({ accounts: [] }));
      // Second bounded retry at 15s
      await act(async () => { vi.advanceTimersByTime(15_000); });
      expect(calls).toHaveLength(3);
      await settle(() => calls[2].resolve({ accounts: [] }));
      // No third fast retry before the regular 60s interval
      await act(async () => { vi.advanceTimersByTime(30_000); });
      expect(calls).toHaveLength(3);

      // WebSocket reconnect immediately refreshes usage and resets warm retries
      act(() => {
        for (const l of socketListeners) l(true);
      });
      expect(calls).toHaveLength(4);
      await settle(() => calls[3].resolve({ accounts: [account("reconnected")] }));
      expect(host.textContent).toBe("reconnected");
    } finally {
      vi.useRealTimers();
    }
  });
});
