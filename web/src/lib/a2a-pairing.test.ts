// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { A2A_PAIRING_CHANGED, approvePairingRequest, rejectPairingRequest, usePairingRequests } from "./a2a-pairing";
import type { A2APairingRequest } from "./types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const req = (peer_id: string, name = "Lab Assistant"): A2APairingRequest => ({
  peer_id,
  name,
  description: "External pull-lease assistant",
  state: "pending_approval",
  credential_hint: "a1b2c3",
  requested_at: "2026-12-14T10:00:00Z",
  expires_at: "2026-12-15T10:00:00Z",
});

describe("a2a-pairing", () => {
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
    vi.unstubAllGlobals();
  });

  it("loads pending requests, reloads on A2A_PAIRING_CHANGED, and approves/rejects", async () => {
    let pending: A2APairingRequest[] = [req("lab-1", "Lab One")];
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      const path = String(url);
      calls.push(`${init?.method ?? "GET"} ${path}`);
      if (path.endsWith("/approve")) {
        pending = [];
        return new Response(JSON.stringify({ id: "lab-1", name: "Lab One", binding: "reverse_pull_lease", trust_zone: "paired" }), {
          headers: { "Content-Type": "application/json" },
        });
      }
      if (path.endsWith("/reject")) {
        pending = [];
        return new Response(null, { status: 204 });
      }
      return new Response(JSON.stringify({ requests: pending }), { headers: { "Content-Type": "application/json" } });
    }));

    let seen: A2APairingRequest[] = [];
    function Probe() {
      seen = usePairingRequests();
      return createElement("span", { "data-count": "" }, seen.length);
    }

    await act(async () => {
      root.render(createElement(Probe));
      await Promise.resolve();
    });
    expect(seen.map((r) => r.peer_id)).toEqual(["lab-1"]);

    await act(async () => {
      await approvePairingRequest("lab-1");
      await Promise.resolve();
    });
    expect(calls.some((c) => c.includes("POST /api/v1/a2a/pairing-requests/lab-1/approve"))).toBe(true);
    expect(seen).toEqual([]);

    pending = [req("lab-2", "Lab Two")];
    await act(async () => {
      window.dispatchEvent(new Event(A2A_PAIRING_CHANGED));
      await Promise.resolve();
    });
    expect(seen.map((r) => r.peer_id)).toEqual(["lab-2"]);

    await act(async () => {
      await rejectPairingRequest("lab-2");
      await Promise.resolve();
    });
    expect(calls.some((c) => c.includes("POST /api/v1/a2a/pairing-requests/lab-2/reject"))).toBe(true);
    expect(seen).toEqual([]);
  });
});
