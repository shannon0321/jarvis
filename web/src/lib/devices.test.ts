import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "./api";
import { issueScopedDevice, splitDevices } from "./devices";
import { t } from "../i18n";

vi.mock("./api", async (original) => ({ ...(await original<typeof import("./api")>()), api: vi.fn() }));
const hub = vi.mocked(api);

describe("splitDevices", () => {
  const tokens = [
    { id: "old", last_seen: "2026-11-01T10:00:00Z" },
    { id: "gone-early", last_seen: "2026-11-04T09:00:00Z", revoked_at: "2026-11-02T08:00:00Z" },
    { id: "me", last_seen: "2026-11-03T10:00:00Z" },
    { id: "recent", last_seen: "2026-11-04T10:00:00Z" },
    { id: "gone-late", revoked_at: "2026-11-04T08:00:00Z" },
  ];

  it("keeps revoked credentials out of the devices in use", () => {
    const { active, revoked } = splitDevices(tokens, "me");
    expect(active.map((t) => t.id)).toEqual(["me", "recent", "old"]); // this browser first, then by last use
    expect(revoked.map((t) => t.id)).toEqual(["gone-late", "gone-early"]); // the latest revoked first
  });

  it("works without a current browser and without revoked ones", () => {
    const { active, revoked } = splitDevices(tokens.filter((t) => !t.revoked_at));
    expect(active.map((t) => t.id)).toEqual(["recent", "me", "old"]);
    expect(revoked).toEqual([]);
  });
});

describe("issueScopedDevice", () => {
  beforeEach(() => hub.mockReset());
  const issued = (over: object = {}) => ({ id: "dev_new", token: "example-device-credential", role: "scoped", scopes: ["a2a.lease:lab-runner"], ...over });

  it("asks for exactly the grants given and answers the credential", async () => {
    hub.mockResolvedValueOnce(issued());
    await expect(issueScopedDevice("Lab runner", ["a2a.lease:lab-runner"])).resolves.toEqual({ id: "dev_new", token: "example-device-credential" });
    expect(hub.mock.calls[0]).toEqual(["/auth/tokens", { method: "POST", json: { name: "Lab runner", kind: "other", scopes: ["a2a.lease:lab-runner"] }, cache: "no-store", signal: undefined }]);
    expect(hub).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["a full credential", { role: "full", scopes: undefined }],
    ["other grants than asked", { scopes: ["a2a.callback"] }],
  ])("revokes %s before anyone can copy it", async (_, over) => {
    hub.mockResolvedValueOnce(issued(over)).mockResolvedValueOnce({ ok: true });
    await expect(issueScopedDevice("Lab runner", ["a2a.lease:lab-runner"])).rejects.toThrow(t("settings-scoped-device.unexpected"));
    expect(hub.mock.calls[1]).toEqual(["/auth/tokens/dev_new", { method: "DELETE" }]);
  });

  it("names the credential when it could not be revoked", async () => {
    hub.mockResolvedValueOnce(issued({ role: "full" })).mockRejectedValueOnce(new Error("offline"));
    await expect(issueScopedDevice("Lab runner", ["a2a.lease:lab-runner"])).rejects.toThrow(t("settings-scoped-device.revoke_failed", { id: "dev_new" }));
  });
});
