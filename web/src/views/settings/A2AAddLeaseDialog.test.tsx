// @vitest-environment jsdom
// Add a reverse pull-lease Agent (A2AAddLeaseDialog): the peer is added, then one click mints a scoped device token
// holding only a2a.lease:<id> through the scoped-token route, shown once in a password field to copy or hide and never
// again; the three endpoints the Agent calls are listed. Opened for an existing peer, it only issues the token.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { A2APeer } from "../../lib/types";
import { t } from "../../i18n";
import { pressClose, pressEscape, pressOutside } from "../../test-support/stray-close";

type Call = { path: string; method?: string; json?: Record<string, unknown> };
const hub = vi.hoisted(() => ({ calls: [] as Call[], minted: 0, clipboard: vi.fn<(value: string) => Promise<void>>() }));
vi.mock("../../lib/api", async (original) => {
  const real = await original<typeof import("../../lib/api")>();
  return {
    ...real,
    api: vi.fn(async (path: string, init: { method?: string; json?: Record<string, unknown> } = {}) => {
      hub.calls.push({ path, ...init });
      if (path === "/a2a/peers" && init.method === "POST") {
        return { ...init.json, enabled: true, endpoint_url: "", capabilities: [], has_auth_token: false, created_at: "", updated_at: "" };
      }
      if (path === "/auth/tokens" && init.method === "POST") {
        hub.minted++;
        return { id: `dev_lease_${hub.minted}`, token: `example-lease-token-${hub.minted}`, role: "scoped", scopes: init.json!.scopes };
      }
      throw new real.ApiError(404, "not found", {});
    }),
  };
});
vi.mock("../../ui/atoms", async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { A2AAddLeaseDialog } from "./A2AAddLeaseDialog";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const onClose = vi.fn();
const onSaved = vi.fn();

beforeEach(() => {
  hub.calls = [];
  hub.minted = 0;
  hub.clipboard.mockReset().mockResolvedValue(undefined);
  Object.defineProperty(window.navigator, "clipboard", { value: { writeText: hub.clipboard }, configurable: true });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
});

const dialog = () => document.querySelector('[role="dialog"]')!;
const testId = (id: string) => document.querySelector(`[data-testid="${id}"]`) as HTMLButtonElement;
const button = (text: string) => [...dialog().querySelectorAll("button")].find((b) => b.textContent?.trim() === text) as HTMLButtonElement;
const field = (label: string) => [...dialog().querySelectorAll("label")].find((l) => l.querySelector("span")?.textContent === label)!.querySelector("input, select") as HTMLInputElement;
function type(input: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

describe("adding a pull-lease Agent", () => {
  it("keeps what was typed, and a token on screen, through a press outside and Escape", async () => {
    const stray = () => { onClose.mockClear(); pressOutside(); pressEscape(); return onClose.mock.calls.length; };
    await act(async () => root.render(<A2AAddLeaseDialog open onClose={onClose} onSaved={onSaved} />));
    expect(stray()).toBe(2);
    type(field("助手标识"), "lab-runner");
    type(field("名称"), "Lab runner");
    expect(stray()).toBe(0);
    await act(async () => testId("a2a-lease-add").click());
    expect(stray()).toBe(2); // added: nothing here is lost
    await act(async () => testId("a2a-lease-issue").click());
    expect(stray()).toBe(0);
    expect(dialog().querySelector<HTMLInputElement>('[data-a2a-lease-token="shown"] input')!.value).toBe("example-lease-token-1");
    pressClose(t("ui-atoms.close"));
    expect(onClose).toHaveBeenCalledOnce();
    await act(async () => button("隐藏令牌").click());
    expect(stray()).toBe(2);
  });

  it("adds the peer, issues a lease-only token shown once, and never shows it again after Hide", async () => {
    await act(async () => root.render(<A2AAddLeaseDialog open onClose={onClose} onSaved={onSaved} />));
    expect(dialog().textContent).toContain("由对方主动连接");
    expect(testId("a2a-lease-add").disabled).toBe(true);
    type(field("助手标识"), "Lab Runner");
    type(field("名称"), "Lab runner");
    expect(testId("a2a-lease-add").disabled).toBe(true); // not a peer id
    type(field("助手标识"), "lab-runner");
    type(field("说明（可选）"), "Runs the lab's nightly jobs");
    await act(async () => testId("a2a-lease-add").click());
    expect(hub.calls[0]).toEqual({ path: "/a2a/peers", method: "POST", json: {
      id: "lab-runner", name: "Lab runner", description: "Runs the lab's nightly jobs", binding: "reverse-pull-lease", trust_zone: "paired",
    } });
    expect(onSaved).toHaveBeenCalledOnce();
    expect(dialog().textContent).toContain("已添加 lab-runner");
    expect(dialog().textContent).toContain("仅允许领取和回报这个助手的任务");
    const endpoints = [...dialog().querySelectorAll("[data-a2a-endpoint]")].map((e) => e.textContent);
    expect(endpoints[0]).toContain(`POST ${location.origin}/api/v1/a2a/lease/lab-runner/pull`);
    expect(endpoints[1]).toContain("/api/v1/a2a/lease/tasks/{task_id}/renew");
    expect(endpoints[2]).toContain("/api/v1/a2a/lease/tasks/{task_id}/report");

    await act(async () => testId("a2a-lease-issue").click());
    expect(hub.calls[1]).toEqual({ path: "/auth/tokens", method: "POST", cache: "no-store", json: { name: "任务访问凭据 · Lab runner", kind: "other", scopes: ["a2a.lease:lab-runner"] } });
    const shown = dialog().querySelector('[data-a2a-lease-token="shown"] input') as HTMLInputElement;
    expect(shown.type).toBe("password");
    expect(shown.readOnly).toBe(true);
    expect(shown.value).toBe("example-lease-token-1");
    expect(document.body.textContent).not.toContain("example-lease-token-1");

    await act(async () => button("隐藏令牌").click());
    expect(dialog().querySelector('[data-a2a-lease-token="shown"]')).toBeNull();
    expect(dialog().querySelector('[data-a2a-lease-token="gone"]')?.textContent).toContain("不会再显示");
    expect(document.body.innerHTML).not.toContain("example-lease-token-1");
    expect(hub.calls).toHaveLength(2); // hiding asks nothing of the hub, and nothing re-reads the token
  });

  it("copies the token once and drops it, and issues another for an existing peer only on request", async () => {
    const peer = { id: "lab-runner", name: "Lab runner", binding: "reverse-pull-lease", enabled: true, endpoint_url: "", capabilities: [], has_auth_token: false, created_at: "", updated_at: "" } as A2APeer;
    await act(async () => root.render(<A2AAddLeaseDialog open onClose={onClose} onSaved={onSaved} peer={peer} />));
    expect(dialog().textContent).toContain("签发凭据");
    expect(dialog().querySelector("form")).toBeNull();
    await act(async () => testId("a2a-lease-issue").click());
    await act(async () => button("复制令牌").click());
    expect(hub.clipboard).toHaveBeenCalledExactlyOnceWith("example-lease-token-1");
    expect(dialog().querySelector('[data-a2a-lease-token="shown"]')).toBeNull();
    expect(document.body.innerHTML).not.toContain("example-lease-token-1");
    expect(testId("a2a-lease-issue").textContent).toBe("再签发一个令牌");
    expect(hub.calls.map((c) => c.path)).toEqual(["/auth/tokens"]);
  });

  it("forgets a token still shown when the dialog closes", async () => {
    const peer = { id: "lab-runner", name: "Lab runner", binding: "reverse-pull-lease", enabled: true, endpoint_url: "", capabilities: [], has_auth_token: false, created_at: "", updated_at: "" } as A2APeer;
    await act(async () => root.render(<A2AAddLeaseDialog open onClose={onClose} onSaved={onSaved} peer={peer} />));
    await act(async () => testId("a2a-lease-issue").click());
    await act(async () => root.render(<A2AAddLeaseDialog open={false} onClose={onClose} onSaved={onSaved} peer={peer} />));
    await act(async () => root.render(<A2AAddLeaseDialog open onClose={onClose} onSaved={onSaved} peer={peer} />));
    expect(dialog().querySelector('[data-a2a-lease-token="shown"]')).toBeNull();
    expect(document.body.innerHTML).not.toContain("example-lease-token-1");
  });
});
