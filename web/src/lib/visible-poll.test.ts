import { afterEach, describe, expect, it, vi } from "vitest";
import { onShownHint } from "./shown-hints";
import { latestRequest, visiblePoll } from "./visible-poll";

afterEach(() => vi.useRealTimers());

describe("visible declaration availability", () => {
  it("refreshes immediately and every 30 seconds only while visible, cleaning timers and listeners", () => {
    vi.useFakeTimers();
    let visible = true, change: (() => void) | undefined;
    const refresh = vi.fn();
    const stop = visiblePoll(refresh, 30_000, { visible: () => visible, subscribe: (fn) => { change = fn; return () => { change = undefined; }; } });
    expect(refresh).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(29_999); expect(refresh).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(1); expect(refresh).toHaveBeenCalledTimes(2);
    visible = false; change!(); expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(90_000); expect(refresh).toHaveBeenCalledTimes(2);
    visible = true; change!(); expect(refresh).toHaveBeenCalledTimes(3);
    stop(); expect(change).toBeUndefined(); expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(90_000); expect(refresh).toHaveBeenCalledTimes(3);
  });
  it("does not schedule background checks for the default theme", () => {
    vi.useFakeTimers(); const refresh = vi.fn();
    const stop = visiblePoll(refresh, 0, { visible: () => true, subscribe: () => () => {} });
    expect(refresh).toHaveBeenCalledTimes(1); expect(vi.getTimerCount()).toBe(0); stop();
  });
  it("a late old success cannot restore a disabled theme, and disposal prevents updates and fetches", async () => {
    let old: (v: string[]) => void = () => {};
    const apply = vi.fn(), failed = vi.fn(); const request = latestRequest<string[]>(apply, failed);
    const pending = request.run(() => new Promise((resolve) => { old = resolve; }));
    await request.run(async () => []);
    old(["disabled-theme"]); await pending;
    expect(apply.mock.calls).toEqual([[[]]]);
    let late: (v: string[]) => void = () => {};
    const end = request.run(() => new Promise((resolve) => { late = resolve; }));
    request.dispose(); late(["theme"]); await end;
    const fetch = vi.fn(async () => ["theme"]); await request.run(fetch);
    expect(apply.mock.calls).toEqual([[[]]]); expect(fetch).not.toHaveBeenCalled();
  });
  it("ignores a late old error as well", async () => {
    let reject: (e: Error) => void = () => {};
    const failed = vi.fn(), apply = vi.fn(); const request = latestRequest<string[]>(apply, failed);
    const pending = request.run(() => new Promise((_, r) => { reject = r; }));
    await request.run(async () => ["current"]); reject(new Error("old")); await pending;
    expect(failed).not.toHaveBeenCalled(); expect(apply).toHaveBeenCalledWith(["current"]);
  });
});

const hub = vi.hoisted(() => ({ handlers: new Map<string, () => void>() }));
vi.mock("./store", () => ({
  onHubEvent(event: string, fn: () => void) {
    hub.handlers.set(event, fn);
    return () => hub.handlers.delete(event);
  },
}));

it("coalesces hidden hints until the page is visible and discards pending work on unsubscribe", () => {
  const page = Object.assign(new EventTarget(), { visibilityState: "visible" });
  const show = (visible: boolean) => {
    page.visibilityState = visible ? "visible" : "hidden";
    page.dispatchEvent(new Event("visibilitychange"));
  };
  vi.stubGlobal("document", page);
  const read = vi.fn();
  const off = onShownHint("sessions_list", read);
  const hint = (event = "sessions_list") => hub.handlers.get(event)?.();
  try {
    hint(); hint(); hint("agents");
    expect(read).toHaveBeenCalledTimes(2);
    show(false);
    hint(); hint();
    expect(read).toHaveBeenCalledTimes(2);
    show(true);
    expect(read).toHaveBeenCalledTimes(3);
    show(false);
    show(true);
    expect(read).toHaveBeenCalledTimes(3);

    show(false);
    hint();
    off();
    expect(hub.handlers.size).toBe(0);
    show(true);
    hint();
    expect(read).toHaveBeenCalledTimes(3);
  } finally {
    vi.unstubAllGlobals();
    hub.handlers.clear();
  }
});
