import { afterEach, describe, expect, it, vi } from "vitest";
import { browserLoginState, loginWithAdminPassword, loginWithPassword, PakeClient, passwordSuite, registerPassword } from "./password";

class PakeWorker {
  onmessage?: (e: { data: unknown }) => void;
  onerror?: () => void;
  terminated = false;
  postMessage({ id, input }: { id: number; input: { op: string } }) {
    queueMicrotask(() => this.onmessage?.({ data: { id, message: `blinded-${input.op}` } }));
  }
  terminate() { this.terminated = true; }
}

afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe("password protocol transport", () => {
  it("sends only protocol messages during registration and login", async () => {
    vi.stubGlobal("isSecureContext", true);
    vi.stubGlobal("Worker", PakeWorker);
    const password = "never-send-this-password";
    const adminBodies: unknown[] = [];
    await registerPassword(password, "revision", false, async <T>(path: string, _method: "POST", body: unknown) => {
      adminBodies.push(body);
      return (path.endsWith("/start") ? { session: "r", message: "server-registration", identity: "hub", suite: passwordSuite } : {}) as T;
    });
    const fetch = vi.fn().mockResolvedValueOnce(new Response(JSON.stringify({ session: "s", message: "server-proof", identity: "hub", suite: passwordSuite })))
      .mockResolvedValueOnce(new Response(JSON.stringify({ token: "jd_device", id: "dev_device", hub_id: "hub" })));
    vi.stubGlobal("fetch", fetch);
    expect(await loginWithPassword(password)).toMatchObject({ token: "jd_device" });
    const bodies = [...adminBodies, ...fetch.mock.calls.map((c) => JSON.parse(c[1].body))];
    expect(JSON.stringify(bodies)).not.toContain(password);
    for (const body of bodies) expect(body).not.toHaveProperty("password");
    expect(fetch.mock.calls[0][1]).toMatchObject({ redirect: "error", cache: "no-store", credentials: "omit" });
  });

  it("rejects insecure contexts before starting password work", async () => {
    vi.stubGlobal("isSecureContext", false);
    const fetch = vi.fn(); vi.stubGlobal("fetch", fetch);
    await expect(loginWithPassword("password")).rejects.toThrow("HTTPS");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("terminates stalled password computation and rejects further work", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("isSecureContext", true);
    class StalledWorker extends PakeWorker { postMessage() {} }
    vi.stubGlobal("Worker", StalledWorker);
    const client = new PakeClient();
    const result = expect(client.call("login-start", { password: "test" })).rejects.toThrow("超时");
    await vi.advanceTimersByTimeAsync(120_000);
    await result;
    await expect(client.call("login-start")).rejects.toThrow("已结束");
  });
});

describe("browser administrator sign-in", () => {
  it("discovers only the methods and sends the password in a same-origin JSON body", async () => {
    vi.stubGlobal("isSecureContext", true);
    const methods = { password_login_enabled: true, connection_password_enabled: false };
    const device = { token: "jd_example", id: "dev_example" };
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(methods)).mockResolvedValueOnce(Response.json(device));
    vi.stubGlobal("fetch", fetch);
    expect(await browserLoginState()).toEqual(methods);
    expect(await loginWithAdminPassword("  phrase  ", "Browser")).toEqual(device);
    expect(fetch.mock.calls[0][1].method).toBe("GET");
    expect(fetch.mock.calls[1][0]).toBe(fetch.mock.calls[0][0]);
    expect(fetch.mock.calls[1][0]).toMatch(/\/auth\/password\/browser$/);
    expect(fetch.mock.calls[1][1]).toMatchObject({
      method: "POST", credentials: "omit", cache: "no-store", redirect: "error",
      body: JSON.stringify({ password: "  phrase  ", name: "Browser" }),
    });
  });

  it("never submits an administrator password from an insecure context", () => {
    vi.stubGlobal("isSecureContext", false);
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);
    expect(() => loginWithAdminPassword("example phrase", "Browser")).toThrow("HTTPS");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("retains the connection password on a hub without browser discovery", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(new Response("not found", { status: 404 }))
      .mockResolvedValueOnce(Response.json({ enabled: true }));
    vi.stubGlobal("fetch", fetch);
    expect(await browserLoginState()).toEqual({ password_login_enabled: false, connection_password_enabled: true });
    expect(fetch.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "GET"]);
  });
});
