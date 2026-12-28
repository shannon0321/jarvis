// Pins and mutes are optimistic and go to the hub as a whole PUT (#4190): a refresh() sent before a change does not
// put the old value back, and a failed change does not undo a later one.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("./toast", () => ({ toast: vi.fn() }));

import { flipMute, flipPin, flipSpacePin } from "./agent-actions";
import { NO_PINS } from "./pins";
import { getState, refresh, reset } from "./store";
import { set } from "./store-state";
import type { Session } from "./types";

const agent = (id: string): Session => ({ machine_id: "m", session_id: id, cwd: "/projects/demo", title: id, status: "idle" });

interface Held {
  method: string;
  path: string;
  answer: (body: unknown, status?: number) => void;
}

/** GET /pins, GET /mutes and every PUT wait until the test answers them; other paths answer at once. */
function heldHub(): Held[] {
  const held: Held[] = [];
  vi.stubGlobal("fetch", vi.fn().mockImplementation((url: string, init?: RequestInit) => {
    const path = url.replace(/^.*\/api\/v1/, "").split("?")[0]!;
    const method = init?.method ?? "GET";
    if (path !== "/pins" && path !== "/mutes") return Promise.resolve(new Response("{}", { status: 200 }));
    return new Promise<Response>((r) => held.push({ method, path, answer: (body, status = 200) => r(new Response(JSON.stringify(body), { status })) }));
  }));
  return held;
}

const find = (held: Held[], method: string, path: string, nth = 0) => held.filter((h) => h.method === method && h.path === path)[nth]!;
const settle = () => new Promise((r) => setTimeout(r, 0));

beforeEach(() => {
  reset();
  set({ pins: NO_PINS });
  vi.stubGlobal("localStorage", { getItem: () => "mock-token", setItem: () => {}, removeItem: () => {} });
});

afterEach(() => {
  vi.unstubAllGlobals();
  reset();
});

it("does not replace the hub's pin list before it has been read", async () => {
  reset();
  const held = heldHub();
  await flipPin(agent("a"));
  await flipSpacePin("m", "workspace");
  expect(held).toEqual([]);
});

describe("pins and mutes: an older answer does not undo a newer change", () => {
  it("a refresh() on its way when an agent is pinned does not unpin it", async () => {
    const held = heldHub();
    const slow = refresh();
    await settle();
    const pin = flipPin(agent("a"));
    await settle();
    find(held, "PUT", "/pins").answer({});
    await pin;
    find(held, "GET", "/pins").answer({ spaces: [], sessions: [] }); // what the hub had before the pin
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: [], allowed: [] });
    await slow;
    expect(getState().loaded).toBe(true);
    expect(getState().pins.sessions).toEqual(["m/a"]);
  });

  it("a refresh() on its way when an agent is muted does not unmute it", async () => {
    const held = heldHub();
    const slow = refresh();
    await settle();
    const mute = flipMute(agent("a"));
    await settle();
    find(held, "PUT", "/mutes").answer({});
    await mute;
    find(held, "GET", "/pins").answer({ spaces: [], sessions: [] });
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: [], allowed: [] });
    await slow;
    expect(getState().mutes.sessions).toEqual(["m/a"]);
  });

  it("a failed pin does not take away a later pin that went through", async () => {
    const held = heldHub();
    const first = flipPin(agent("a"));
    const second = flipPin(agent("b"));
    await settle();
    find(held, "PUT", "/pins", 1).answer({});
    await second;
    find(held, "PUT", "/pins", 0).answer({ error: "busy" }, 503);
    await first;
    expect([...getState().pins.sessions].sort()).toEqual(["m/a", "m/b"]);
  });

  it("a failed mute does not take away a later mute that went through", async () => {
    const held = heldHub();
    const first = flipMute(agent("a"));
    const second = flipMute(agent("b"));
    await settle();
    find(held, "PUT", "/mutes", 1).answer({});
    await second;
    find(held, "PUT", "/mutes", 0).answer({ error: "busy" }, 503);
    await first;
    expect(getState().mutes.sessions).toEqual(["m/a", "m/b"]);
  });

  it("the last change failing still puts back what was before it", async () => {
    const held = heldHub();
    const pin = flipPin(agent("a"));
    await settle();
    find(held, "PUT", "/pins").answer({ error: "busy" }, 503);
    await pin;
    expect(getState().pins.sessions).toEqual([]);
  });

  it("a refresh() with no change meanwhile takes the hub's pins and mutes", async () => {
    const held = heldHub();
    const r = refresh();
    await settle();
    find(held, "GET", "/pins").answer({ spaces: [], sessions: ["m/elsewhere"] });
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: ["m/quiet"], allowed: [] });
    await r;
    expect(getState().pins.sessions).toEqual(["m/elsewhere"]);
    expect(getState().mutes.sessions).toEqual(["m/quiet"]);
  });
});

describe("pins and mutes: a refresh() or failure that outlives the page's own changes", () => {
  it("a refresh() sent while a pin's PUT is still out does not unpin it, whichever the hub handled first", async () => {
    const held = heldHub();
    const pin = flipPin(agent("a"));
    await settle();
    const r = refresh();
    await settle();
    find(held, "GET", "/pins").answer({ spaces: [], sessions: [] }); // the hub read before it wrote
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: [], allowed: [] });
    await r;
    find(held, "PUT", "/pins").answer({});
    await pin;
    expect(getState().pins.sessions).toEqual(["m/a"]);
  });

  it("a refresh() of the old login that lands after reset() does not bring its pins or mutes back", async () => {
    const held = heldHub();
    const r = refresh();
    await settle();
    reset();
    find(held, "GET", "/pins").answer({ spaces: [], sessions: ["m/old-login"] });
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: ["m/old-login"], allowed: [] });
    await r;
    expect(getState().pins.sessions).toEqual([]);
    expect(getState().mutes.sessions).toEqual([]);
  });

  it("a mute that fails after reset() does not put the old login's mutes back", async () => {
    const held = heldHub();
    const r = refresh();
    await settle();
    find(held, "GET", "/pins").answer({ spaces: [], sessions: [] });
    find(held, "GET", "/mutes").answer({ spaces: [], sessions: ["m/old-login"], allowed: [] });
    await r;
    const mute = flipMute(agent("a"));
    await settle();
    reset();
    find(held, "PUT", "/mutes").answer({ error: "busy" }, 503);
    await mute;
    expect(getState().mutes.sessions).toEqual([]);
  });
});
