// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const fake = vi.hoisted(() => ({ fail: false, calls: [] as string[] }));
vi.mock("./api", async (importOriginal) => {
  const api = await importOriginal<typeof import("./api")>();
  const answer = (path: string, ok: unknown) => {
    fake.calls.push(path);
    return fake.fail ? Promise.reject(new api.AdminError(502, "hub is not answering", {})) : Promise.resolve(ok);
  };
  return {
    ...api,
    adminApi: (path: string) =>
      answer(
        path,
        path === "/peers"
          ? { peers: [{ hub_id: "hub-far", name: "far-hub", url: "https://far.example", state: "linked" }], discovered: [] }
          : path === "/machines"
            ? { machines: [{ id: "box-one", name: "box-one", kind: "link", online: true, paths: [] }], tls: true }
            : { hubs: [] },
      ),
    getMesh: () => (fake.calls.push("/mesh"), Promise.resolve({ hubs: [] })),
    getExtensions: () => answer("/extensions", { extensions: [{ id: "demo", name: "Demo extension", enabled: true, source: "installed", status: "running", permissions: [] }], can_install: true }),
    getMetricsOverview: () => Promise.resolve({ extensions: [] }),
  };
});

const { useVisiblePoll } = await import("./parts");
const { Peers } = await import("./pages/Peers");
const { Machines } = await import("./pages/Machines");
const { Extensions } = await import("./pages/Extensions");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let state: DocumentVisibilityState = "visible";
const setVisibility = (v: DocumentVisibilityState) => act(() => {
  state = v;
  document.dispatchEvent(new Event("visibilitychange"));
});

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  state = "visible";
  fake.fail = false;
  fake.calls = [];
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => state);
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

function Poller({ tick, ms, enabled }: { tick: () => void; ms: number; enabled?: boolean }) {
  useVisiblePoll(tick, ms, enabled);
  return null;
}

describe("useVisiblePoll", () => {
  it("ticks only while visible, refreshes once on becoming visible, and stops on unmount", () => {
    const tick = vi.fn();
    act(() => root.render(<Poller tick={tick} ms={1000} />));
    expect(tick).not.toHaveBeenCalled(); // the page already loaded on mount
    act(() => vi.advanceTimersByTime(1000));
    expect(tick).toHaveBeenCalledTimes(1);

    setVisibility("hidden");
    act(() => vi.advanceTimersByTime(10_000));
    expect(tick).toHaveBeenCalledTimes(1);

    setVisibility("visible");
    expect(tick).toHaveBeenCalledTimes(2);
    act(() => vi.advanceTimersByTime(1000));
    expect(tick).toHaveBeenCalledTimes(3);

    act(() => root.unmount());
    root = createRoot(host);
    setVisibility("hidden");
    setVisibility("visible");
    act(() => vi.advanceTimersByTime(10_000));
    expect(tick).toHaveBeenCalledTimes(3);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("does nothing while disabled", () => {
    const tick = vi.fn();
    act(() => root.render(<Poller tick={tick} ms={1000} enabled={false} />));
    act(() => vi.advanceTimersByTime(5000));
    setVisibility("hidden");
    setVisibility("visible");
    expect(tick).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("uses the latest callback without restarting the timer", () => {
    const first = vi.fn(), second = vi.fn();
    act(() => root.render(<Poller tick={first} ms={1000} />));
    act(() => vi.advanceTimersByTime(500));
    act(() => root.render(<Poller tick={second} ms={1000} />));
    act(() => vi.advanceTimersByTime(500));
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });
});

it.each([
  { name: "Peers", Page: Peers, path: "/peers", every: 10_000, shown: "far-hub" },
  { name: "Machines", Page: Machines, path: "/machines", every: 15_000, shown: "box-one" },
  { name: "Extensions", Page: Extensions, path: "/extensions", every: 15_000, shown: "Demo extension" },
])("$name pauses while hidden, preserves the list on failure and recovers on the next poll", async ({ Page, path, every, shown }) => {
  await act(async () => root.render(<Page />));
  const calls = () => fake.calls.filter((p) => p === path).length;
  expect(calls()).toBeGreaterThan(0);
  expect(host.textContent).toContain(shown);
  expect(host.textContent).not.toContain("hub is not answering");

  setVisibility("hidden");
  fake.calls = [];
  await act(async () => { vi.advanceTimersByTime(3 * every); });
  expect(fake.calls).toEqual([]);
  await act(async () => { setVisibility("visible"); });
  expect(calls()).toBe(1);

  fake.fail = true;
  await act(async () => { vi.advanceTimersByTime(every); });
  expect(calls()).toBe(2);
  expect(host.textContent).toContain("hub is not answering");
  expect(host.textContent).toContain(shown);

  fake.fail = false;
  await act(async () => { vi.advanceTimersByTime(every); });
  expect(calls()).toBe(3);
  expect(host.textContent).not.toContain("hub is not answering");
  expect(host.textContent).toContain(shown);
});
