// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../lib/api";
import { resetManagerChoice, settleRosterDefault } from "../lib/manager-choice";
import { resetRoster } from "../lib/managers";
import { t } from "../i18n";
import { loadPages } from "../lib/lazy-page";
import { Settings } from "./Settings";
import { isolateBlock, patched } from "../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
const launcherStaleStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  launcherStaleStubs.matchMedia = (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} });
});
import { LauncherDetails } from "./settings/models/LauncherDetails";
const retryStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  retryStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
  retryStubs.isSecureContext = true;
});
type Pending = { resolve: (value: unknown) => void; reject: (error: unknown) => void };
const hub = vi.hoisted(() => ({ path: "", pending: [] as Pending[] }));
vi.mock("../lib/api", async (importOriginal) => swapped.mock("../lib/api", await importOriginal<object>(), ["api"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A launcher's technical details, in place: what is done there is done to the launcher they are of.
// Settings' categories are chunks of their own, whose dialogs register theirs as they load: two rounds bring all.
beforeAll(async () => { await loadPages(); await loadPages(); });

describe("launcher details", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../lib/api")>()),
      api: vi.fn((path: string, init?: { method?: string }) => new Promise((resolve) => pending.push({ path, method: init?.method ?? "GET", resolve }))),
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = launcherStaleStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Pending = { path: string; method: string; resolve: (v: unknown) => void };

  const pending: Pending[] = [];

  const launcher = (name: string) => ({ launcher: { name, source: "persona", kind: "api", model: `model-${name}`, base_url: "https://api.example.com" } });

  const answer = async (path: string, method: string, v: unknown) => {
    const i = pending.findIndex((p) => p.path === path && p.method === method);
    expect(i).toBeGreaterThanOrEqual(0);
    const [p] = pending.splice(i, 1);
    await act(async () => p.resolve(v));
  };

  const button = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.includes(text))!;

  let root: Root;

  const show = (name: string) => act(() => root.render(<LauncherDetails key={name} name={name} onChanged={() => {}} onEdit={() => {}} onCopyLink={() => {}} />));

  beforeEach(() => {
    pending.length = 0;
    const host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    document.body.innerHTML = "";
  });

  describe("of one launcher after another", () => {
    it("keeps the launcher it shows when the one before answers last, and deletes that one", async () => {
      show("a");
      show("b");
      await answer("/launchers/b", "GET", launcher("b"));
      await answer("/launchers/a", "GET", launcher("a")); // the slow one, last
      expect(document.body.textContent).toContain("model-b");
      expect(document.body.textContent).not.toContain("model-a");

      act(() => button("删除供应商").click());
      act(() => button("确认删除").click());
      expect(pending.map((p) => `${p.method} ${p.path}`)).toContain("DELETE /launchers/b");
      expect(pending.map((p) => `${p.method} ${p.path}`)).not.toContain("DELETE /launchers/a");
    });

    it("drops a test result that comes after switching to another launcher", async () => {
      show("a");
      await answer("/launchers/a", "GET", launcher("a"));
      act(() => button("测试").click());
      show("b");
      await answer("/launchers/b", "GET", launcher("b"));
      await answer("/launchers/a/check", "POST", { check: { ok: false, millis: 5, error: "check of a failed" } });
      expect(document.body.textContent).toContain("model-b");
      expect(document.body.textContent).not.toContain("check of a failed");
    });

    it("lists what still names an rc-file launcher when its hide is confirmed (#4661)", async () => {
      show("wrap");
      await answer("/launchers/wrap", "GET", { launcher: { name: "wrap", source: "zshrc", model: "" } });
      act(() => button("在 Persona 里隐藏").click());
      await answer("/launchers/wrap/uses", "GET", { uses: ["主对话", "档位 review"] });
      expect(document.body.textContent).toContain("仍在使用它的有：主对话, 档位 review");
      expect(button("确认隐藏")).toBeTruthy();
    });
  });
});

// A failed settings read can be retried in place, including a second failure and a slow response (#4493).
describe("retry", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/api", await (async (original) => ({
      ...(await original<typeof import("../lib/api")>()),
      api: (path: string) => {
        if (path === hub.path) return new Promise((resolve, reject) => hub.pending.push({ resolve, reject }));
        if (path === "/managers") return Promise.reject(new ApiError(404, "not found", {}));
        // The hub page's download mirrors load on their own; answer them so only the updater is under test.
        if (path === "/model-config") return Promise.resolve({ purposes: [], providers: [] });
        if (path.startsWith("/extensions/-/market-settings")) return Promise.resolve({ registry_mirror: "", catalog_mirror: "" });
        return Promise.resolve({});
      },
    }))(<T,>() => vi.importActual<T>("../lib/api")));
  });

  beforeAll(() => {
    mediaStub.use = retryStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => patched(globalThis, "isSecureContext", () => {
    (globalThis as unknown as Record<string, unknown>).isSecureContext = retryStubs.isSecureContext;
  }));

  let root: Root;

  let host: HTMLDivElement;

  beforeEach(() => {
    localStorage.clear();
    resetManagerChoice();
    resetRoster();
    settleRosterDefault();
    hub.pending = [];
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  const retry = () => [...host.querySelectorAll("button")].find((button) => button.textContent === "重试");

  const fail = (index: number, error: Error) => act(async () => hub.pending[index].reject(error));

  const answer = (index: number, value: unknown) => act(async () => hub.pending[index].resolve(value));

  async function render(tab: string, path: string) {
    hub.path = path;
    history.replaceState(null, "", `/settings?tab=${tab}`);
    await act(async () => root.render(<Settings />));
  }

  describe("settings read retries", () => {
    it.each([
      { tab: "devices", path: "/auth/tokens", keepsError: true, result: { tokens: [{ id: "browser", name: "Example browser", kind: "web", role: "full" }], current: "browser" }, content: "Example browser" },
      { tab: "models", path: "/launchers", keepsError: false, result: { launchers: [{ name: "example", display_name: "Example provider", source: "persona" }] }, content: "Claude" },
    ])("retries $tab without changing categories and can recover after another failure", async ({ tab, path, keepsError, result, content }) => {
      await render(tab, path);
      expect(host.textContent).toContain(t("common.loading"));
      expect(retry()).toBeUndefined();
      expect(hub.pending).toHaveLength(1);

      await fail(0, new Error("hub unavailable"));
      expect(host.textContent).toContain("hub unavailable");
      expect(retry()).toBeDefined();
      expect(retry()!.disabled).toBe(false);

      await act(async () => retry()!.click());
      expect(hub.pending).toHaveLength(2);
      if (keepsError) {
        expect(retry()!.disabled).toBe(true);
        await act(async () => retry()!.click());
        expect(hub.pending).toHaveLength(2);
      } else {
        expect(retry()).toBeUndefined();
        expect(host.textContent).not.toContain("hub unavailable");
        expect(host.textContent).toContain(t("common.loading"));
      }

      await fail(1, new Error("still unavailable"));
      expect(host.textContent).toContain("still unavailable");
      expect(host.textContent).not.toContain("hub unavailable");
      expect(retry()!.disabled).toBe(false);

      await act(async () => retry()!.click());
      expect(hub.pending).toHaveLength(3);
      await answer(2, result);
      expect(host.textContent).toContain(content);
      expect(host.textContent).not.toContain("still unavailable");
      expect(retry()).toBeUndefined();
      expect(location.search).toBe(`?tab=${tab}`);
    });
  });
});
