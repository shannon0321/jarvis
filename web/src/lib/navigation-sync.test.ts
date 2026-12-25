// @vitest-environment jsdom
// The hub's arrangement of the extensions' cards (lib/navigation-sync.ts): read at each hello that did not resume and
// followed on its pushes into a copy per hub and sign-in (lib/overview-cards.ts), which stays where the hub has none.
// Nothing is written back.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setImmediate } from "node:timers/promises";

// navigation-sync listens to hub events. The mock below keeps that boundary without rebuilding store's entire module
// graph on every simulated reload; the rest of navigation-sync and overview-cards stays real.
const hubListeners = vi.hoisted(() => new Map<string, Set<(msg: Record<string, unknown>) => void>>());
vi.mock("./store", () => ({
  onHubEvent: (type: string, listener: (msg: Record<string, unknown>) => void) => {
    if (!hubListeners.has(type)) hubListeners.set(type, new Set());
    hubListeners.get(type)!.add(listener);
    return () => void hubListeners.get(type)?.delete(listener);
  },
}));
// Reuse the real HTTP and account-scope modules. They read the current credentials
// from storage, while every page must reload navigation and its own overview state.
vi.mock("./api", () => vi.importActual("./api"));
vi.mock("./feed-cache", () => vi.importActual("./feed-cache"));
import "./navigation-sync";

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor(public url: string) {
    Socket.last = this;
  }
  send() {}
  close() {
    this.readyState = 3;
  }
  push(value: unknown) {
    const message = value as Record<string, unknown>;
    hubListeners.get(String(message.type))?.forEach((listener) => listener(message));
  }
}

// the made-up hub's answer to the next reads
let answer: () => Response | Promise<Response>;

beforeEach(() => {
  vi.resetModules();
  hubListeners.clear();
  localStorage.clear();
  localStorage.setItem("persona.token", "test-token");
  history.replaceState(null, "", "/");
  answer = () => Response.json({});
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (input: string) => (new URL(String(input), location.href).pathname === "/api/v1/navigation" ? answer() : Response.json({}))));
});

afterEach(() => {
  // the hub only hears reads
  expect(vi.mocked(fetch).mock.calls.filter(([, i]) => ((i as RequestInit | undefined)?.method ?? "GET") !== "GET")).toEqual([]);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

// Let the fetch and response promise chains finish before the next hub event.
const flush = () => setImmediate();

const MINE = [{ extension: "example-quota", id: "left", span: "full" as const }, { extension: "example-gateway", id: "today", hidden: true }];
const NEWER = [{ extension: "example-today", id: "needs", hidden: true }];
const has = (overview: unknown) => () => Response.json({ overview });
const reads = () => vi.mocked(fetch).mock.calls.filter(([u]) => String(u).includes("/navigation")).length;
/** The next read is answered with `overview` only once the returned function is called. */
function hold(overview: unknown) {
  let release!: () => void;
  const held = new Promise<void>((r) => (release = r));
  answer = async () => (await held, Response.json({ overview }));
  return async () => (release(), await flush());
}

/** This page's modules as a fresh load has them. */
async function load() {
  await import("./navigation-sync");
  const cards = await import("./overview-cards");
  const feed = await import("./feed-cache");
  const socket = new Socket("ws://test");
  const hello = async (extra: Record<string, unknown> = {}) => {
    socket.push({ type: "hello", features: [], ...extra });
    await flush();
  };
  const push = (msg: Record<string, unknown>) => socket.push({ type: "navigation", ...msg });
  // this browser's copy is kept per hub and sign-in (lib/feed-cache.ts scopedKey): its key under the current one
  const copyKey = () => feed.scopedKey(feed.feedCacheScope(), "overview.cards")!;
  const copy = () => JSON.parse(localStorage.getItem(copyKey()) ?? "null") as unknown;
  return { cards, hello, push, copy, copyKey, prefs: cards.getOverviewPrefs };
}

const signInAgain = () => localStorage.setItem("persona.token", "another-token");

describe("the extension cards' arrangement from the hub", () => {
  it("is adopted at a hello and on a push, an empty one too", async () => {
    answer = has(MINE);
    const page = await load();
    await page.hello();
    expect(page.prefs()).toEqual(MINE);
    expect(page.copy()).toEqual(MINE);
    page.push({ overview: NEWER });
    expect(page.copy()).toEqual(NEWER);
    page.push({ pages: {} });
    expect(page.prefs()).toEqual(NEWER);
    page.push({ overview: [] });
    expect(page.prefs()).toEqual([]);
    expect(page.copy()).toBeNull();
  });

  it("is read as its cards alone where it names sections", async () => {
    answer = has([{ section: "in_progress" }, MINE[0]]);
    const page = await load();
    await page.hello();
    expect(page.prefs()).toEqual([MINE[0]]);
  });

  it("is not read again at a resumed hello", async () => {
    const page = await load();
    await page.hello({ resumed: true });
    expect(reads()).toBe(0);
  });

  it.each([
    ["no arrangement in the answer", () => Response.json({})],
    ["no such route", () => Response.json({ error: "not found" }, { status: 404 })],
    ["a failed read", () => Response.json({ error: "down" }, { status: 502 })],
  ])("leaves the copy here with %s", async (_, reply) => {
    const page = await load();
    page.cards.adoptOverview(MINE);
    answer = reply;
    await page.hello();
    expect(reads()).toBe(1);
    expect(page.copy()).toEqual(MINE);
  });

  it("drops an answer a newer hello or a newer push overtook", async () => {
    const page = await load();
    let read = hold(MINE);
    await page.hello();
    answer = has(NEWER);
    await page.hello();
    await read();
    expect(page.prefs()).toEqual(NEWER);
    read = hold(MINE);
    await page.hello();
    page.push({ overview: [] });
    await read();
    expect(page.prefs()).toEqual([]);
  });

  it("drops an answer and the old socket's pushes after another sign-in", async () => {
    const page = await load();
    const read = hold(MINE);
    await page.hello();
    signInAgain();
    await read();
    page.push({ overview: MINE });
    expect(page.prefs()).toEqual([]);
    expect(page.copy()).toBeNull();
    answer = has(NEWER);
    await page.hello();
    expect(page.copy()).toEqual(NEWER);
  });

  it("is not drawn under another account or hub in this browser", async () => {
    answer = has(MINE);
    const page = await load();
    await page.hello();
    signInAgain();
    expect(page.prefs()).toEqual([]);
  });

  it("is picked up from another tab's change to the copy", async () => {
    const page = await load();
    expect(page.prefs()).toEqual([]);
    localStorage.setItem(page.copyKey(), JSON.stringify(NEWER));
    window.dispatchEvent(new StorageEvent("storage", { key: page.copyKey() }));
    expect(page.prefs()).toEqual(NEWER);
  });
});
