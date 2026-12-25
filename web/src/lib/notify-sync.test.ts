// @vitest-environment jsdom
// lib/notify.ts against the hub and the other tabs (#2971): a browser without
// storage, the prefs and the front tab shared between tabs, one notification per event.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getToken, handleUnauthorized, setToken } from "./api";
import * as n from "./notify";

const read = vi.fn<typeof fetch>();

beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal("fetch", read.mockReset());
  n._setTabId("tab-me");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("notification preferences belong to the login that requested them", () => {
  const initial: n.NotifyPrefs = { input: true, done: "long", muted_managers: [] };
  const next: n.NotifyPrefs = { input: true, done: "off", muted_managers: ["example-new"] };

  beforeEach(async () => {
    setToken("test-token-a");
    read.mockResolvedValueOnce(Response.json(initial));
    await n.loadNotifyPrefs();
    read.mockClear();
  });

  afterEach(() => {
    handleUnauthorized(() => {});
    setToken("");
  });

  it.each([200, 401])("ignores a late %i after re-pairing without changing the cache or signing out", async (status) => {
    const unauthorized = vi.fn(() => setToken(""));
    handleUnauthorized(unauthorized);
    // Hold the old response even if the client aborts. Exercise the real REST client's login check.
    let finish!: (response: Response) => void;
    read.mockReturnValueOnce(new Promise<Response>((resolve) => { finish = resolve; }))
      .mockResolvedValueOnce(Response.json(next));
    const old = expect(n.loadNotifyPrefs()).rejects.toMatchObject({ name: "AbortError" });
    setToken("test-token-b");
    await n.loadNotifyPrefs();
    const cached = localStorage.getItem("persona.notifyPrefs");
    finish(Response.json(status === 401 ? { error: "invalid token" } : { ...initial, input: false }, { status }));
    await old;
    expect(cached).toBe(JSON.stringify(n.normalize(next)));
    expect(read.mock.calls.map(([, init]) => new Headers(init?.headers).get("Authorization")))
      .toEqual(["Bearer test-token-a", "Bearer test-token-b"]);
    expect(unauthorized).not.toHaveBeenCalled();
    expect(getToken()).toBe("test-token-b");
    expect(n.notifyPrefs()).toEqual(n.normalize(next));
    expect(localStorage.getItem("persona.notifyPrefs")).toBe(cached);
  });

  it("still signs out on a current login's 401", async () => {
    const unauthorized = vi.fn(() => setToken(""));
    handleUnauthorized(unauthorized);
    read.mockResolvedValueOnce(Response.json({ error: "invalid token" }, { status: 401 }));
    await expect(n.loadNotifyPrefs()).rejects.toMatchObject({ name: "AbortError" });
    expect(unauthorized).toHaveBeenCalledOnce();
    expect(getToken()).toBe("");
  });
});

describe("设备 id", () => {
  it("存在这个浏览器里，每次一样", () => {
    const a = n.deviceId();
    expect(a.kept).toBe(true);
    expect(a.id).toMatch(/^web-/);
    expect(n.deviceId().id).toBe(a.id);
  });

  it("没有存储时是这一页自己的，不发给 hub，也不和别的浏览器共用一个 id", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    const id = n.deviceId();
    expect(id.kept).toBe(false);
    expect(id.id).not.toBe("web");
    await n.loadNotifyPrefs();
    expect(read).not.toHaveBeenCalled();
  });
});

describe("标签页之间", () => {
  it("ignores malformed preference events and only retains numeric cross-tab claims", () => {
    const change = (prefs: string) => {
      localStorage.setItem("persona.notifyPrefs", prefs);
      window.dispatchEvent(new StorageEvent("storage", { key: "persona.notifyPrefs" }));
    };
    change('{"input":false,"done":"off"}');
    expect(n.notifyPrefs()).toMatchObject({ input: false, done: "off" });
    change("[]");
    expect(n.notifyPrefs()).toMatchObject({ input: false, done: "off" });
    localStorage.setItem("persona.frontTab", '{"at":1000}');
    expect(n.otherTabInFront(1001)).toBe(false);
    localStorage.setItem("persona.notified", '{"valid":1000,"bad":"1000"}');
    expect(n.claimNotification("new", 1001)).toBe(true);
    expect(localStorage.getItem("persona.notified")).toBe('{"new":1001,"valid":1000}');
    expect(n.claimNotification("valid", 1001)).toBe(false);
  });

  it("另一个标签页在前台时算在前台；它走开或太久没说话就不算", () => {
    const t0 = 1_000_000;
    n._setTabId("tab-a");
    n.markFront(true, t0);
    n._setTabId("tab-b");
    expect(n.otherTabInFront(t0 + 1000)).toBe(true);
    expect(n.otherTabInFront(t0 + n.FRONT_FRESH_MS)).toBe(false);
    n.markFront(false, t0); // b was not the one in front: a's mark stays
    expect(n.otherTabInFront(t0 + 1000)).toBe(true);
    n._setTabId("tab-a");
    expect(n.otherTabInFront(t0 + 1000)).toBe(false); // itself
    n.markFront(false, t0 + 2000);
    n._setTabId("tab-b");
    expect(n.otherTabInFront(t0 + 3000)).toBe(false);
  });

  it("同一件事只有先到的标签页发通知", () => {
    const t0 = 2_000_000;
    n._setTabId("tab-a");
    expect(n.claimNotification("m/s#needs", t0)).toBe(true);
    n._setTabId("tab-b");
    expect(n.claimNotification("m/s#needs", t0 + 300)).toBe(false);
    expect(n.claimNotification("m/s#finished", t0 + 300)).toBe(true);
    expect(n.claimNotification("m/s#needs", t0 + n.NOTIFIED_WINDOW_MS + 1)).toBe(true);
  });
});
