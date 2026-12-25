// @vitest-environment jsdom
// Two tabs of the app on one hub. The hub tells neither of the other's pins and mutes, and each save sends the whole list:
// a tab reads them again as it comes to the front, so its next save keeps what the other one changed.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.mock("./toast", () => ({ toast: vi.fn() }));
import type { Session } from "./types";

const agent = (id: string): Session => ({ machine_id: "m", session_id: id, cwd: "/projects/demo", title: id, status: "idle" });
const hub = { pins: { spaces: [], sessions: [] as string[] }, mutes: { spaces: [], sessions: [] as string[], allowed: [] } };
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0)); };
/** One tab: the app's modules, loaded for it alone. */
async function tab() {
  vi.resetModules();
  const listen = vi.spyOn(window, "addEventListener");
  const store = await import("./store"), actions = await import("./agent-actions");
  const front = listen.mock.calls.flatMap(([type, listener]) => type === "focus" ? [listener as () => void] : []);
  listen.mockRestore();
  await store.refresh();
  return { ...store, ...actions, focus: async () => { front.forEach((f) => f()); await settle(); } };
}

beforeEach(() => {
  hub.pins.sessions = [];
  hub.mutes.sessions = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const kind = /\/(pins|mutes)$/.exec(url.split("?")[0])?.[1] as "pins" | "mutes" | undefined;
    if (!kind) return Response.json({});
    if (init?.method === "PUT") Object.assign(hub[kind], JSON.parse(String(init.body)));
    return Response.json(hub[kind]);
  }));
});
afterEach(() => vi.unstubAllGlobals());

it("one tab's pin and mute outlive the other's", async () => {
  const a = await tab(), b = await tab();
  await a.flipPin(agent("a"));
  await a.flipMute(agent("a"));
  await b.focus();
  expect(b.getState().pins.sessions).toEqual(["m/a"]);
  await b.flipPin(agent("b"));
  await b.flipMute(agent("b"));
  expect([hub.pins.sessions.toSorted(), hub.mutes.sessions.toSorted()]).toEqual([["m/a", "m/b"], ["m/a", "m/b"]]);
  const { pins } = b.getState();
  await b.focus();
  expect(b.getState().pins).toBe(pins); // the same list keeps its object, so nothing draws again
});
