// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { A2APairingRequest } from "../../lib/types";

const a2a = vi.hoisted(() => ({ list: vi.fn(), approve: vi.fn(), reject: vi.fn() }));
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: (path: string) => path.endsWith("/approve") ? a2a.approve(path) : path.endsWith("/reject") ? a2a.reject(path)
    : a2a.list().then((requests: A2APairingRequest[]) => ({ requests })),
}));
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { ApiError } from "../../lib/api";
import { toast } from "../../ui/atoms";
import { A2A_PAIRING_CHANGED } from "../../lib/a2a-pairing";
import { A2APairingRequests } from "./A2APairingRequests";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const lab: A2APairingRequest = {
  peer_id: "lab", name: "Lab runner", description: "Runs the nightly checks", state: "pending_approval", credential_hint: "6789ab",
  requested_at: "2026-12-10T12:00:00Z", expires_at: "2026-12-11T12:00:00Z",
};
const bare: A2APairingRequest = { ...lab, peer_id: "docs", name: "", description: undefined, credential_hint: undefined };

let host: HTMLDivElement;
let root: Root;
const onAdded = vi.fn();

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  a2a.list.mockResolvedValue([lab, bare]);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
  vi.useRealTimers();
});

const render = () => act(async () => root.render(<A2APairingRequests onAdded={onAdded} />));
const row = (id: string) => host.querySelector(`[data-a2a-pairing="${id}"]`);
const click = (testId: string) => act(async () => (host.querySelector(`[data-testid="${testId}"]`) as HTMLButtonElement).click());

describe("pairing requests waiting for the owner", () => {
  it("identifies the requesting peer before approval and refreshes the remaining requests", async () => {
    await render();
    const text = row("lab")!.textContent!;
    expect(text).toContain("Lab runner");
    expect(text).toContain("lab");
    expect(text).toContain("6789ab");
    expect(text).toContain("Runs the nightly checks");
    expect(row("docs")!.textContent).toContain("docs");
    expect(row("docs")!.textContent).not.toContain("undefined");
    expect(host.querySelector("h3")!.textContent).toContain("2");

    expect(a2a.approve).not.toHaveBeenCalled();
    a2a.approve.mockResolvedValue({ id: "lab", name: "Lab runner" });
    a2a.list.mockResolvedValue([bare]);
    await click("a2a-pairing-approve-lab");
    expect(a2a.approve).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("/lab/"));
    expect(a2a.reject).not.toHaveBeenCalled();
    expect(onAdded).toHaveBeenCalledTimes(1);
    expect(toast).toHaveBeenCalledWith(expect.stringContaining("Lab runner"), "ok");
    expect(row("lab")).toBeNull();
    expect(row("docs")).not.toBeNull();
  });

  it("rejects with one click", async () => {
    a2a.reject.mockResolvedValue(undefined);
    await render();
    a2a.list.mockResolvedValue([bare]);
    await click("a2a-pairing-reject-lab");
    expect(a2a.reject).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("/lab/"));
    expect(a2a.approve).not.toHaveBeenCalled();
    expect(onAdded).not.toHaveBeenCalled();
    expect(row("lab")).toBeNull();
  });

  it("says why an approval failed and keeps what still waits", async () => {
    a2a.approve.mockRejectedValue(new ApiError(409, "This connection has changed or was revoked.", { code: "a2a_connection_changed" }));
    await render();
    await click("a2a-pairing-approve-lab");
    expect(toast).toHaveBeenCalledWith(expect.stringContaining("revoked"), "error");
    expect(onAdded).not.toHaveBeenCalled();
    expect(row("lab")).not.toBeNull();
  });

  it("stays hidden until the first request is pushed", async () => {
    a2a.list.mockResolvedValue([]);
    await render();
    expect(a2a.list).toHaveBeenCalledTimes(1);
    expect(host.querySelector("[data-a2a-pairing-requests]")).toBeNull();
    a2a.list.mockResolvedValue([lab]);
    await act(async () => { window.dispatchEvent(new Event(A2A_PAIRING_CHANGED)); });
    expect(a2a.list).toHaveBeenCalledTimes(2);
    expect(row("lab")).not.toBeNull();
  });
});
