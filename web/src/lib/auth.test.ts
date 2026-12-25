import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, handleUnauthorized } from "./api";
import { deviceName, pair, pairToken, takeToken } from "./auth";
import { storeCredentials, storedCredentials } from "./compatibility";

afterEach(() => vi.unstubAllGlobals());

describe("pairToken", () => {
  it("keeps bare tokens as they are", () => {
    expect(pairToken("  master-secret \n")).toBe("master-secret");
    expect(pairToken("jp_cafe00a1")).toBe("jp_cafe00a1");
    expect(pairToken("jd_cafe00a1")).toBe("jd_cafe00a1");
  });
  it("takes the token from the app's pairing link, percent-decoded", () => {
    expect(pairToken("persona://pair?token=jp_example%2B%26&url=http%3A%2F%2Fhub.example%3A18660")).toBe("jp_example+&");
    expect(pairToken("persona://pair?url=http%3A%2F%2Fhub.example%3A18660&token=a%26b%3D%2B+%3F")).toBe("a&b=+ ?");
  });
  it("takes it from ?token= or #token= in an ordinary link", () => {
    expect(pairToken("http://hub.example:18660/?token=t0k&tab=x")).toBe("t0k");
    expect(pairToken("https://hub.example/persona#a=1&token=t0k")).toBe("t0k");
  });
  it("passes anything else through, so the hub turns it down", () => {
    expect(pairToken("persona://pair?url=http%3A%2F%2Fhub.example")).toBe("persona://pair?url=http%3A%2F%2Fhub.example");
    expect(pairToken("not a token")).toBe("not a token");
    expect(pairToken("http://[bad")).toBe("http://[bad");
  });
});

describe("pair", () => {
  let stored: Record<string, string>;
  const writes = vi.fn();
  const unauthorized = vi.fn();
  const fetcher = vi.fn<typeof fetch>();

  beforeEach(() => {
    stored = {};
    writes.mockClear();
    unauthorized.mockClear();
    fetcher.mockReset();
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => stored[key] ?? null,
      setItem: (key: string, value: string) => { writes(key, value); stored[key] = value; },
      removeItem: (key: string) => { writes(key); delete stored[key]; },
      get length() { return Object.keys(stored).length; },
      key: (index: number) => Object.keys(stored)[index] ?? null,
    });
    vi.stubGlobal("navigator", { userAgent: "" });
    vi.stubGlobal("fetch", fetcher);
    handleUnauthorized(unauthorized);
    fetcher.mockResolvedValueOnce(Response.json({ machines: [] }));
  });

  afterEach(() => {
    handleUnauthorized(() => {});
  });

  function requests(token: string) {
    expect(fetcher.mock.calls.map(([url, init]) => [url, init?.method ?? "GET", new Headers(init?.headers).get("Authorization")])).toEqual([
      ["/api/v1/machines", "GET", `Bearer ${token}`],
      ["/api/v1/auth/tokens", "POST", `Bearer ${token}`],
    ]);
  }

  const code = "jp_example";
  const master = "synthetic-master-key";
  const device = { token: "jd_browser", id: "device-browser" };

  function existingDevice() {
    storeCredentials("jd_previous", "device-previous");
    writes.mockClear();
    return { ...stored };
  }

  function expectUnchanged(before: Record<string, string>) {
    expect(stored).toEqual(before);
    expect(writes).not.toHaveBeenCalled();
    expect(unauthorized).not.toHaveBeenCalled();
  }

  it("rejects a link without a token at the probe, before exchanging or saving", async () => {
    fetcher.mockReset().mockResolvedValueOnce(Response.json({ error: "invalid token" }, { status: 401 }));
    await expect(pair("persona://pair?url=http%3A%2F%2Fhub.example")).rejects.toThrow("invalid token");
    expect(fetcher.mock.calls.map(([url]) => url)).toEqual(["/api/v1/machines"]);
    expectUnchanged({});
  });

  // Both credentials use the same exchange. A rejected code or master key must never replace a working device.
  it.each([
    [code, 401], [master, 401], [code, 403], [master, 429], [code, 500], [master, 502],
  ] as const)("propagates the exchange refusal for %s (HTTP %i) without signing out", async (token, status) => {
    const before = existingDevice();
    fetcher.mockResolvedValueOnce(Response.json({ error: "exchange rejected", code: "exchange_failed" }, { status }));
    const error = await pair(token).catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status, message: "exchange rejected", code: "exchange_failed" });
    requests(token);
    expectUnchanged(before);
  });

  it("keeps a signed-out browser empty when the exchange rejects a master key", async () => {
    fetcher.mockResolvedValueOnce(Response.json({ error: "invalid token" }, { status: 401 }));
    await expect(pair(master)).rejects.toMatchObject({ status: 401 });
    requests(master);
    expect(storedCredentials()).toEqual({ token: "", tokenId: "" });
    expectUnchanged({});
  });

  it.each([
    [code, new TypeError("Failed to fetch")],
    [master, new DOMException("Aborted", "AbortError")],
    [code, new Error("unexpected exchange failure")],
    [master, { status: 404 }],
  ] as const)("propagates a non-API failure for %s without falling back (%s)", async (token, error) => {
    const before = existingDevice();
    fetcher.mockRejectedValueOnce(error);
    await expect(pair(token)).rejects.toBe(error);
    requests(token);
    expectUnchanged(before);
  });

  it.each([code, master])("keeps %s only for an API 404 and clears the previous device ID", async (token) => {
    existingDevice();
    fetcher.mockResolvedValueOnce(new Response("404 page not found", { status: 404 }));
    await pair(token);
    requests(token);
    expect(storedCredentials()).toEqual({ token, tokenId: "" });
  });

  it("trades a pairing link for the first web device without a replacement ID", async () => {
    fetcher.mockResolvedValueOnce(Response.json(device));
    await pair("persona://pair?url=http%3A%2F%2Fhub.example%3A18660&token=jp_example");
    requests(code);
    const body = JSON.parse(fetcher.mock.calls[1][1]?.body as string);
    expect(body.kind).toBe("web");
    expect(body).not.toHaveProperty("replaces");
    expect(storedCredentials()).toEqual({ token: device.token, tokenId: device.id });
  });

  it.each([code, master])("exchanges a pasted %s link and replaces the previous browser device", async (token) => {
    existingDevice();
    fetcher.mockResolvedValueOnce(Response.json(device));
    await pair("https://hub.example/#token=" + token);
    requests(token);
    expect(JSON.parse(fetcher.mock.calls[1][1]?.body as string)).toMatchObject({ kind: "web", replaces: "device-previous" });
    expect(storedCredentials()).toEqual({ token: device.token, tokenId: device.id });
  });

  it("checks a device token directly and clears the unrelated device ID", async () => {
    existingDevice();
    await pair(device.token);
    expect(fetcher.mock.calls.map(([url]) => url)).toEqual(["/api/v1/machines"]);
    expect(new Headers(fetcher.mock.calls[0][1]?.headers).get("Authorization")).toBe("Bearer jd_browser");
    expect(storedCredentials()).toEqual({ token: device.token, tokenId: "" });
  });
});

describe("deviceName", () => {
  it("names the browser and the day it signed in", () => {
    vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0 Safari/537.36" });
    const name = deviceName(new Date(2026, 10, 6));
    expect(name).toContain("Chrome · Mac");
    expect(name).toMatch(/6/);
  });
});

describe("takeToken", () => {
  it("takes a pairing code from a pasted or opened link and cleans the URL", () => {
    const link = "https://hub.example.com/?pair=jp_example&tab=devices#top";
    expect(pairToken(link)).toBe("jp_example");
    expect(takeToken(link)).toEqual({ token: "jp_example", rest: "/?tab=devices#top" });
  });
  it("takes the token from the query and keeps the rest of the link", () => {
    expect(takeToken("http://hub.example:18660/s/m1/abc?token=t0k&tab=x#top")).toEqual({ token: "t0k", rest: "/s/m1/abc?tab=x#top" });
    expect(takeToken("http://hub.example:18660/?token=t0k")).toEqual({ token: "t0k", rest: "/" });
  });
  it("takes it from the fragment too", () => {
    expect(takeToken("http://hub.example:18660/persona#token=t0k")).toEqual({ token: "t0k", rest: "/persona" });
    expect(takeToken("http://hub.example:18660/persona#a=1&token=t0k")).toEqual({ token: "t0k", rest: "/persona#a=1" });
  });
  it("leaves links without one alone, and strips an empty one", () => {
    expect(takeToken("http://hub.example:18660/settings?tab=models")).toBeNull();
    expect(takeToken("http://hub.example:18660/?token=")).toEqual({ token: "", rest: "/" });
  });
});
