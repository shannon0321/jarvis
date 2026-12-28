// @vitest-environment jsdom
import { afterEach, beforeAll, beforeEach, describe, expect, it, type Mock, vi } from "vitest";
import {
  actionLabel,
  ACTIONS,
  currentReadiness,
  type HelpTopic,
  type Readiness,
  refreshReadiness,
  resetReadiness,
  runAction,
  turnErrorFix,
} from "./readiness";
import { resetMainRecovery } from "./main-recovery";
import { parse } from "./router";
import { TABS } from "../views/settings/nav";
import { strategy } from "./sw-routes";
import { getState } from "./store";
import { toast } from "./toast";
import { isolateBlock } from "../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
const toastSetupComplete = vi.hoisted(() => vi.fn());
vi.mock("./toast", async (importOriginal) => swapped.mock("./toast", await importOriginal<object>(), ["toast"]));

// Every button a readiness card or a turn error's card can draw leads somewhere that exists: a page of this app, the
// hub's admin page, or a handler of the page (help, confirm, the chat's model panel), and "Revert to last working" puts
// the main chat back on its last working setup and tries it.
describe("actions", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./toast", await (async (actual) => ({ ...(await actual<typeof import("./toast")>()), toast: vi.fn() }))(<T,>() => vi.importActual<T>("./toast")));
  });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const snapshot = { launcher: "team-relay", model: "example-model", effort: "high", machine_id: "m1" };

  const recovery = { current: snapshot, last_known_good: { ...snapshot, model: "older-model", at: "2026-12-16T08:00:00Z" }, probation: null, can_revert: true };

  const readiness: Readiness = {
    version: 1, mode: "full", ready: true, next: null, machine: null, launcher: "team-relay", steps: [{ id: "model", state: "ok" }],
    probe: { ok: true, answer: "ok" }, dismissed: false, checked_at: "2026-12-17T08:00:00Z",
  };

  let requests: { path: string; method: string; body?: unknown }[];

  let revertStatus: number;

  beforeEach(() => {
    history.replaceState(null, "", "/");
    requests = [];
    revertStatus = 200;
    Object.assign(getState(), { features: ["assistant_readiness"] });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), location.origin);
      const method = init?.method ?? "GET";
      requests.push({ path: url.pathname + url.search, method, body: init?.body ? JSON.parse(String(init.body)) : undefined });
      if (url.pathname === "/api/v1/assistant/recovery/revert") {
        return revertStatus === 200 ? json({ reverted: true, recovery: { ...recovery, can_revert: false } }) : json({ error: "nothing to revert", code: "nothing_to_revert" }, revertStatus);
      }
      if (url.pathname === "/api/v1/assistant/readiness") return json(readiness);
      return json({ error: "not found", code: "not_found" }, 404);
    }));
    vi.stubGlobal("open", vi.fn());
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    resetReadiness();
    resetMainRecovery();
    Object.assign(getState(), { features: [] });
    history.replaceState(null, "", "/");
  });

  const settled = () => vi.waitFor(() => expect(requests.length).toBeGreaterThan(0));

  /** The page an address opens: a route of the app's router, never its "not found"; Settings only on a tab it has. */
  function opensPage(address: string): string {
    const [path, search = ""] = address.split("?");
    const route = parse(path, search ? `?${search}` : "");
    expect(route.name, address).not.toBe("not-found");
    if (route.name === "settings") expect(TABS, address).toContain(new URLSearchParams(search).get("tab"));
    return route.name;
  }

  describe("every readiness action", () => {
    type Seen = { onHelp: Mock<(topic: HelpTopic) => void>; onConfirm: Mock<() => void>; onPickModel: Mock<() => boolean> };
    // What each action id is expected to do; a new id in ACTIONS fails the first test until it is listed here.
    const expected: Record<string, (seen: Seen) => Promise<void> | void> = {
      add_computer: ({ onHelp }) => expect(onHelp).toHaveBeenCalledWith("add_computer"),
      wake_computer: ({ onHelp }) => expect(onHelp).toHaveBeenCalledWith("wake_computer"),
      login_claude: ({ onHelp }) => expect(onHelp).toHaveBeenCalledWith("login_claude"),
      confirm_computer: ({ onConfirm }) => expect(onConfirm).toHaveBeenCalledTimes(1),
      connect_model: () => expect(opensPage(location.pathname + location.search)).toBe("settings"),
      edit_provider: () => {
        expect(opensPage(location.pathname + location.search)).toBe("settings");
        expect(new URLSearchParams(location.search).get("launcher")).toBe("team-relay");
      },
      main_chat_model: () => expect(location.pathname + location.search).toBe("/settings?tab=models"),
      pick_model: ({ onPickModel }) => expect(onPickModel).toHaveBeenCalledTimes(1),
      test_assistant: async () => {
        await settled();
        expect(requests[0]).toMatchObject({ path: "/api/v1/assistant/readiness?probe=1", method: "GET" });
      },
      revert_main_model: async () => {
        await settled();
        expect(requests[0]).toMatchObject({ path: "/api/v1/assistant/recovery/revert", method: "POST", body: {} });
      },
      enable_tls: () => expect(window.open).toHaveBeenCalledWith("/admin", "_blank", "noopener,noreferrer"),
      open_admin: () => expect(window.open).toHaveBeenCalledWith("/admin", "_blank", "noopener,noreferrer"),
    };

    it("is listed here, with a label of its own", () => {
      expect(Object.keys(expected).sort()).toEqual([...ACTIONS].sort());
      for (const id of ACTIONS) expect(actionLabel(id), id).not.toBe(id);
    });

    it.each([...ACTIONS])("%s leads to a page of the app or a handler of the page", async (id) => {
      const seen: Seen = { onHelp: vi.fn<(topic: HelpTopic) => void>(), onConfirm: vi.fn<() => void>(), onPickModel: vi.fn(() => true) };
      runAction(id, { launcher: "team-relay", ...seen });
      await expected[id](seen);
    });

    it("leads to a page of the app without the page's own handlers", () => {
      runAction("confirm_computer", { onHelp: vi.fn() });
      expect(opensPage(location.pathname)).toBe("machines");
      runAction("pick_model", { onHelp: vi.fn() });
      expect(location.pathname + location.search).toBe("/settings?tab=models");
      history.replaceState(null, "", "/");
      runAction("pick_model", { onHelp: vi.fn(), onPickModel: () => false });
      expect(location.pathname + location.search).toBe("/settings?tab=models");
      runAction("edit_provider", { onHelp: vi.fn() });
      expect(opensPage(location.pathname + location.search)).toBe("settings");
      runAction("connect_model", { onHelp: vi.fn() });
      expect(location.pathname + location.search).toBe("/settings?tab=models&add=1");
    });

    it("opens the hub's admin page, which the service worker leaves to the hub", () => {
      runAction("open_admin", { onHelp: vi.fn() });
      const [address] = vi.mocked(window.open).mock.calls[0] as [string];
      expect(strategy(new URL(address, location.origin), location.origin, "GET", "navigate")).toBe("pass");
    });
  });

  describe("revert to last working", () => {
    it("puts the main chat back, says so and tries the setup at once", async () => {
      runAction("revert_main_model", { onHelp: vi.fn() });
      await vi.waitFor(() => expect(toast).toHaveBeenCalledWith("Persona 已恢复到上次可用的配置。", "ok"));
      await vi.waitFor(() => expect(currentReadiness()?.probe?.ok).toBe(true));
      expect(requests.map((r) => `${r.method} ${r.path}`)).toEqual(["POST /api/v1/assistant/recovery/revert", "GET /api/v1/assistant/readiness?probe=1"]);
    });

    it("says when there is nothing to go back to, and asks the readiness again without a try", async () => {
      revertStatus = 409;
      runAction("revert_main_model", { onHelp: vi.fn() });
      await vi.waitFor(() => expect(toast).toHaveBeenCalledWith("没有可以恢复的上次可用配置。", "info"));
      await vi.waitFor(() => expect(requests).toHaveLength(2));
      expect(requests[1]).toMatchObject({ path: "/api/v1/assistant/readiness", method: "GET" });
    });

    it("says why another failure did not revert, and tries nothing", async () => {
      revertStatus = 500;
      runAction("revert_main_model", { onHelp: vi.fn() });
      await vi.waitFor(() => expect(toast).toHaveBeenCalledWith(expect.stringMatching(/^没能恢复：/), "error"));
      expect(requests.map((r) => r.path)).toEqual(["/api/v1/assistant/recovery/revert"]);
    });

    it("is offered beside the fix of a turn error a working setup can fix, never instead of it", () => {
      expect(turnErrorFix("auth_failed", "team-relay")).toMatchObject({ action: "edit_provider", revert: true });
      expect(turnErrorFix("model_route", "team-relay")).toMatchObject({ action: "pick_model", revert: true });
      expect(turnErrorFix("not_logged_in", "claude")).toMatchObject({ action: "connect_model", revert: true });
      expect(turnErrorFix("not_logged_in", "team-relay")).toMatchObject({ action: "connect_model", revert: true });
      expect(turnErrorFix("not_logged_in")).toMatchObject({ action: "connect_model", revert: true });
      expect(turnErrorFix("tool_search_unsupported")?.revert).toBeUndefined();
    });
  });
});

// Setup completion updates readiness without promotion or browser-local launch tracking.
describe("setup complete", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./toast", await (async (original) => ({ ...(await original<typeof import("./toast")>()), toast: toastSetupComplete }))(<T,>() => vi.importActual<T>("./toast")));
  });

  const readiness = (ready: boolean, firstAnswered: boolean): Readiness => ({
    version: 1, mode: ready ? "full" : "setup", ready, next: ready && firstAnswered ? null : ready ? "first_message" : "model",
    machine: null, launcher: "claude", dismissed: false, checked_at: "2026-11-13T00:00:00Z",
    steps: [{ id: "model", state: ready ? "ok" : "todo" }, { id: "first_message", state: firstAnswered ? "ok" : "todo" }],
  });

  afterEach(() => {
    resetReadiness();
    localStorage.clear();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    toastSetupComplete.mockClear();
  });

  describe("setup completes without promotion", () => {
    for (const legacy of [null, JSON.stringify({ launches: 20, threshold: 20, done: false, welcomed: false }), "{damaged"]) {
      it(`does not show a toast or track setup with ${legacy === null ? "fresh" : legacy.startsWith("{damaged") ? "damaged" : "old"} prompt storage`, async () => {
        Object.assign(getState(), { features: ["assistant_readiness"] });
        localStorage.clear();
        if (legacy !== null) localStorage.setItem("persona.starPrompt", legacy);
        const storage = vi.spyOn(Storage.prototype, "setItem");
        const open = vi.spyOn(window, "open").mockReturnValue(null);
        const changed = vi.fn();
        const next = [readiness(true, false), readiness(true, true)];
        vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(next.shift()), { status: 200, headers: { "Content-Type": "application/json" } })));
        resetReadiness(readiness(false, false));
        window.addEventListener("storage", changed);
        try {
          await refreshReadiness({ changed: true });
          await refreshReadiness({ changed: true });
          // A removed lazy prompt must not appear on a later task, either.
          await vi.dynamicImportSettled();
          expect(toastSetupComplete).not.toHaveBeenCalled();
          expect(open).not.toHaveBeenCalled();
          expect(storage).not.toHaveBeenCalled();
          expect(changed).not.toHaveBeenCalled();
          expect(localStorage.getItem("persona.starPrompt")).toBe(legacy);
          expect(fetch).toHaveBeenCalledTimes(2);
        } finally {
          window.removeEventListener("storage", changed);
        }
      });
    }
  });
});
