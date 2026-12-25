import { t } from "../i18n";
import { ApiError } from "./api";
import type { BrowserCredential, BrowserLoginState } from "./types";
import { BASE } from "./base";

export const passwordSuite = "opaque-ristretto255-sha512-argon2id-v1";
export interface PasswordState { enabled: boolean; hub_id: string; hub_name: string; suite: string }
interface PakeResponse { session: string; message: string; identity: string; suite: string }
export interface PasswordCredential extends BrowserCredential { hub_id: string }
export async function passwordApi<T>(path: string, json?: unknown): Promise<T> {
  const response = await fetch(`${BASE}/api/v1/auth/password${path}`, {
    method: json === undefined ? "GET" : "POST", cache: "no-store", credentials: "omit", redirect: "error",
    headers: json === undefined ? {} : { "Content-Type": "application/json" },
    body: json === undefined ? undefined : JSON.stringify(json),
    signal: json === undefined ? AbortSignal.timeout(5000) : undefined,
  });
  if (response.status === 404) throw new ApiError(404, t("password.login_failed"), {});
  const data = await response.json();
  if (!response.ok) throw new ApiError(response.status, data.error || t("password.login_failed"), data);
  return data as T;
}

// Older hubs only advertise the separate connection password. Never send an
// administrator password to a hub that has not advertised browser sign-in.
export async function browserLoginState(): Promise<BrowserLoginState> {
  try {
    return await passwordApi<BrowserLoginState>("/browser");
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 404)) throw err;
    const legacy = await passwordApi<PasswordState>("/state");
    return { password_login_enabled: false, connection_password_enabled: legacy.enabled };
  }
}

export function loginWithAdminPassword(password: string, name: string): Promise<BrowserCredential> {
  if (!globalThis.isSecureContext) throw new Error(t("password.https"));
  return passwordApi("/browser", { password, name });
}

export class PakeClient {
  private worker: Worker;
  private sequence = 0;
  private pending = new Map<number, { resolve: (m: string) => void; reject: (e: Error) => void; timer: ReturnType<typeof setTimeout> }>();
  private closed = false;
  constructor() {
    if (!globalThis.isSecureContext) throw new Error(t("password.https"));
    this.worker = new Worker(`${BASE}/pake/worker.js`);
    this.worker.onmessage = ({ data }: MessageEvent<{ id: number; message?: string; error?: string }>) => {
      const p = this.pending.get(data.id);
      if (!p) return;
      clearTimeout(p.timer);
      this.pending.delete(data.id);
      if (data.error || !data.message) p.reject(new Error(data.error || t("password.invalid_message")));
      else p.resolve(data.message);
    };
    this.worker.onerror = () => this.close();
  }
  call(op: string, values: { password?: string; message?: string; identity?: string } = {}): Promise<string> {
    if (this.closed) return Promise.reject(new Error(t("password.ended")));
    const id = ++this.sequence;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => this.close(new Error(t("password.timeout"))), 120_000);
      this.pending.set(id, { resolve, reject, timer });
      this.worker.postMessage({ id, input: { op, ...values } });
    });
  }
  close(error = new Error(t("password.cancelled"))) {
    this.closed = true;
    this.worker.terminate();
    for (const p of this.pending.values()) { clearTimeout(p.timer); p.reject(error); }
    this.pending.clear();
  }
}

export async function loginWithPassword(password: string): Promise<PasswordCredential> {
  const client = new PakeClient();
  try {
    const message = await client.call("login-start", { password });
    const response = await passwordApi<PakeResponse>("/start", {
      message, name: t("password.browser"), kind: "web",
    });
    if (response.suite !== passwordSuite) throw new Error(t("password.incompatible_update"));
    const proof = await client.call("login-finish", { message: response.message, identity: response.identity });
    return await passwordApi("/finish", { session: response.session, message: proof });
  } finally { client.close(); }
}

export async function registerPassword(
  password: string, revision: string, revokeDevices: boolean,
  request: <T>(path: string, method: "POST", body: unknown) => Promise<T>,
): Promise<void> {
  if ([...password].length < 8 || new TextEncoder().encode(password).length > 256 || !password.trim()) {
    throw new Error(t("password.length"));
  }
  const client = new PakeClient();
  try {
    const message = await client.call("register-start", { password });
    const response = await request<PakeResponse>("/password-login/register/start", "POST", { message, revision });
    if (response.suite !== passwordSuite) throw new Error(t("password.incompatible"));
    const record = await client.call("register-finish", { message: response.message, identity: response.identity });
    await request("/password-login/register/finish", "POST", { session: response.session, message: record, revoke_devices: revokeDevices });
  } finally { client.close(); }
}
