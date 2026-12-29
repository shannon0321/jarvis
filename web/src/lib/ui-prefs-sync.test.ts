// @vitest-environment jsdom
// The browser preferences every device follows (lib/ui-prefs-sync.ts): the hub's values kept here at the hello and on its
// pushes, a change made here sent on the revision it was read at and made again on a newer one when another device was
// first, this browser's values handed to a hub that has none, and a hub without the feature or a browser set to "this
// device only" keeping them here alone.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setImmediate } from "node:timers/promises";
import samples from "../../../spec/fixtures/wire/ui_prefs.json";
import type { UIPrefs, UIPrefsDoc } from "./types";

const hubListeners = vi.hoisted(() => new Map<string, Set<(msg: Record<string, unknown>) => void>>());
vi.mock("./store", () => ({
  onHubEvent: (type: string, listener: (msg: Record<string, unknown>) => void) => {
    if (!hubListeners.has(type)) hubListeners.set(type, new Set());
    hubListeners.get(type)!.add(listener);
    return () => void hubListeners.get(type)?.delete(listener);
  },
}));
vi.mock("./api", () => vi.importActual("./api"));

// what the made-up hub keeps, and what it was sent
let hub: UIPrefsDoc;
let puts: { revision: number; prefs: UIPrefs }[];
let reads: number;

beforeEach(() => {
  vi.resetModules();
  hubListeners.clear();
  localStorage.clear();
  localStorage.setItem("persona.token", "test-token");
  hub = { revision: 0, prefs: {} };
  puts = [];
  reads = 0;
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {} }));
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const url = new URL(String(input), location.href);
      if (url.pathname !== "/api/v1/ui/prefs") return Response.json({});
      if (init?.method !== "PUT") {
        reads++;
        return Response.json(hub);
      }
      const body = JSON.parse(String(init.body)) as { revision: number; prefs: UIPrefs };
      puts.push(body);
      if (body.revision !== hub.revision) return Response.json({ code: "ui_prefs_stale", error: "stale" }, { status: 409 });
      hub = { revision: hub.revision + 1, prefs: body.prefs };
      return Response.json(hub);
    }),
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const flush = async () => {
  for (let i = 0; i < 6; i++) await setImmediate();
};

async function load(features = ["ui_prefs_v1", "ui_model_favorite_speed_v1"]) {
  await import("./ui-prefs-sync");
  const prefs = await import("./ui-prefs");
  const hello = async (extra: Record<string, unknown> = {}) => {
    hubListeners.get("hello")?.forEach((l) => l({ type: "hello", features, ...extra }));
    await flush();
  };
  const push = async (msg: Record<string, unknown>) => {
    hubListeners.get(String(msg.type))?.forEach((l) => l(msg));
    await flush();
  };
  return { prefs, hello, push };
}

const event = samples.find((s) => s.name === "ui_prefs_event")!.input as Record<string, unknown>;

describe("the browser preferences every device follows", () => {
  it("takes the account's theme and terminal at the hello, and the hub's push of a change live", async () => {
    hub = { revision: 0, prefs: {} };
    const { hello, push } = await load();
    await hello();
    expect(puts).toEqual([]); // nothing kept here: nothing to hand over
    await import("../views/theme"); // the page's theme, which follows the stored choice
    document.documentElement.classList.remove("dark");
    const told: string[] = [];
    addEventListener("storage", (e) => told.push(String(e.key)));
    await push(event); // the wire sample: another device's change at revision 1
    expect(localStorage.getItem("persona.theme")).toBe("dark");
    expect(localStorage.getItem("persona.terminal.fontSize")).toBe("15");
    expect(localStorage.getItem("persona.terminal.cursorStyle")).toBe("bar");
    expect(localStorage.getItem("persona.diff.mode")).toBe("split");
    expect(JSON.parse(localStorage.getItem("persona.modelPanel..agent.favorites")!)).toEqual([
      { uid: "fav-1", provider: "example", model: "example-large", effort: "high", speed: "ultrafast" },
    ]);
    expect(told).toEqual(expect.arrayContaining(["persona.theme", "persona.terminal.fontSize", "persona.diff.mode"]));
    expect(document.documentElement.classList.contains("dark")).toBe(true); // drawn at once
    // an older push changes nothing
    await push({ ...event, revision: 1, prefs: { theme: "light" } });
    expect(localStorage.getItem("persona.theme")).toBe("dark");
  });

  it("accepts a newer explicit Standard after a push of Ultrafast", async () => {
    const { hello, push, prefs } = await load();
    await hello();
    await push(event);
    const first = (event.prefs as UIPrefs).model_favorites!.agent![0];
    const standard = { ...first, speed: "standard" };
    hub = { revision: 2, prefs: { model_favorites: { agent: [standard] } } };
    await push({ type: "ui_prefs", ...hub });
    expect(JSON.parse(localStorage.getItem("persona.modelPanel..agent.favorites")!)).toEqual([standard]);
    localStorage.setItem("persona.theme", "dark");
    prefs.uiPrefChanged();
    await flush();
    expect(puts[0]?.prefs.model_favorites?.agent).toEqual([standard]);
  });

  it("reads the account's values at the hello over what this browser kept", async () => {
    localStorage.setItem("persona.theme", "light");
    localStorage.setItem("persona.terminal.wrap", "1");
    hub = { revision: 4, prefs: { theme: "dark", terminal: { font_size: 11, key_bar: false }, lists: { todos_grouping: "folder" } } };
    const { hello } = await load();
    await hello();
    expect(localStorage.getItem("persona.theme")).toBe("dark");
    expect(localStorage.getItem("persona.terminal.fontSize")).toBe("11");
    expect(localStorage.getItem("persona.terminal.keyBar")).toBe("0");
    expect(localStorage.getItem("persona.terminal.wrap")).toBeNull(); // not set on the account: the default
    expect(localStorage.getItem("persona.todos.grouping")).toBe("folder");
    expect(puts).toEqual([]);
  });

  it("sends a change made here on the revision it was read at", async () => {
    hub = { revision: 3, prefs: { theme: "light", layout: { sidebar_width: 300 } } };
    const { hello } = await load();
    await hello();
    const { setTheme } = await import("../views/theme");
    setTheme("dark");
    await flush();
    expect(puts).toEqual([{ revision: 3, prefs: { theme: "dark", layout: { sidebar_width: 300 } } }]);
    expect(hub.revision).toBe(4);
  });

  it("makes its change again on the newer revision when another device was first, keeping that device's", async () => {
    hub = { revision: 1, prefs: { theme: "light" } };
    const { prefs, hello } = await load();
    await hello();
    hub = { revision: 2, prefs: { theme: "light", diff: { mode: "split" } } }; // another device's change, its push not here yet
    localStorage.setItem("persona.terminal.fontSize", "16");
    prefs.uiPrefChanged();
    await flush();
    expect(puts.map((p) => p.revision)).toEqual([1, 2]);
    expect(hub).toMatchObject({ revision: 3, prefs: { theme: "light", diff: { mode: "split" }, terminal: { font_size: 16 } } });
    expect(localStorage.getItem("persona.diff.mode")).toBe("split");
    expect(localStorage.getItem("persona.terminal.fontSize")).toBe("16");
  });

  it("sends a change again by itself when the manager was away, so the next page does not undo it", async () => {
    hub = { revision: 4, prefs: { theme: "light" } };
    const { prefs, hello } = await load();
    await hello();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const answer = vi.mocked(fetch).getMockImplementation()!;
      vi.mocked(fetch).mockImplementation(async () => Response.json({ code: "assistant_offline", error: "offline" }, { status: 503 }));
      localStorage.setItem("persona.theme", "dark");
      prefs.uiPrefChanged();
      await flush();
      expect(hub.revision).toBe(4);
      vi.mocked(fetch).mockImplementation(answer);
      vi.advanceTimersByTime(10_000);
      await flush();
      expect(hub).toEqual({ revision: 5, prefs: { theme: "dark" } });
    } finally {
      vi.useRealTimers();
    }
  });

  it("hands this browser's values to a hub that has none yet", async () => {
    localStorage.setItem("persona.theme", "dark");
    localStorage.setItem("persona.code.wrap", "1");
    localStorage.setItem("persona.modelPanel..assistant.favorites", JSON.stringify([{ uid: "a", provider: "example", model: "small" }]));
    const { hello } = await load();
    await hello();
    expect(puts).toEqual([{ revision: 0, prefs: { theme: "dark", diff: { code_wrap: true },
      model_favorites: { assistant: [{ uid: "a", provider: "example", model: "small" }] } } }]);
  });

  it("keeps Ultrafast locally when an older manager syncs the same favorite", async () => {
    const key = "persona.modelPanel..assistant.favorites";
    const saved = { uid: "a", provider: "example", model: "small" };
    const local = { ...saved, speed: "ultrafast" };
    localStorage.setItem(key, JSON.stringify([local]));
    const { hello } = await load(["ui_prefs_v1"]);
    await hello();
    expect(puts).toEqual([{ revision: 0, prefs: { model_favorites: { assistant: [saved] } } }]);
    expect(JSON.parse(localStorage.getItem(key)!)).toEqual([local]);
    await hello();
    expect(JSON.parse(localStorage.getItem(key)!)).toEqual([local]);
    expect(puts).toHaveLength(1);
    await hello({ features: ["ui_prefs_v1", "ui_model_favorite_speed_v1"] });
    expect(puts[1]).toEqual({ revision: 1, prefs: { model_favorites: { assistant: [local] } } });
    expect(hub.prefs.model_favorites?.assistant).toEqual([local]);
  });

  it("keeps everything here with a hub without the feature", async () => {
    localStorage.setItem("persona.theme", "dark");
    const { prefs, hello, push } = await load([]);
    await hello();
    localStorage.setItem("persona.terminal.fontSize", "16");
    prefs.uiPrefChanged();
    await push(event);
    expect(fetch).not.toHaveBeenCalled();
    expect(localStorage.getItem("persona.theme")).toBe("dark");
    expect(localStorage.getItem("persona.diff.mode")).toBeNull();
  });

  it("this device only: keeps its own and sends nothing, and takes the account's again when it stops", async () => {
    localStorage.setItem("persona.theme", "light");
    hub = { revision: 2, prefs: { theme: "dark" } };
    const { prefs, hello, push } = await load();
    prefs.setDeviceOnly(true);
    await hello();
    expect(localStorage.getItem("persona.theme")).toBe("light");
    localStorage.setItem("persona.terminal.fontSize", "16");
    prefs.uiPrefChanged();
    await push({ type: "ui_prefs", revision: 3, prefs: { theme: "dark", diff: { mode: "split" } } });
    expect(puts).toEqual([]);
    expect(localStorage.getItem("persona.diff.mode")).toBeNull();
    prefs.setDeviceOnly(false);
    await flush();
    expect(localStorage.getItem("persona.theme")).toBe("dark");
    expect(localStorage.getItem("persona.diff.mode")).toBe("split");
    expect(localStorage.getItem("persona.terminal.fontSize")).toBeNull();
    expect(puts).toEqual([]);
    expect(reads).toBe(1);
  });
});
