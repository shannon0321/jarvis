// @vitest-environment jsdom
// The first message while the main conversation starts (#1697): the start page takes the conversation's layout at once (its
// top bar, the message as a bubble, "Preparing" under it), says "Still starting <launcher>…" after 8 seconds, and a refused
// start goes back to the start page with the words in the box.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getState, reset } from "../lib/store";
import { dropPick, NEW_CONVERSATION, pickedEffort, pickedFast, pickEffort, pickFast, pickLauncher, pickModel } from "../lib/assistant-chat";
import { ASSISTANT_START_SERVICE_TIER_FEATURE } from "../lib/assistant-models";
import { chooseManager } from "../lib/manager-choice";
import type { Session } from "../lib/types";
import { panelStoreKey } from "../ui/model-panel/store";
import { PersonaAssistant, SLOW_START_MS } from "./PersonaAssistant";
import { described } from "../test-support/launcher-fixture";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});

vi.mock("./chat/ChatView", async () => ({
  Header: (await import("./chat/ChatHeader")).Header,
  ChatView: ({ sid }: { sid: string }) => <div data-chat={sid} />,
}));

type Started = { session: Session };
const starts = vi.hoisted(() => [] as { resolve: (r: Started) => void; reject: (e: unknown) => void; body: Record<string, unknown> }[]);
vi.mock("../lib/assistant-start", () => ({
  startConversation: (body: Record<string, unknown>) => new Promise<Started>((resolve, reject) => starts.push({ resolve, reject, body })),
}));

const navigate = vi.hoisted(() => vi.fn());
vi.mock("../lib/router", async (orig) => ({ ...(await orig<typeof import("../lib/router")>()), navigate }));

vi.mock("../lib/readiness", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/readiness")>();
  return {
    ...actual,
    useReadiness: () => ({ readiness: null, probing: false }),
    useReadinessGate: () => ({ step: null, blocked: false, readiness: null, help: () => {}, confirm: () => {} }),
    refreshReadiness: () => Promise.resolve(),
    passesBySelf: () => false,
    codedFailure: () => null,
  };
});

const WORDS = "帮我规划一下这个周末的行程";
let host: HTMLDivElement;
let root: Root;

const send = async () => {
  const area = host.querySelector("textarea")!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(area, WORDS);
    area.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const button = host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!;
  await act(async () => button.click());
};

const waiting = () => host.querySelector("[data-start-pending]");
const sentBody = () => JSON.parse(JSON.stringify(starts[0].body)) as Record<string, unknown>;
const headerTitle = () => host.querySelector("header h1, header [data-header-title]")?.textContent ?? host.querySelector("header")?.textContent ?? "";

beforeEach(() => {
  reset();
  dropPick(NEW_CONVERSATION);
  starts.length = 0;
  navigate.mockClear();
  Object.assign(getState(), {
    loaded: true,
    assistant: { machine_id: "hub", conversations: [] },
    assistantError: null,
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.removeItem(panelStoreKey("assistant", "recent"));
  act(() => root.unmount());
  host.remove();
  reset();
  dropPick(NEW_CONVERSATION);
  chooseManager(null);
});

describe("新对话页：第一条消息发出、会话还没开起来 (#1697)", () => {
  it("shows the hub failure until Retry loads the main conversation (#5174)", async () => {
    Object.assign(getState(), { assistant: null, assistantError: "HTTP 503: Service Unavailable" });
    let fetchCount = 0;
    vi.stubGlobal("fetch", vi.fn().mockImplementation(async (url: string) => {
      if (url.endsWith("/assistant")) {
        fetchCount++;
        return new Response(JSON.stringify({ machine_id: "hub", main: "c1", conversations: [{ session_id: "c1" }] }), { status: 200 });
      }
      return new Response(JSON.stringify({}), { status: 200 });
    }));

    await act(async () => root.render(<PersonaAssistant />));
    expect(host.textContent).not.toContain("有什么要我做的？");
    expect(host.textContent).toContain("没读到主对话：HTTP 503: Service Unavailable");
    const retry = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("重试"));
    expect(retry).toBeDefined();
    expect(fetchCount).toBe(0);
    await act(async () => retry!.click());
    expect(fetchCount).toBe(1);
    expect(host.querySelector("[data-chat]")?.getAttribute("data-chat")).toBe("c1");
    expect(host.textContent).not.toContain("Service Unavailable");
  });

  it("shows the first message through a slow start and opens the main conversation in place", async () => {
    await act(async () => root.render(<PersonaAssistant />));
    expect(host.textContent).toContain("有什么要我做的？");
    expect(host.querySelector("[data-composer-bar]")!.querySelector("[data-composer-place]")).toBeNull();

    vi.useFakeTimers();
    await send();
    expect(starts).toHaveLength(1);
    expect(sentBody()).not.toHaveProperty("service_tier");
    expect(waiting()).not.toBeNull();
    expect(headerTitle()).not.toContain(WORDS);
    expect(waiting()!.querySelector("[data-user-bubble]")?.textContent).toContain(WORDS);
    expect(waiting()!.textContent).toContain("正在准备");
    expect(host.textContent).not.toContain("有什么要我做的？");
    expect(host.querySelector("textarea")!.disabled).toBe(true);

    act(() => vi.advanceTimersByTime(SLOW_START_MS - 1));
    expect(waiting()!.textContent).toContain("正在准备");
    act(() => vi.advanceTimersByTime(1));
    expect(waiting()!.textContent).toContain("还在启动");

    await act(async () => starts[0].resolve({ session: { machine_id: "hub", session_id: "c2", title: "" } as Session }));
    expect(navigate).not.toHaveBeenCalled();
    expect(sentBody()).toMatchObject({ main: true });
  });

  it("被拒绝：回到新对话页，文字回到输入框", async () => {
    await act(async () => root.render(<PersonaAssistant />));
    await send();
    await act(async () => starts[0].reject(new Error("no launcher")));
    expect(waiting()).toBeNull();
    expect(host.textContent).toContain("有什么要我做的？");
    expect(host.querySelector("textarea")!.value).toBe(WORDS);
    expect(host.querySelector("textarea")!.disabled).toBe(false);
    expect(navigate).not.toHaveBeenCalled();
  });

  it.each([[true, "priority"], [false, "default"]] as const)("sends the explicit speed choice (%s) independently of effort, then clears it", async (fast, tier) => {
    Object.assign(getState(), { features: [ASSISTANT_START_SERVICE_TIER_FEATURE] });
    pickLauncher(NEW_CONVERSATION, "codex");
    pickModel(NEW_CONVERSATION, "gpt-fast");
    pickEffort(NEW_CONVERSATION, "high");
    pickFast(fast);
    await act(async () => root.render(<PersonaAssistant />));
    await send();
    expect(sentBody()).toMatchObject({ launcher: "codex", model: "gpt-fast", effort: "high", service_tier: tier });
    await act(async () => starts[0].resolve({ session: { machine_id: "hub", session_id: "c2", title: "" } as Session }));
    expect(pickedFast()).toBe(false);
  });

  it.each(["recent", "standard"])("a %s pick names the displayed launcher, model, effort and speed in the first request", async (pick) => {
    Object.assign(getState(), { features: [ASSISTANT_START_SERVICE_TIER_FEATURE] });
    localStorage.setItem(panelStoreKey("assistant", "recent"), JSON.stringify([{ provider: "codex", model: "gpt-fast", effort: "low", fast: true }]));
    const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/codex/models")) return json({ agent: "codex", models: [
        { id: "gpt-fast", name: "GPT Fast", efforts: ["low", "high"], speeds: ["standard", "fast"], service_tiers: [{ id: "default", name: "Standard" }, { id: "priority", name: "Fast" }] },
      ] });
      if (url.includes("/launchers?purpose=assistant")) return json({
        launchers: [described({ name: "codex", source: "builtin", agent: "codex", agent_type: "codex" })],
        default: { provider: "codex", model: "gpt-fast", effort: "low" },
      });
      return json({ ok: true });
    }));
    await act(async () => root.render(<PersonaAssistant />));
    const pill = host.querySelector<HTMLButtonElement>("[data-new-conversation] button[data-model-pill]")!;
    expect(pill.getAttribute("data-model-pill")).toBe("ready");
    await act(async () => pill.click());
    await act(async () => vi.dynamicImportSettled());
    expect(document.querySelector("[data-panel-quick]")).not.toBeNull();
    const recent = document.querySelector<HTMLElement>('[data-panel-row="recent:0"]')!;
    expect(recent.getAttribute("aria-disabled")).toBeNull();
    expect(recent.querySelector("[data-row-setup]")?.getAttribute("title")).toContain("Fast");
    const speeds = Array.from(document.querySelectorAll<HTMLElement>("[data-speed-picker] [data-panel-speed]"));
    expect(speeds.map((button) => button.dataset.panelSpeed)).toEqual(["standard", "fast"]);
    expect(speeds.every((button) => button.getAttribute("aria-checked") === "false")).toBe(true);
    await act(async () => (pick === "recent" ? recent : speeds[0]).click());
    await send();
    expect(sentBody()).toMatchObject({ launcher: "codex", model: "gpt-fast", effort: "low", service_tier: pick === "recent" ? "priority" : "default" });
  });

  it("an older hub gets no service_tier even when a downgraded page held a draft", async () => {
    Object.assign(getState(), { features: [] });
    pickLauncher(NEW_CONVERSATION, "codex");
    pickModel(NEW_CONVERSATION, "gpt-fast");
    pickFast(true);
    await act(async () => root.render(<PersonaAssistant />));
    await send();
    expect(sentBody()).toMatchObject({ launcher: "codex", model: "gpt-fast" });
    expect(sentBody()).not.toHaveProperty("service_tier");
  });

  it("a manager change disarms Fast before the destination catalog answers", async () => {
    Object.assign(getState(), { features: [ASSISTANT_START_SERVICE_TIER_FEATURE] });
    pickLauncher(NEW_CONVERSATION, "codex");
    pickModel(NEW_CONVERSATION, "gpt-fast");
    pickFast(true);
    await act(async () => root.render(<PersonaAssistant />));
    await act(async () => vi.dynamicImportSettled());
    await act(async () => {
      chooseManager("other-manager");
      // The store receives the destination's conversation before its model catalog.
      Object.assign(getState(), { loaded: true, assistant: { machine_id: "hub", conversations: [] }, assistantError: null });
    });
    expect(pickedFast()).toBe(false);
    await send();
    expect(sentBody()).not.toHaveProperty("service_tier");
  });

  describe("switching to another assistant", () => {
    const type = (words: string) => act(() => {
      const area = host.querySelector("textarea")!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(area, words);
      area.dispatchEvent(new Event("input", { bubbles: true }));
    });
    /** The store after a switch: what the other assistant answered, or nothing yet. */
    const show = (manager: string | null, assistant: unknown = { machine_id: "hub", conversations: [] }) => act(async () => {
      chooseManager(manager);
      Object.assign(getState(), { loaded: true, assistant, assistantError: null });
      root.render(<PersonaAssistant />);
    });

    it("leaves the words, the permission and the effort meant for the first one with it", async () => {
      await act(async () => root.render(<PersonaAssistant />));
      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="permission-picker"]')!.click());
      const bypass = [...document.querySelectorAll<HTMLElement>("[role=menuitemradio]")].at(-1)!;
      await act(async () => bypass.click());
      expect(host.querySelector('[data-testid="permission-picker"]')!.getAttribute("data-mode")).toBe("bypassPermissions");
      act(() => pickEffort(NEW_CONVERSATION, "high"));
      type("words for A");

      await show("b");
      expect(host.querySelector("textarea")!.value).toBe("");
      await send();
      expect(sentBody()).toEqual({ prompt: WORDS, main: true });

      await show(null);
      expect(host.querySelector("textarea")!.value).toBe("words for A");
    });

    it("does not show the first one's message on its way, and gives its words back there when it is refused", async () => {
      await act(async () => root.render(<PersonaAssistant />));
      await send();
      await show("b");
      expect(waiting()).toBeNull();
      expect(host.querySelector("textarea")!.disabled).toBe(false);
      act(() => pickEffort(NEW_CONVERSATION, "low"));

      await act(async () => starts[0].reject(new Error("no launcher")));
      expect(host.querySelector("textarea")!.value).toBe("");
      await show(null);
      expect(host.querySelector("textarea")!.value).toBe(WORDS);
    });

    it("keeps what is picked for the second one when the first one's start succeeds", async () => {
      await act(async () => root.render(<PersonaAssistant />));
      await send();
      await show("b");
      act(() => pickEffort(NEW_CONVERSATION, "low"));
      await act(async () => starts[0].resolve({ session: { machine_id: "hub", session_id: "c2", title: "" } as Session }));
      expect(pickedEffort(NEW_CONVERSATION)).toBe("low");
    });

    it("offers no box before it is known whether that one has a main conversation", async () => {
      vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
      await act(async () => root.render(<PersonaAssistant />));
      await show("b", null);
      expect(host.querySelector("textarea")).toBeNull();
      await show("b");
      expect(host.querySelector("textarea")).not.toBeNull();
    });
  });

  it("a refused start keeps Fast with the restored draft", async () => {
    Object.assign(getState(), { features: [ASSISTANT_START_SERVICE_TIER_FEATURE] });
    pickLauncher(NEW_CONVERSATION, "codex");
    pickModel(NEW_CONVERSATION, "gpt-fast");
    pickFast(true);
    await act(async () => root.render(<PersonaAssistant />));
    await send();
    await act(async () => starts[0].reject(new Error("no launcher")));
    expect(pickedFast()).toBe(true);
    expect(sentBody()).toHaveProperty("service_tier", "priority");
  });
});
