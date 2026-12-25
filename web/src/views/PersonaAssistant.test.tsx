// @vitest-environment jsdom
import { act, useEffect } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../lib/api";
import { feedCacheScope, writeFeedCache } from "../lib/feed-cache";
import { chooseManager, resetManagerChoice } from "../lib/manager-choice";
import { getState, refreshAssistant, reset } from "../lib/store";
import { PersonaAssistant } from "./PersonaAssistant";
import { isolateBlock } from "../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
vi.hoisted(() => {
  (globalThis as unknown as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
(globalThis as unknown as Record<string, unknown>).ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
(globalThis as unknown as Record<string, unknown>).IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const mounts = vi.hoisted(() => ({ count: 0 }));
vi.mock("./assistant/Readiness", () => ({
  useReadinessGate: () => ({ readiness: null }), ReadinessCard: () => null, ChatOnlyNote: () => null, FailureCard: () => null,
}));
vi.mock("./chat/ChatView", () => swapped.mock("./chat/ChatView", {}, ["ChatView", "Header"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("cache", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./chat/ChatView", await (() => ({
      ChatView: (p: { mid: string; sid: string; mainCache?: unknown }) => <div data-chat={`${p.mid}/${p.sid}`} data-cache={Boolean(p.mainCache)} />,
      Header: () => null,
    }))());
  });

  let host: HTMLDivElement;

  let root: Root;

  const render = () => act(() => root.render(<PersonaAssistant />));

  beforeEach(() => {
    localStorage.clear();
    resetManagerChoice();
    reset();
    setToken("test-credential");
    writeFeedCache(feedCacheScope()!, { machineID: "hub", sessionID: "cached-main", items: [{ id: "one", seq: 1, role: "user", kind: "text", text: "Last visit" }], hasMore: true });
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); reset(); resetManagerChoice(); vi.unstubAllGlobals(); });

  it("renders the cached main conversation before any hub response", () => {
    render();
    expect(host.querySelector('[data-chat="hub/cached-main"]')?.getAttribute("data-cache")).toBe("true");
    expect(getState().assistant).toBeNull();
  });

  it("keeps the cached main on failure and reads the assistant again by itself", async () => {
    vi.useFakeTimers();
    const fetch = vi.fn(() => Promise.resolve(Response.json({ error: "Unavailable", code: "assistant_offline" }, { status: 503 })));
    vi.stubGlobal("fetch", fetch);
    render();
    await act(async () => { await refreshAssistant().catch(() => {}); });
    const { assistantError } = getState();
    expect(assistantError).toBeTruthy();
    expect(host.querySelector('[data-chat="hub/cached-main"]')).not.toBeNull();
    expect(host.textContent).not.toContain(assistantError);
    fetch.mockImplementation(() => Promise.resolve(Response.json({ machine_id: "new-hub", main: "new-main", conversations: [] })));
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(host.querySelector('[data-chat="new-hub/new-main"]')).not.toBeNull();
    expect(getState().assistantError).toBeNull();
    vi.useRealTimers();
  });

  it("uses the hub's main reference even while the other startup reads are pending", () => {
    Object.assign(getState(), { assistant: { machine_id: "new-hub", main: "new-main", conversations: [] } });
    render();
    expect(host.querySelector('[data-chat="new-hub/new-main"]')).not.toBeNull();
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "", conversations: [] } });
    render();
    expect(host.querySelector('[data-chat]')).toBeNull();
  });

  it("does not reuse the cache for a different manager", () => {
    act(() => chooseManager("other-manager"));
    render();
    expect(host.querySelector('[data-chat]')).toBeNull();
  });

  it("does not render cached content after logout", () => {
    setToken("");
    render();
    expect(host.querySelector('[data-chat]')).toBeNull();
  });
});

// The main conversation's page keeps its chat while the computer it runs on goes from the cached first view's to the
// hub's answer (#11237): a remount would drop the words being typed, the pictures in the box and the focus.
describe("key", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./chat/ChatView", await (() => ({
      ChatView: (p: { mid: string; sid: string }) => {
        useEffect(() => { mounts.count++; }, []);
        return <div data-chat={`${p.mid}/${p.sid}`} />;
      },
    }))());
  });

  let host: HTMLDivElement;

  let root: Root;

  const render = () => act(() => root.render(<PersonaAssistant />));

  beforeEach(() => {
    mounts.count = 0;
    localStorage.clear();
    resetManagerChoice();
    reset();
    setToken("test-credential");
    writeFeedCache(feedCacheScope()!, { machineID: "cached-hub", sessionID: "main", items: [], hasMore: false });
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); reset(); resetManagerChoice(); vi.unstubAllGlobals(); });

  it("keeps one chat page while the main conversation's computer becomes known", () => {
    render();
    expect(host.querySelector('[data-chat="cached-hub/main"]')).not.toBeNull();
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "main", conversations: [] } });
    render();
    expect(host.querySelector('[data-chat="hub/main"]')).not.toBeNull();
    expect(mounts.count).toBe(1);
  });

  it("still opens a new page for another conversation", () => {
    render();
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "another-main", conversations: [] } });
    render();
    expect(host.querySelector('[data-chat="hub/another-main"]')).not.toBeNull();
    expect(mounts.count).toBe(2);
  });
});
