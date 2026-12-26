// Settings › Devices' two lists, as on iOS (DeviceCredentials.swift): GET /auth/tokens returns the revoked credentials too,
// with revoked_at. The ones in use come first (this browser, then by last use); the revoked ones are folded under "Signed
// out", the latest first, and are not counted as devices or offered a sign-out again (#1764).
import { byTime } from "./times";
import { api, enc } from "./api";
import { t } from "../i18n";

export const SCOPED_DEVICE_MINT = "scoped_device_mint_v1";

export function revokeDeviceToken(id: string) {
  return api(`/auth/tokens/${enc(id)}`, { method: "DELETE" });
}

export async function mintScopedDeviceToken(name: string, scopes: string[]) {
  return (await issueScopedDevice(name, scopes)).token;
}

export async function issueScopedDevice(name: string, scopes: string[], signal?: AbortSignal) {
  const issued = await api<{ id?: string; token?: string; role?: string; scopes?: string[] }>("/auth/tokens", {
    method: "POST",
    json: { name, kind: "other", scopes }, cache: "no-store", signal,
  });
  const granted = issued.scopes;
  if (issued.id && issued.token && issued.role === "scoped" && Array.isArray(granted) &&
      granted.length === scopes.length && scopes.every((scope) => granted.includes(scope))) {
    return { id: issued.id, token: issued.token };
  }
  if (issued.id) {
    try {
      await revokeDeviceToken(issued.id);
    } catch {
      throw new Error(t("settings-scoped-device.revoke_failed", { id: issued.id }));
    }
  }
  throw new Error(t("settings-scoped-device.unexpected"));
}

export interface DeviceTimes {
  id: string;
  last_seen?: string;
  revoked_at?: string;
}

export function splitDevices<T extends DeviceTimes>(tokens: T[], current?: string): { active: T[]; revoked: T[] } {
  const active = tokens
    .filter((t) => !t.revoked_at)
    .sort((a, b) => (a.id === current ? -1 : b.id === current ? 1 : byTime(b.last_seen, a.last_seen)));
  const revoked = tokens.filter((t) => t.revoked_at).sort((a, b) => byTime(b.revoked_at, a.revoked_at));
  return { active, revoked };
}
