// @vitest-environment jsdom
// The sidebar hub line keeps the newest status: a GET /hub/update that left before a hub_update push does not put the
// older status back, and a resumed hello (the hub replays the missed pushes) reads nothing again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const hub = vi.hoisted(() => ({ listeners: new Map<string, Set<(m: Record<string, unknown>) => void>>(), held: [] as ((s: unknown) => void)[], reads: 0 }));
vi.mock("../../lib/hub-update", async (original) => ({
  ...(await original<typeof import("../../lib/hub-update")>()),
  hubUpdate: () => { hub.reads++; return new Promise((r) => hub.held.push(r)); },
}));
vi.mock("../../lib/store", async (original) => ({
  ...(await original<typeof import("../../lib/store")>()),
  onHubEvent: (type: string, l: (m: Record<string, unknown>) => void) => {
    if (!hub.listeners.has(type)) hub.listeners.set(type, new Set());
    hub.listeners.get(type)!.add(l);
    return () => void hub.listeners.get(type)?.delete(l);
  },
}));
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
import { HubNoticeLine } from "./HubNoticeRow";

const base = { version: "1.0.0", build: 1, channel: "release", can_update: true, busy: [], auto: false, auto_notice: false, confirmed: true };
const latest = { version: "1.1.0", build: 2, newer: true, bad: false };
const emit = (type: string, m: Record<string, unknown>) => act(async () => hub.listeners.get(type)?.forEach((l) => l({ type, ...m })));
const updateButton = () => host.querySelector('[data-testid="hub-notice-update"]');

const actions = () => [...host.querySelectorAll("button")].map((b) => b.dataset.testid);

let host: HTMLDivElement;
let root: Root;
beforeEach(async () => {
  hub.listeners.clear();
  hub.held.length = 0;
  hub.reads = 0;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<HubNoticeLine />));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

it("ignores reads older than the update push and accepts a fresh read after resume", async () => {
  // the update started while the mount's read was on its way: the push says so
  await emit("hub_update", { update: { ...base, state: "downloading", latest } });
  expect(host.querySelector('[data-kind="updating"]')).not.toBeNull();
  expect(actions()).toEqual([]);
  const during = host.textContent;
  await act(async () => hub.held[0]({ ...base, state: "idle", latest }));
  expect(updateButton()).toBeNull();
  expect(host.textContent).toBe(during);
  // a resumed hello replays the missed pushes: nothing to read again
  await emit("hello", { resumed: true });
  expect(hub.reads).toBe(1);
  // A fresh read started after the push can still update the notice.
  await emit("hello", {});
  await act(async () => hub.held[1]({ ...base, state: "idle", latest }));
  expect(actions()).toEqual(["hub-notice-update", "hub-notice-dismiss"]);
  expect(host.textContent).toContain("hub 有新版本 1.1.0");
});

it("a fresh hello still reads, and only its newest read lands", async () => {
  await act(async () => hub.held[0]({ ...base, state: "idle", latest }));
  expect(updateButton()).not.toBeNull();
  // a hub that restarted: read again; an earlier read that answers last is older and stays dropped
  await emit("hello", {});
  await emit("hello", {});
  expect(hub.reads).toBe(3);
  await act(async () => hub.held[2]({ ...base, version: "1.1.0", build: 2, state: "idle", latest: { ...latest, newer: false } }));
  expect(updateButton()).toBeNull();
  await act(async () => hub.held[1]({ ...base, state: "idle", latest }));
  expect(updateButton()).toBeNull();
});

it("offers only the single-line auto-update actions until the notice is acknowledged", async () => {
  await act(async () => hub.held[0]({ ...base, state: "idle", auto: true, auto_notice: true, latest }));
  expect(actions()).toEqual(["hub-notice-auto-off", "hub-notice-seen"]);
  expect(host.querySelectorAll("button.whitespace-nowrap")).toHaveLength(2);
  await emit("hub_update", { update: { ...base, state: "idle", auto: true, latest } });
  expect(host.querySelector('[data-testid="hub-notice"]')).toBeNull();
});

it("offers only dismissal for a rollback or a new image", async () => {
  await act(async () => hub.held[0]({ ...base, state: "rolled_back", error: "Rollback", latest }));
  expect(host.querySelector('[data-kind="rolled_back"]')).not.toBeNull();
  expect(actions()).toEqual(["hub-notice-dismiss"]);
  await emit("hub_update", { update: { ...base, state: "idle", channel: "docker", latest } });
  expect(host.querySelector('[data-kind="new_image"]')).not.toBeNull();
  expect(actions()).toEqual(["hub-notice-dismiss"]);
});

it("a malformed update neither supersedes the pending read nor replaces the displayed notice", async () => {
  await emit("hub_update", { update: { ...base, state: "waiting_idle", busy: {} } });
  await act(async () => hub.held[0]({ ...base, state: "idle", latest }));
  expect(updateButton()).not.toBeNull();
  await emit("hub_update", { update: { ...base, state: "idle", latest: { ...latest, version: {} } } });
  expect(updateButton()).not.toBeNull();
  await emit("hub_update", { update: { ...base, state: "waiting_idle", busy: [{ machine: "computer-a" }] } });
  expect(host.querySelector('[data-kind="updating"]')).not.toBeNull();
  expect(updateButton()).toBeNull();
});
