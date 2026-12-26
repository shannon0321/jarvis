// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, type Mock, vi } from "vitest";
import { forgetProviderNames, loadProviderNames } from "../../lib/provider-names";
import type { ProviderAPI, ProviderView } from "../../lib/providers";
import { type Readiness, resetReadiness } from "../../lib/readiness";
import { getState } from "../../lib/store";
import { Toasts } from "../../ui/atoms";
import { ProviderWizard } from "./ProviderWizard";
import { t } from "../../i18n";
import type { EditDraft, FoundAlias } from "../../lib/provider-paste";
import { isolateBlock } from "../../test-support/shared-suite";
import { pressClose, pressEscape, pressOutside } from "../../test-support/stray-close";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const basicsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  basicsStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const authStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  authStubs.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const headersStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  headersStubs.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const pasteStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  pasteStubs.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const requestsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  requestsStubs.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const tiersStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  tiersStubs.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Settings › Model providers › Add provider starts from the hub's presets (docs/assistant/onboarding.md 4.3 "Three paths" B): the built-in ones listed
// first, the gateway typed by hand last; a preset takes only the key, tests it by itself with the preset, saves it with
// assign and says what was assigned and what was kept.
describe("basics", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = basicsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const presets = [
    { id: "builtin/glm", plugin: "builtin", name: "Zhipu GLM", display_name: "智谱 GLM", description: "国内直接开通", kind: "launcher", base_url: "https://open.example.cn/api/anthropic", auth: "bearer", model: "glm-x", signup_url: "https://open.example.cn/keys" },
    { id: "example-gateway/team", plugin: "example-gateway", name: "示例网关", kind: "launcher", base_url: "https://gateway.example.com", model: "example-pro" },
    { id: "example-gateway/api", plugin: "example-gateway", name: "示例 Responses", kind: "api", api: "responses", base_url: "https://api.example.com", model: "example-r" },
  ];

  let calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];

  let testOK = true;

  // set: what the hub's key test answers instead (a region block, #4526)
  let testAnswer: Record<string, unknown> | null = null;

  let discovered: Record<string, unknown>[] = [];

  let readiness: Readiness | null = null;

  // set: readiness answers only once it resolves (a node self-check can take seconds)
  let readinessGate: Promise<void> | null = null;

  const readinessGets = () => calls.filter((c) => c.path.endsWith("/assistant/readiness")).length;

  const step = (id: string, state: string, code?: string) => ({ id, state, ...(code ? { code } : {}) });

  const withSteps = (mode: string, steps: Readiness["steps"]): Readiness => ({
    version: 1, mode, ready: mode === "full", next: null, machine: { id: "mbp", name: "小林的 MacBook" }, launcher: "claude", steps, dismissed: false, checked_at: "2026-11-06T09:00:00Z",
  });

  const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });

  function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = String(input).split("?")[0]!;
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, path, body });
    if (path.endsWith("/assistant/readiness")) return (readinessGate ?? Promise.resolve()).then(() => (readiness ? json(readiness) : json({ error: "not found" }, 404)));
    if (path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets }));
    if (path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: discovered }));
    if (path.endsWith("/launchers/test") && testAnswer) return Promise.resolve(json(testAnswer));
    if (path.endsWith("/launchers/test")) return Promise.resolve(json(testOK ? { ok: true, ms: 321, model: "glm-x" } : { ok: false, ms: 80, model: "glm-x", error: "Key 不对（401）" }));
    // a gateway typed by hand: named as the hub would (#5029)
    if (path.endsWith("/launchers") && method === "POST" && !body?.preset)
      return Promise.resolve(json({ launcher: { name: body?.name || "relay-example-com", display_name: body?.display_name || "relay.example.com" } }));
    if (path.endsWith("/launchers") && method === "POST")
      return Promise.resolve(json({ launcher: { name: "glm", display_name: "智谱 GLM", has_key: true }, assigned: ["assistant"], kept: [{ purpose: "agent.new", reason: "customized" }] }));
    return Promise.resolve(json({}));
  }

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const text = () => document.body.textContent ?? "";

  const button = (label: string) => {
    const buttons = [...document.body.querySelectorAll("button")];
    return buttons.find((b) => b.textContent?.trim() === label) ?? buttons.find((b) => b.textContent?.includes(label));
  };

  function type(input: HTMLInputElement, value: string) {
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    act(() => {
      set.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const keyInput = () => document.body.querySelector<HTMLInputElement>('input[type="password"]')!;

  // The key auto-test debounce (PROVIDER_INPUT_IDLE_MS in lib/providers.ts); timers are fake, so this costs no real time.
  const AUTO_TEST_MS = 700;

  const advance = async (ms: number) => {
    await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  };

  const keyTests = () => calls.filter((c) => c.path.endsWith("/launchers/test"));

  const waitAutoTest = async () => {
    await advance(AUTO_TEST_MS);
    await flush();
  };

  beforeEach(() => {
    // only timers are faked: promises, fetch and React's scheduling keep running for real
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    Object.assign(getState(), { features: ["builtin_presets"] });
    calls = [];
    testOK = true;
    testAnswer = null;
    discovered = [];
    readiness = null;
    readinessGate = null;
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  async function open() {
    const saved = vi.fn();
    act(() => root.render(<ProviderWizard existing="new" onClose={() => {}} onSaved={saved} />));
    await flush();
    return saved;
  }

  describe("a press outside and Escape", () => {
    const close = vi.fn();
    const stray = () => { close.mockClear(); pressOutside(); pressEscape(); return close.mock.calls.length; };
    const stored = { name: "relay", kind: "api", api: "messages", base_url: "https://relay.example.com", auth: "bearer", has_key: true,
      models: [{ id: "model-a" }, { id: "model-b" }], model: "model-a" } as unknown as ProviderView;

    it("close the wizard while nothing was typed, and keep it once a key was, until it is added", async () => {
      act(() => root.render(<ProviderWizard existing="new" onClose={close} onSaved={() => {}} />));
      await flush();
      expect(stray()).toBe(2);
      act(() => button("智谱 GLM")!.click());
      await flush();
      type(keyInput(), "example-key-0001");
      expect(stray()).toBe(0);
      expect(keyInput().value).toBe("example-key-0001");
      await waitAutoTest();
      await act(async () => button("保存")!.click());
      await flush();
      expect(text()).toContain(t("settings-providerwizard.finish"));
      expect(stray()).toBe(2);
    });

    it("keep models chosen for a stored provider, which the checks filling the list in do not count as", async () => {
      discovered = [{ id: "model-c" }];
      act(() => root.render(<ProviderWizard existing={stored} onClose={close} onSaved={() => {}} />));
      await flush();
      await waitAutoTest();
      expect(stray()).toBe(2);
      act(() => button(t("settings-providerwizard.step_models"))!.click());
      await flush();
      act(() => document.querySelector<HTMLElement>('[role="dialog"] [role="checkbox"]')!.click());
      expect(stray()).toBe(0);
      pressClose(t("ui-atoms.close"));
      expect(close).toHaveBeenCalledOnce();
    });

    it("keep what a paste brought to a stored provider", async () => {
      act(() => root.render(<ProviderWizard existing={stored} draft={{ step: "connect", api_key: "example-key-0002" } as unknown as EditDraft} onClose={close} onSaved={() => {}} />));
      await flush();
      expect(stray()).toBe(0);
    });
  });

  describe("ProviderWizard from presets", () => {
    it("lists the hub's presets with the custom gateway last and no hard-coded Anthropic", async () => {
      await open();
      const rows = [...document.body.querySelectorAll("ul li")].map((li) => li.textContent ?? "");
      expect(rows).toHaveLength(4);
      expect(rows[0]).toContain("智谱 GLM");
      expect(rows[1]).toContain("示例网关");
      expect(rows[2]).toContain("示例 Responses");
      expect(rows[3]).toContain("自定义兼容网关");
      expect(text()).not.toContain("Anthropic 官方");
    });

    it("takes only the key, tests it with the preset by itself, and saves it with assign", async () => {
      const saved = await open();
      act(() => button("智谱 GLM")!.click());
      expect(text()).not.toContain("鉴权方式");
      const link = document.body.querySelector<HTMLAnchorElement>('a[href="https://open.example.cn/keys"]');
      expect(link?.target).toBe("_blank");
      expect(link?.rel).toContain("noopener");

      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      const tests = keyTests();
      expect(tests).toHaveLength(1);
      expect(tests[0]!.body).toEqual({ preset: "builtin/glm", api_key: "sk-test-123456", auth: "bearer" });
      expect(text()).toContain("Key 能用");

      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toEqual({ api_key: "sk-test-123456", preset: "builtin/glm", assign: ["assistant", "agent.new"] });
      expect(saved).toHaveBeenCalled();
      expect(text()).toContain("智谱 GLM 接好了");
      expect(text()).toContain("现在用它：主对话");
      expect(text()).toContain("新开的 Agent：没有改");
    });

    it("tests the key only once it has stopped changing for the whole debounce", async () => {
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-1234");
      await advance(AUTO_TEST_MS - 1);
      expect(keyTests()).toHaveLength(0);
      // another keystroke starts the wait over
      type(keyInput(), "sk-test-123456");
      await advance(AUTO_TEST_MS - 1);
      expect(keyTests()).toHaveLength(0);
      // the last millisecond of the wait sends it
      await advance(1);
      await flush();
      expect(keyTests()).toHaveLength(1);
      expect(keyTests()[0]!.body).toMatchObject({ api_key: "sk-test-123456" });
      expect(text()).toContain("Key 能用");
    });

    it("says why a key failed and leaves assign out when turned off", async () => {
      testOK = false;
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-wrong-123456");
      await waitAutoTest();
      expect(text()).toContain("Key 不对（401）");
      expect(button("重新测试")).toBeDefined();

      act(() => document.body.querySelector<HTMLButtonElement>('button[role="switch"]')!.click());
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).not.toHaveProperty("assign");
      expect(text()).toContain("到「模型配置」里选");
    });

    // #4526: the region, not the key, is the problem (#4482): no retesting, a way back to the list, and the provider is
    // not put on the main conversation and new agents unless asked for.
    it("offers another provider instead of retesting when the region is blocked, and does not assign by default", async () => {
      testAnswer = { ok: false, ms: 120, model: "glm-x", code: "region_blocked", error: "Anthropic 不对这个地区提供服务：换 Key 也没用，换一个在这里能直接用的供应商" };
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      expect(text()).toContain("换 Key 也没用");
      expect(button("重新测试")).toBeUndefined();
      expect(button("换一家")).toBeDefined();
      const toggle = document.body.querySelector<HTMLButtonElement>('button[role="switch"]')!;
      expect(toggle.getAttribute("aria-checked")).toBe("false");

      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).not.toHaveProperty("assign");
    });

    it("still assigns a region-blocked provider when the switch is turned on", async () => {
      testAnswer = { ok: false, ms: 120, code: "region_blocked", error: "Anthropic 不对这个地区提供服务" };
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      act(() => document.body.querySelector<HTMLButtonElement>('button[role="switch"]')!.click());
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toMatchObject({ assign: ["assistant", "agent.new"] });
    });

    it("goes back to the providers from a blocked region's 换一家", async () => {
      testAnswer = { ok: false, ms: 120, code: "region_blocked", error: "Anthropic 不对这个地区提供服务" };
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      act(() => button("换一家")!.click());
      await flush();
      const rows = [...document.body.querySelectorAll("ul li")].map((li) => li.textContent ?? "");
      expect(rows).toHaveLength(4);
      expect(keyInput()).toBeNull();
    });

    it("does not carry a provider's key to the next one picked after 换一家", async () => {
      testAnswer = { ok: false, ms: 120, code: "region_blocked", error: "Anthropic 不对这个地区提供服务" };
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      act(() => button("换一家")!.click());
      await flush();
      act(() => button("示例网关")!.click());
      expect(keyInput()!.value).toBe("");
      await waitAutoTest();
      const tests = calls.filter((c) => c.method === "POST" && c.path.endsWith("/launchers/test"));
      expect(tests.map((c) => (c.body as { preset?: string }).preset)).toEqual(["builtin/glm"]);
    });

    it("asks an older hub's preset for the name and sends no assign", async () => {
      Object.assign(getState(), { features: ["channels"] });
      await open();
      act(() => button("示例网关")!.click());
      expect(document.body.querySelector('button[role="switch"]')).toBeNull();
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      expect(button("保存")!.disabled).toBe(true);
      type(document.body.querySelector<HTMLInputElement>('input:not([type="password"])')!, "jv_team");
      expect(button("保存")!.disabled).toBe(false);
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toEqual({ name: "jv_team", api_key: "sk-test-123456", preset: "example-gateway/team" });
    });

    it("tests a Responses preset using its configured protocol", async () => {
      await open();
      act(() => button("示例 Responses")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      expect(keyTests()).toHaveLength(1);
      expect(keyTests()[0]!.body).toMatchObject({ preset: "example-gateway/api", api_key: "sk-test-123456" });
      expect(text()).toContain("Key 能用");
      expect(button("保存")!.disabled).toBe(false);
    });

    it("keeps a direct API off the main conversation: no switch, no assign", async () => {
      Object.assign(getState(), { features: ["builtin_presets", "assistant_readiness"] });
      readiness = withSteps("setup", [step("computer", "ok"), step("model", "todo", "no_model"), step("first_message", "todo")]);
      await open();
      act(() => button("示例 Responses")!.click());
      expect(document.body.querySelector('button[role="switch"]')).toBeNull();
      // said before saving: uses with no model picked may move to it
      expect(text()).toContain("没有单独选模型的用途，现在可能会改用它");
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toEqual({ api_key: "sk-test-123456", preset: "example-gateway/api" });
      expect(text()).toContain("主对话和 Agent 不能用它");
      expect(text()).not.toContain("要让主对话或 Agent 用它");
    });

    it("asks for the address and the auth only for the custom gateway", async () => {
      await open();
      act(() => button("自定义兼容网关")!.click());
      expect(text()).toContain("鉴权方式");
      expect(text()).toContain("地址");
    });

    it("lets a custom Responses provider test and discover using its selected protocol", async () => {
      await open();
      act(() => button("自定义兼容网关")!.click());
      act(() => button("直接 API")!.click());
      act(() => button("OpenAI Responses")!.click());
      const inputs = [...document.body.querySelectorAll<HTMLInputElement>("input")];
      type(inputs.find((input) => input.placeholder.includes("my_gateway"))!, "custom");
      type(inputs.find((input) => input.inputMode === "url")!, "https://api.example.com/prefix");
      type(keyInput(), "sk-test-123456");
      type(document.body.querySelector<HTMLInputElement>('input[aria-label="测试用的模型"]')!, "example-r");
      await act(async () => button("测试连接")!.click());
      await act(async () => button("获取模型列表")!.click());
      expect(keyTests()[0]!.body).toMatchObject({ api: "responses", model: "example-r", base_url: "https://api.example.com/prefix" });
      expect(calls.find((c) => c.path.endsWith("/launchers/discover"))?.body).toMatchObject({ api: "responses" });
    });

    it("tests, discovers and saves a Chat Completions provider", async () => {
      await open();
      act(() => button("自定义兼容网关")!.click());
      act(() => button("直接 API")!.click());
      act(() => button("Chat Completions")!.click());
      expect(text()).toContain("Chat Completions 兼容 API 的基础地址");
      expect(text()).not.toContain("鉴权方式");
      const inputs = [...document.body.querySelectorAll<HTMLInputElement>("input")];
      type(inputs.find((input) => input.placeholder.includes("my_gateway"))!, "custom");
      type(inputs.find((input) => input.inputMode === "url")!, "https://api.example.com/v1");
      type(keyInput(), "sk-test-123456");
      type(document.body.querySelector<HTMLInputElement>('input[aria-label="测试用的模型"]')!, "example-chat");
      await act(async () => button("测试连接")!.click());
      await act(async () => button("获取模型列表")!.click());
      expect(keyTests()[0]!.body).toMatchObject({ api: "chat", model: "example-chat", base_url: "https://api.example.com/v1" });
      expect(calls.find((c) => c.path.endsWith("/launchers/discover"))?.body).toMatchObject({ api: "chat" });
      act(() => button("下一步")!.click());
      type(document.body.querySelector<HTMLInputElement>('input[aria-label="手动添加模型 ID"]')!, "example-chat");
      act(() => button("添加")!.click());
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))?.body).toMatchObject({ kind: "api", api: "chat", auth: "api_key", model: "example-chat" });
    });

    it("saves discovered Chat models with inconsistent effort metadata", async () => {
      discovered = [{ id: "example-chat", context_window: 16000, efforts: ["low"], default_effort: "high" }];
      await open();
      act(() => button("自定义兼容网关")!.click());
      act(() => button("直接 API")!.click());
      act(() => button("Chat Completions")!.click());
      const inputs = [...document.body.querySelectorAll<HTMLInputElement>("input")];
      type(inputs.find((input) => input.placeholder.includes("my_gateway"))!, "custom");
      type(inputs.find((input) => input.inputMode === "url")!, "https://api.example.com/v1");
      type(keyInput(), "sk-test-123456");
      await act(async () => button("获取模型列表")!.click());
      act(() => button("下一步")!.click());
      expect(button("保存")!.disabled).toBe(false);
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))?.body).toMatchObject({
        api: "chat", models: [{ id: "example-chat", context_window: 16000 }],
      });
    });

    it("keeps supported chat headers while hiding other unsupported options", async () => {
      await open();
      act(() => button("自定义兼容网关")!.click());
      act(() => button("直接 API")!.click());
      const inputs = [...document.body.querySelectorAll<HTMLInputElement>("input")];
      type(inputs.find((input) => input.placeholder.includes("my_gateway"))!, "custom");
      type(inputs.find((input) => input.inputMode === "url")!, "https://api.example.com/v1");
      type(keyInput(), "sk-test-123456");
      const header = document.body.querySelector<HTMLTextAreaElement>('textarea[placeholder^="X-Name"]')!;
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      act(() => { setter.call(header, "X-Example: value"); header.dispatchEvent(new Event("input", { bubbles: true })); });
      act(() => button("下一步")!.click());
      type(document.body.querySelector<HTMLInputElement>('input[aria-label="手动添加模型 ID"]')!, "example-chat");
      act(() => button("添加")!.click());
      act(() => button("高级")!.click());
      type(document.body.querySelector<HTMLInputElement>('input[placeholder="http://127.0.0.1:7890"]')!, "http://proxy.example.com");
      type(document.body.querySelector<HTMLInputElement>('input[placeholder="localhost,127.0.0.1"]')!, "example.com");
      type(document.body.querySelector<HTMLInputElement>('input[placeholder="3000000"]')!, "1234");
      act(() => button("上一步")!.click());
      act(() => button("Chat Completions")!.click());
      await act(async () => button("测试连接")!.click());
      expect(keyTests()[0]!.body).toHaveProperty("headers", "X-Example: value");
      act(() => button("下一步")!.click());
      expect(text()).toContain("上下文限制、分档模型");
      expect(text()).toContain("模型列表中仍可记录各模型的上下文窗口");
      expect(document.body.querySelector('textarea[placeholder^="X-Name"]')).toBeNull();
      expect(document.body.querySelector('input[placeholder="http://127.0.0.1:7890"]')).toBeNull();
      expect(document.body.querySelector('input[placeholder="localhost,127.0.0.1"]')).toBeNull();
      expect(document.body.querySelector('input[placeholder="3000000"]')).toBeNull();
      expect(document.body.querySelector('textarea[placeholder^="NAME=value"]')).toBeNull();
      act(() => button("上一步")!.click());
      act(() => button("Anthropic Messages")!.click());
      act(() => button("下一步")!.click());
      expect(document.body.querySelector<HTMLInputElement>('input[placeholder="3000000"]')?.value).toBe("1234");
      expect(document.body.querySelector<HTMLInputElement>('input[placeholder="http://127.0.0.1:7890"]')?.value).toBe("http://proxy.example.com");
      act(() => button("上一步")!.click());
      act(() => button("Chat Completions")!.click());
      act(() => button("下一步")!.click());
      await act(async () => button("保存")!.click());
      const body = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))?.body;
      expect(body).toMatchObject({ api: "chat", headers: "X-Example: value" });
      for (const key of ["proxy", "no_proxy", "env", "timeout_ms", "compact_window", "max_context", "effort"]) expect(body).not.toHaveProperty(key);
    });

    it("keeps Chat effort metadata while hiding the wizard's thinking controls", async () => {
      act(() => root.render(<ProviderWizard existing={{ name: "chat", kind: "api", api: "chat", base_url: "https://api.example.com", model: "example-chat", has_key: true, models: [{ id: "example-chat", context_window: 16000, efforts: ["high"], default_effort: "high" }] }} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      act(() => button("下一步")!.click());
      expect(document.body.querySelector<HTMLInputElement>('input[aria-label="example-chat 的上下文窗口"]')?.value).toBe("16000");
      expect(document.body.querySelector('[aria-label="example-chat 支持的思考档位"]')).toBeNull();
      expect(document.body.querySelector('[aria-label="example-chat 的默认思考档位"]')).toBeNull();
      expect(text()).toContain("用途编辑器可以覆盖默认档位；此向导会保留这些设置");
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).not.toHaveProperty("models");
    });

    it("preserves existing Chat effort metadata when discovery updates context", async () => {
      discovered = [{ id: "example-chat", context_window: 32000, efforts: ["low"], default_effort: "low" }];
      act(() => root.render(<ProviderWizard existing={{ name: "chat", kind: "api", api: "chat", base_url: "https://api.example.com", model: "example-chat", has_key: true, models: [{ id: "example-chat", efforts: ["high"], default_effort: "high" }] }} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      await act(async () => button("获取模型列表")!.click());
      act(() => button("下一步")!.click());
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).toMatchObject({
        models: [{ id: "example-chat", context_window: 32000, efforts: ["high"], default_effort: "high" }],
      });
    });

    it("requires an explicit choice before clearing unsupported stored Chat settings", async () => {
      const existing = { name: "chat", kind: "api" as const, api: "chat" as const, base_url: "https://api.example.com", model: "sonnet", has_key: true, has_headers: true, has_env: true, proxy: "http://proxy.example.com", no_proxy: "example.com", timeout_ms: 1200, compact_window: 100, max_context: 200, effort: "high", opus_model: "tier-a", sonnet_model: "tier-b", haiku_model: "tier-c", fable_model: "tier-d", subagent_force: true };
      act(() => root.render(<ProviderWizard existing={existing} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      expect(text()).toContain("保存时清除这些设置");
      expect(text()).toContain("请先清除已保存的设置并保存供应商，再测试连接或获取模型列表");
      expect(button("测试连接")!.disabled).toBe(true);
      expect(button("获取模型列表")!.disabled).toBe(true);
      act(() => { button("测试连接")!.click(); button("获取模型列表")!.click(); });
      expect(calls.some((c) => /\/launchers\/(test|discover)$/.test(c.path))).toBe(false);
      const checkbox = document.body.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
      expect(checkbox.checked).toBe(false);
      expect(button("保存")!.disabled).toBe(true);
      expect(calls.some((c) => c.method === "PUT")).toBe(false);
      act(() => checkbox.click());
      expect(button("保存")!.disabled).toBe(false);
      expect(button("测试连接")!.disabled).toBe(true);
      expect(button("获取模型列表")!.disabled).toBe(true);
      act(() => { button("测试连接")!.click(); button("获取模型列表")!.click(); });
      expect(calls.some((c) => /\/launchers\/(test|discover)$/.test(c.path))).toBe(false);
      act(() => checkbox.click());
      expect(button("保存")!.disabled).toBe(true);
      act(() => checkbox.click());
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).toMatchObject({
        env: "", proxy: "", no_proxy: "", timeout_ms: 0, compact_window: 0, max_context: 0,
        model: "sonnet", opus_model: "", sonnet_model: "", haiku_model: "", fable_model: "", subagent_force: false,
      });
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).not.toHaveProperty("headers");
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).not.toHaveProperty("effort");
    });

    it("keeps the Chat Completions protocol when editing", async () => {
      act(() => root.render(<ProviderWizard existing={{ name: "chat", kind: "api", api: "chat", base_url: "https://api.example.com", model: "example-chat", has_key: true }} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      expect(text()).toContain("Chat Completions 兼容 API 的基础地址");
      expect(text()).not.toContain("鉴权方式");
      await act(async () => button("保存")!.click());
      expect(calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/chat"))?.body).toMatchObject({ api: "chat", auth: "api_key" });
    });

    it("leaves a main conversation that already answers in place unless told otherwise", async () => {
      Object.assign(getState(), { features: ["builtin_presets", "assistant_readiness"] });
      readiness = withSteps("full", [step("computer", "ok"), step("model", "ok"), step("first_message", "ok")]);
      await open();
      act(() => button("智谱 GLM")!.click());
      expect(document.body.querySelector('button[role="switch"]')?.getAttribute("aria-checked")).toBe("false");
      expect(text()).toContain("主对话现在在 小林的 MacBook 上已经能用");
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      const before = readinessGets();
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).not.toHaveProperty("assign");
      // saving asks for the readiness again, so the main conversation's card follows
      expect(readinessGets()).toBeGreaterThan(before);
    });

    it("waits for a slow readiness before deciding to take over the main conversation", async () => {
      Object.assign(getState(), { features: ["builtin_presets", "assistant_readiness"] });
      readiness = withSteps("full", [step("computer", "ok"), step("claude", "ok"), step("model", "ok"), step("first_message", "ok")]);
      let answer!: () => void;
      readinessGate = new Promise((r) => (answer = r));
      await open();
      act(() => button("智谱 GLM")!.click());
      // not known yet: no switch to read as on
      expect(document.body.querySelector('button[role="switch"]')).toBeNull();
      expect(text()).toContain("正在看主对话现在能不能用");
      type(keyInput(), "sk-test-123456");
      // the key test runs and saving is asked for while the readiness is still out: only the gate releases it
      await waitAutoTest();
      expect(keyTests()).toHaveLength(1);
      expect(document.body.querySelector('button[role="switch"]')).toBeNull();
      await act(async () => button("保存")!.click());
      await flush();
      expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/launchers"))).toBe(false);
      await act(async () => answer());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).not.toHaveProperty("assign");
    });
  });

  // docs/integrations/launchers.md "Device scope and on-demand delivery": the "Devices" step, sent only as changed.
  describe("ProviderWizard device scope", () => {
    const scoped = { name: "gw", base_url: "https://gw.example.com", model: "m1", has_key: true, auth: "bearer" as const, models: [{ id: "m1" }], share: "all" as const, delivery: "on_demand" as const, own_service: "skip" as const, key_machines: ["box"] };
    const put = () => calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/gw"));
    const scopeKeys = ["share", "scope_machines", "delivery", "own_service", "machine_keys"];
    const labelled = (label: string) => {
      const el = [...document.body.querySelectorAll("label")].find((l) => l.textContent === label);
      return document.getElementById(el!.htmlFor) as HTMLInputElement;
    };
    async function edit(existing: Record<string, unknown>) {
      act(() => root.render(<ProviderWizard existing={existing as never} onClose={() => {}} onSaved={() => {}} />));
      await flush();
    }
    const toDevices = () => {
      act(() => button("下一步")!.click());
      act(() => button("下一步")!.click());
    };

    beforeEach(() => {
      Object.assign(getState(), { features: ["builtin_presets", "launcher_scope"], machines: [{ id: "mbp", name: "MacBook", online: true }, { id: "box", name: "Test computer", online: true }] });
    });
    afterEach(() => {
      Object.assign(getState(), { machines: [] });
    });

    it("leaves the scope fields out of a PUT when they did not change", async () => {
      await edit(scoped);
      toDevices();
      expect(text()).toContain("我的所有电脑");
      await act(async () => button("保存")!.click());
      const body = put()?.body ?? {};
      for (const k of scopeKeys) expect(body, k).not.toHaveProperty(k);
    });

    it("has no Devices step for a provider whose hub has no scope", async () => {
      const { share: _share, delivery: _delivery, own_service: _own, key_machines: _keys, ...plain } = scoped;
      await edit(plain);
      act(() => button("下一步")!.click());
      expect(button("下一步")).toBeUndefined();
      await act(async () => button("保存")!.click());
      for (const k of scopeKeys) expect(put()?.body, k).not.toHaveProperty(k);
    });

    it("sends a computer's key only when one is typed, and \"\" to remove a stored one", async () => {
      await edit(scoped);
      toDevices();
      act(() => button("单台电脑的 Key")!.click());
      expect(text()).toContain("已有单独的 Key");
      type(labelled("MacBook 的 Key"), "sk-mbp-1");
      act(() => button("移除")!.click());
      await act(async () => button("保存")!.click());
      expect(put()?.body).toMatchObject({ machine_keys: { mbp: "sk-mbp-1", box: "" } });
      for (const k of ["share", "scope_machines", "delivery", "own_service"]) expect(put()?.body, k).not.toHaveProperty(k);
    });

    it("blocks saving chosen computers until one is checked", async () => {
      await edit(scoped);
      toDevices();
      act(() => button("指定电脑")!.click());
      expect(text()).toContain("至少选一台电脑");
      expect(button("保存")!.disabled).toBe(true);
      await act(async () => button("保存")!.click());
      expect(put()).toBeUndefined();
      act(() => button("Test computer")!.click());
      act(() => (document.body.querySelector('button[role="switch"][aria-label="每台电脑存一份"]') as HTMLButtonElement).click());
      expect(button("保存")!.disabled).toBe(false);
      await act(async () => button("保存")!.click());
      expect(put()?.body).toMatchObject({ share: "selected", scope_machines: ["box"], delivery: "push" });
      expect(put()?.body).not.toHaveProperty("own_service");
    });

    it("explains a provider saved before scopes existed", async () => {
      await edit({ ...scoped, delivery: "push", own_service: "use", legacy_scope: true, key_machines: [] });
      toDevices();
      expect(text()).toContain("这个供应商是在有电脑范围之前存的");
      await act(async () => button("保存")!.click());
      for (const k of scopeKeys) expect(put()?.body, k).not.toHaveProperty(k);
    });

    it("adds a preset with only the scope fields changed from the defaults", async () => {
      await open();
      act(() => button("智谱 GLM")!.click());
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      act(() => button("电脑")!.click());
      act(() => button("不给电脑（只在 hub）")!.click());
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toEqual({ api_key: "sk-test-123456", preset: "builtin/glm", assign: ["assistant", "agent.new"], share: "none" });
    });
  });

  // #5029: a provider has a display name in any language; the startup ID launches and settings refer to is the hub's to
  // make up (launcher_auto_name), typed only under More options, and never changes once saved.
  describe("ProviderWizard names", () => {
    /** The input a field's label names; null when it is not on screen. */
    const field = (label: string) => {
      const el = [...document.body.querySelectorAll("label")].find((l) => l.textContent === label);
      return el ? (document.getElementById(el.htmlFor) as HTMLInputElement) : null;
    };
    const note = (input: HTMLInputElement) => document.getElementById(input.getAttribute("aria-describedby") ?? "")?.textContent;
    const urlInput = () => document.body.querySelector<HTMLInputElement>('input[inputmode="url"]')!;
    const addModelInput = () => document.body.querySelector<HTMLInputElement>('input[aria-label="手动添加模型 ID"]');
    const alertText = () => document.body.querySelector('[role="alert"]')?.textContent;
    const autoName = () => Object.assign(getState(), { features: ["builtin_presets", "launcher_auto_name"] });
    /** The wizard, with the toasts it leaves. */
    async function show(existing: ProviderView | "new") {
      act(() => root.render(<><ProviderWizard existing={existing} onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
      await flush();
    }
    async function custom() {
      await show("new");
      act(() => button("自定义兼容网关")!.click());
    }
    function connect() {
      type(urlInput(), "https://relay.example.com/v1");
      type(keyInput(), "sk-test-123456");
    }

    // audit item 19: Next with nothing filled in said why at the foot of a scrolled dialog, out of sight; each field now
    // says its own problem, the first takes the focus and is brought into view, and a fixed field stops saying it
    it("says what each empty field needs under it when Next is pressed, focusing and showing the first", async () => {
      const scrolled: Element[] = [];
      Element.prototype.scrollIntoView = function (this: Element) { scrolled.push(this); };
      await custom();
      const id = field("启动 ID")!;
      const url = urlInput();
      expect(id.getAttribute("aria-invalid")).toBeNull();
      expect(url.getAttribute("aria-invalid")).toBeNull();
      expect(keyInput().getAttribute("aria-invalid")).toBeNull();
      act(() => button("下一步")!.click());
      expect(addModelInput()).toBeNull();
      expect(alertText()).toBeUndefined();
      expect(id.getAttribute("aria-invalid")).toBe("true");
      expect(note(id)).toBe("要填启动 ID");
      expect(url.getAttribute("aria-invalid")).toBe("true");
      expect(note(url)).toBe("要填地址");
      expect(keyInput().getAttribute("aria-invalid")).toBe("true");
      expect(note(keyInput())).toBe("要填 API Key");
      // a red edge in place of the field's inset (an added edge would lose to the inset)
      for (const input of [id, url, keyInput()]) {
        expect(input.className).toContain("shadow-[inset_0_0_0_1px_var(--red)]");
        expect(input.className).not.toContain("shadow-inset-field");
      }
      expect(document.activeElement).toBe(id);
      expect(scrolled.at(-1)?.contains(id)).toBe(true);
      expect(scrolled.at(-1)?.textContent).toContain("要填启动 ID");
      // the next press goes to the first field still wrong
      type(id, "team_relay");
      expect(id.getAttribute("aria-invalid")).toBeNull();
      act(() => button("下一步")!.click());
      expect(document.activeElement).toBe(url);
      connect();
      expect(url.getAttribute("aria-invalid")).toBeNull();
      expect(keyInput().getAttribute("aria-invalid")).toBeNull();
      act(() => button("下一步")!.click());
      expect(addModelInput()).not.toBeNull();
    });

    it("names a new gateway in any language and leaves its startup ID to the hub", async () => {
      autoName();
      await custom();
      expect(button("更多选项")!.getAttribute("aria-expanded")).toBe("false");
      expect(field("启动 ID")).toBeNull();
      const display = field("显示名")!;
      expect(display.className).not.toContain("font-mono");
      expect(note(display)).toBe("选供应商的地方都显示这个名字，用什么语言都行。");
      expect(display.placeholder).toBe("比如 团队中转");
      connect();
      // left empty, the hub names it after the host
      expect(display.placeholder).toBe("relay.example.com");
      type(display, "我的中转 站");
      act(() => button("下一步")!.click());
      type(addModelInput()!, "m1");
      act(() => button("添加")!.click());
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toMatchObject({ name: "", display_name: "我的中转 站", base_url: "https://relay.example.com/v1", model: "m1" });
      expect(text()).toContain("已新增 我的中转 站");
    });

    it("still asks an older hub's gateway for the startup ID, right under the display name", async () => {
      await custom();
      expect(button("更多选项")).toBeUndefined();
      const id = field("启动 ID")!;
      expect(id.placeholder).toBe("比如 my_gateway");
      type(field("显示名")!, "Team relay");
      connect();
      act(() => button("下一步")!.click());
      // said under the field, which takes the focus (audit item 19)
      expect(alertText()).toBeUndefined();
      expect(id.getAttribute("aria-invalid")).toBe("true");
      expect(note(id)).toBe("要填启动 ID");
      expect(document.activeElement).toBe(id);
      type(id, "team_relay");
      act(() => button("下一步")!.click());
      expect(addModelInput()).not.toBeNull();
    });

    it("says what is wrong with a startup ID only once one is typed, and opens More options to show it", async () => {
      autoName();
      await custom();
      connect();
      act(() => button("更多选项")!.click());
      const id = field("启动 ID")!;
      expect(id.placeholder).toBe("留空自动生成");
      expect(id.getAttribute("aria-invalid")).toBeNull();
      expect(note(id)).toBe("字母、数字、_ 和 -。启动命令、Agent 预设和模型配置都按它引用，添加后不能再改。");
      type(id, "1 bad");
      expect(id.getAttribute("aria-invalid")).toBe("true");
      expect(note(id)).toBe("启动 ID 只能用字母、数字、_ 和 -，以字母或 _ 开头");
      act(() => button("更多选项")!.click());
      expect(button("更多选项")!.getAttribute("aria-expanded")).toBe("false");
      act(() => button("下一步")!.click());
      expect(note(field("启动 ID")!)).toBe("启动 ID 只能用字母、数字、_ 和 -，以字母或 _ 开头");
      expect(button("更多选项")!.getAttribute("aria-expanded")).toBe("true");
      expect(document.activeElement).toBe(field("启动 ID"));
      expect(addModelInput()).toBeNull();
    });

    it("stops at a display name over 64 characters without keeping the connection from being checked", async () => {
      autoName();
      await custom();
      connect();
      const display = field("显示名")!;
      type(display, "字".repeat(65));
      expect(display.getAttribute("aria-invalid")).toBe("true");
      expect(note(display)).toBe("显示名最多 64 个字，不能换行");
      expect(button("测试连接")!.disabled).toBe(false);
      expect(button("获取模型列表")!.disabled).toBe(false);
      act(() => button("下一步")!.click());
      expect(note(display)).toBe("显示名最多 64 个字，不能换行");
      expect(document.activeElement).toBe(display);
      type(display, "字".repeat(64));
      expect(display.getAttribute("aria-invalid")).toBeNull();
      act(() => button("下一步")!.click());
      expect(addModelInput()).not.toBeNull();
    });

    it("renames a saved provider in the PUT and shows its startup ID read-only, with why", async () => {
      autoName();
      forgetProviderNames();
      await loadProviderNames();
      await show({ name: "gw", display_name: "Team relay", base_url: "https://gw.example.com", model: "m1", has_key: true, auth: "bearer", models: [{ id: "m1" }] });
      expect(text()).toContain("编辑 Team relay");
      const display = field("显示名")!;
      expect(display.value).toBe("Team relay");
      act(() => button("更多选项")!.click());
      const id = field("启动 ID")!;
      expect(id.disabled).toBe(true);
      expect(id.value).toBe("gw");
      expect(note(id)).toBe("不能改：电脑上的启动命令、Agent 预设和模型配置都按它引用。");
      // cleared, it shows the ID again
      type(display, "");
      expect(display.placeholder).toBe("gw");
      type(display, "团队中转");
      await act(async () => button("保存")!.click());
      await flush();
      const put = calls.find((c) => c.method === "PUT");
      expect(put).toMatchObject({ path: "/api/v1/launchers/gw", body: { display_name: "团队中转" } });
      expect(text()).toContain("已保存 团队中转");
      // other pages read the names again
      const reads = () => calls.filter((c) => c.path.endsWith("/model-config")).length;
      expect(reads()).toBe(1);
      await loadProviderNames();
      expect(reads()).toBe(2);
    });

    it("adds a preset under a display name of one's own, and calls its name field the startup ID", async () => {
      await open();
      act(() => button("智谱 GLM")!.click());
      act(() => button("更多选项")!.click());
      const display = field("显示名")!;
      expect(display.placeholder).toBe("智谱 GLM");
      expect(field("启动 ID")!.placeholder).toBe("留空自动生成");
      type(display, "团队的 GLM");
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      await act(async () => button("保存")!.click());
      await flush();
      const post = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
      expect(post?.body).toEqual({ display_name: "团队的 GLM", api_key: "sk-test-123456", preset: "builtin/glm", assign: ["assistant", "agent.new"] });
    });

    it("says why Save is off when More options folds a mistake away", async () => {
      await open();
      act(() => button("智谱 GLM")!.click());
      act(() => button("更多选项")!.click());
      type(field("显示名")!, "长".repeat(65));
      type(keyInput(), "sk-test-123456");
      await waitAutoTest();
      const alert = () => [...document.body.querySelectorAll('[role="alert"]')].map((a) => a.textContent).join("");
      expect(alert()).toBe("");
      act(() => button("更多选项")!.click());
      expect(alert()).toBe("显示名最多 64 个字，不能换行");
      expect(button("保存")!.disabled).toBe(true);
    });

    it("says a Messages address's trailing /v1 goes by itself, and that other bases are used as typed", async () => {
      await custom();
      const hint = () => note(urlInput());
      const dropped = "Anthropic Messages 兼容网关的基础地址；末尾的 /v1 会自动去掉。";
      expect(hint()).toBe(dropped);
      for (const [kind, want] of [
        ["Codex", "Responses 兼容 API 的基础地址，按填写的原样使用（大多以 /v1 结尾）。"],
        ["Antigravity", "Gemini 兼容 API 的基础地址，按填写的原样使用。"],
        ["直接 API", dropped],
        ["OpenAI Responses", "Responses 兼容 API 的基础地址。"],
        ["Chat Completions", "Chat Completions 兼容 API 的基础地址。"],
      ]) {
        act(() => button(kind)!.click());
        expect(hint(), kind).toBe(want);
      }
    });
  });

  // A gateway that lists more models than the wizard checks by itself (AUTO_CHECK): what was found is one click from where
  // it was fetched, a filter narrows a long list, and any row can be made the default, which checks it.
  describe("ProviderWizard with many models", () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ id: `gw-model-${String(i + 1).padStart(2, "0")}`, context_window: 200000 }));
    const saved: ProviderView = { name: "gw", base_url: "https://gw.example.com", model: "m1", has_key: true, auth: "bearer", models: [{ id: "m1" }] };
    async function fetchModels(list: Record<string, unknown>[]) {
      discovered = list;
      act(() => root.render(<><ProviderWizard existing={saved} onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
      await flush();
      await act(async () => button("获取模型列表")!.click());
      await flush();
    }
    const rows = () => [...document.body.querySelectorAll<HTMLElement>("li[data-model]")].map((r) => r.dataset.model);
    const checked = () => [...document.body.querySelectorAll('[role="checkbox"][aria-checked="true"]')].map((b) => b.closest("li")?.getAttribute("data-model"));
    const filter = () => document.body.querySelector<HTMLInputElement>('input[placeholder="筛选模型"]');

    it("goes to Choose models from the line of the models found", async () => {
      await fetchModels([{ id: "m1" }, ...many]);
      const found = [...document.body.querySelectorAll('[role="status"]')].find((s) => s.textContent?.includes("找到 21 个模型。"))!;
      expect(found.textContent).not.toContain("下一步");
      act(() => [...found.querySelectorAll("button")].find((b) => b.textContent === "选择模型")!.click());
      expect(rows()).toHaveLength(21);
      expect(checked()).toEqual(["m1"]);
    });

    it("filters a long list by ID and name, and says when nothing matches", async () => {
      await fetchModels([{ id: "m1" }, ...many, { id: "gw-x", name: "Example Long Name" }]);
      act(() => button("下一步")!.click());
      type(filter()!, "MODEL-1");
      expect(rows()).toEqual(many.slice(9, 19).map((m) => m.id));
      type(filter()!, "long name");
      expect(rows()).toEqual(["gw-x"]);
      type(filter()!, "no-such-model");
      expect(rows()).toEqual([]);
      expect(text()).toContain("没有匹配的模型。");
    });

    it("has no filter for a short list", async () => {
      await fetchModels([{ id: "m1" }, { id: "m2" }]);
      act(() => button("下一步")!.click());
      expect(rows()).toEqual(["m1", "m2"]);
      expect(filter()).toBeNull();
    });

    it("makes an unchecked model the default in one step, checking it, and saves both", async () => {
      await fetchModels([{ id: "m1" }, ...many]);
      act(() => button("下一步")!.click());
      const row = document.body.querySelector<HTMLElement>('li[data-model="gw-model-05"]')!;
      act(() => [...row.querySelectorAll("button")].find((b) => b.textContent === "设为默认")!.click());
      expect(checked()).toEqual(["m1", "gw-model-05"]);
      expect(row.textContent).toContain("默认");
      await act(async () => button("保存")!.click());
      await flush();
      const put = calls.find((c) => c.method === "PUT")!;
      expect(put.body).toMatchObject({ model: "gw-model-05" });
      expect((put.body!.models as { id: string }[]).map((m) => m.id)).toEqual(["m1", "gw-model-05"]);
    });
  });
});

// Settings › Model providers › a custom gateway's sign-in method (#5329): on a hub with
// launcher_auth_auto a new gateway starts on Automatic, the Connect step's check finds Bearer or x-api-key, a line names
// it and the save stores it; the choice waits under "More options". A saved provider shows its method and keeps it unless
// it is changed; an older hub keeps the two-way choice on the step and is never sent "auto".
describe("auth", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = authStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  const NEW_HUB = ["builtin_presets", "launcher_auto_name", "launcher_auth_auto"];

  const OLD_HUB = ["builtin_presets", "launcher_auto_name"];

  const saved: ProviderView = { name: "gw", display_name: "Team gateway", base_url: "https://gw.example.com", has_key: true, auth: "bearer", model: "m1", models: [{ id: "m1" }] };

  let calls: Call[];

  // what "Test connection" answers for a body
  let answer: (body: Record<string, unknown>) => Record<string, unknown>;

  let host: HTMLDivElement;

  let root: Root;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  const buttons = (key: string) => [...document.body.querySelectorAll("button")].filter((el) => el.textContent?.trim().startsWith(t(key)));

  function click(key: string) {
    const [found] = buttons(key);
    expect(found, key).toBeDefined();
    act(() => found!.click());
  }

  function input(selector: string) {
    const found = document.body.querySelector<HTMLInputElement>(selector);
    expect(found, selector).not.toBeNull();
    return found!;
  }

  function type(el: HTMLInputElement, value: string) {
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const urlInput = () => input('input[inputmode="url"]');

  const keyInput = () => input('input[type="password"]');

  /** The Bearer / x-api-key choice, wherever it is drawn; null when it is not. */
  const authGroup = () => document.body.querySelector<HTMLElement>(`[role="radiogroup"][aria-label="${t("settings-providerwizard.auth")}"]`);

  const authOptions = () => [...(authGroup()?.querySelectorAll<HTMLButtonElement>('[role="radio"]') ?? [])].map((b) => [b.textContent, b.getAttribute("aria-checked")]);

  function pickAuth(label: string) {
    const option = [...authGroup()!.querySelectorAll<HTMLButtonElement>('[role="radio"]')].find((b) => b.textContent === label);
    act(() => option!.click());
  }

  const moreOptions = () => [...document.body.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")].find((b) => b.textContent?.startsWith(t("settings-providerwizard.more_options")))!;

  const probes = (kind: "test" | "discover") => calls.filter((c) => c.path.endsWith(`/launchers/${kind}`));

  const sentAuth = () => calls.filter((c) => c.body && "auth" in c.body).map((c) => c.body!.auth);

  const foundLine = (method: string) => t("settings-providerwizard.auth_found", { method });

  const currentLine = (method: string) => t("settings-providerwizard.auth_current", { method });

  // The Connect step's check waits this long after the address and key stop changing (PROVIDER_INPUT_IDLE_MS in lib/providers.ts).
  const AUTO = 700;

  async function advance(ms: number) {
    await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await flush();
  }

  async function draw(existing: ProviderView | "new" | null) {
    act(() => root.render(<ProviderWizard existing={existing} onClose={() => {}} onSaved={() => {}} />));
    await flush();
  }

  /** A new custom gateway with its address and key typed, its check run. */
  async function newGateway(url = "https://gw.example.com", key = "sk-example-123456") {
    await draw("new");
    click("settings-providerwizard.custom");
    type(urlInput(), url);
    act(() => { urlInput().focus(); urlInput().blur(); });
    type(keyInput(), key);
    await advance(AUTO);
  }

  async function saveNew() {
    click("settings-providerwizard.next");
    click("common.save");
    await flush();
    return calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))!.body!;
  }

  async function saveEdit() {
    click("common.save");
    await flush();
    return calls.find((c) => c.method === "PUT")!.body!;
  }

  beforeEach(() => {
    // only timers are faked: promises, fetch and React's scheduling keep running for real
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    // a gateway that takes x-api-key only: "auto" finds it, Bearer is refused
    answer = (b) => (b.auth === "bearer" ? { ok: false, ms: 80, model: b.model, error: "The gateway refused this key", code: "auth" } : { ok: true, ms: 120, model: b.model, ...(b.auth === "auto" ? { auth: "api_key" } : {}) });
    Object.assign(getState(), { features: NEW_HUB });
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call: Call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: [{ id: "m1" }] }));
      if (call.path.endsWith("/launchers/test")) return Promise.resolve(json(answer(call.body!)));
      if (call.path.endsWith("/launchers") && call.method === "POST") return Promise.resolve(json({ launcher: { name: "gw-example-com", display_name: "gw.example.com" } }));
      if (call.method === "PUT") return Promise.resolve(json({ launcher: { name: "gw", display_name: "Team gateway" } }));
      return Promise.resolve(json({ error: "not found" }, 404));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("a new gateway on a hub that finds the sign-in method", () => {
    it("asks nothing on the step: Automatic waits under More options, which says it holds it", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      expect(authGroup()).toBeNull();
      expect(moreOptions().textContent).toContain(t("settings-providerwizard.more_options_badge_auth"));
      act(() => moreOptions().click());
      expect(authOptions()).toEqual([[t("settings-providerwizard.auth_auto"), "true"], ["Bearer", "false"], ["x-api-key", "false"]]);
      expect(text()).toContain(t("settings-providerwizard.auth_auto_hint"));
      // nothing found yet: no line names a method
      expect(text()).not.toContain(foundLine("Bearer"));
      expect(text()).not.toContain(foundLine("x-api-key"));
    });

    it("finds the method with its check, names it, sends it from then on and saves it", async () => {
      await newGateway();
      expect(probes("discover")[0]!.body).toMatchObject({ auth: "auto" });
      expect(probes("test")[0]!.body).toMatchObject({ auth: "auto", model: "m1" });
      expect(text()).toContain(foundLine("x-api-key"));
      // another test or fetch by hand sends what was found
      act(() => buttons("settings-providerwizard.test")[0]!.click());
      await flush();
      act(() => buttons("settings-providerwizard.discover")[0]!.click());
      await flush();
      expect(probes("test")[1]!.body).toMatchObject({ auth: "api_key" });
      expect(probes("discover")[1]!.body).toMatchObject({ auth: "api_key" });
      expect(text()).toContain(foundLine("x-api-key"));
      // Change opens More options with Automatic still chosen
      click("settings-providerwizard.auth_change");
      expect(moreOptions().getAttribute("aria-expanded")).toBe("true");
      expect(authOptions()[0]).toEqual([t("settings-providerwizard.auth_auto"), "true"]);
      expect(buttons("settings-providerwizard.auth_change")).toHaveLength(0);
      expect((await saveNew()).auth).toBe("api_key");
      expect(sentAuth().filter((a) => a === "auto")).toHaveLength(2);
    });

    it.each(["key", "address"] as const)("forgets the method found when the %s changes, and checks again", async (field) => {
      await newGateway();
      expect(text()).toContain(foundLine("x-api-key"));
      // this one only takes Bearer
      answer = (b) => (b.auth === "api_key" ? { ok: false, ms: 80, model: b.model, error: "The gateway refused this key", code: "auth" } : { ok: true, ms: 90, model: b.model, ...(b.auth === "auto" ? { auth: "bearer" } : {}) });
      if (field === "key") type(keyInput(), "sk-example-654321");
      else type(urlInput(), "https://relay.example.com");
      expect(text()).not.toContain(foundLine("x-api-key"));
      if (field === "address") act(() => { urlInput().focus(); urlInput().blur(); });
      await advance(AUTO);
      expect(probes("discover").at(-1)!.body).toMatchObject({ auth: "auto" });
      expect(probes("test").at(-1)!.body).toMatchObject({ auth: "auto" });
      expect(text()).toContain(foundLine("Bearer"));
      expect((await saveNew()).auth).toBe("bearer");
    });

    it("finds nothing when the check fails: no line, and saving keeps Bearer", async () => {
      answer = (b) => ({ ok: false, ms: 80, model: b.model, error: "The gateway refused this key", code: "auth" });
      await newGateway();
      expect(text()).toContain("The gateway refused this key");
      expect(text()).not.toContain(foundLine("Bearer"));
      expect(text()).not.toContain(foundLine("x-api-key"));
      expect(buttons("settings-providerwizard.auth_change")).toHaveLength(0);
      expect((await saveNew()).auth).toBe("bearer");
    });

    it("drops a test's answer that comes for a method no longer chosen", async () => {
      let release: () => void = () => {};
      await draw("new");
      click("settings-providerwizard.custom");
      type(urlInput(), "https://gw.example.com");
      act(() => { urlInput().focus(); urlInput().blur(); });
      // hold the check's test until the method was changed by hand
      const fetch = globalThis.fetch as ReturnType<typeof vi.fn>;
      const plain = fetch.getMockImplementation() as typeof globalThis.fetch;
      fetch.mockImplementation((url: RequestInfo | URL, init?: RequestInit) => {
        const reply = plain(url, init);
        if (!String(url).endsWith("/launchers/test") || JSON.parse(String(init!.body)).auth !== "auto") return reply;
        return new Promise<Response>((resolve) => { release = () => resolve(reply); });
      });
      type(keyInput(), "sk-example-123456");
      await advance(AUTO);
      expect(probes("test")).toHaveLength(1);
      act(() => moreOptions().click());
      pickAuth("Bearer");
      await act(async () => release());
      await flush();
      expect(text()).not.toContain(foundLine("x-api-key"));
      expect(text()).toContain(currentLine("Bearer"));
    });

    it("names a method chosen by hand and sends it as it is", async () => {
      await newGateway();
      act(() => moreOptions().click());
      pickAuth("Bearer");
      expect(text()).toContain(currentLine("Bearer"));
      expect(text()).not.toContain(foundLine("x-api-key"));
      expect(text()).toContain(t("settings-providerwizard.auth_bearer_hint"));
      // a new method is a new connection: it is checked again with it
      await advance(AUTO);
      expect(probes("discover").at(-1)!.body).toMatchObject({ auth: "bearer" });
      expect(probes("test").at(-1)!.body).toMatchObject({ auth: "bearer" });
      expect(text()).toContain("The gateway refused this key");
      pickAuth("x-api-key");
      await advance(AUTO);
      expect(probes("test").at(-1)!.body).toMatchObject({ auth: "api_key" });
      expect(text()).toContain(currentLine("x-api-key"));
      expect((await saveNew()).auth).toBe("api_key");
    });

    it("asks nothing for Responses or Chat Completions, which always use Bearer", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      act(() => [...document.body.querySelectorAll("button")].find((b) => b.textContent === t("settings-providerwizard.direct_api"))!.click());
      act(() => [...document.body.querySelectorAll("button")].find((b) => b.textContent === "OpenAI Responses")!.click());
      expect(moreOptions().textContent).toContain(t("settings-providerwizard.startup_id"));
      expect(moreOptions().textContent).not.toContain(t("settings-providerwizard.auth"));
      act(() => moreOptions().click());
      expect(authGroup()).toBeNull();
    });
  });

  describe("a saved gateway on a hub that finds the sign-in method", () => {
    it("names its method, sends nothing on opening, and Change opens More options with it chosen", async () => {
      await draw({ ...saved, auth: "api_key" });
      await advance(AUTO);
      expect(probes("discover")).toHaveLength(0);
      expect(probes("test")).toHaveLength(0);
      expect(authGroup()).toBeNull();
      expect(text()).toContain(currentLine("x-api-key"));
      click("settings-providerwizard.auth_change");
      expect(authOptions()).toEqual([[t("settings-providerwizard.auth_auto"), "false"], ["Bearer", "false"], ["x-api-key", "true"]]);
      // the button that opened it is gone: the choice has the focus
      expect(buttons("settings-providerwizard.auth_change")).toHaveLength(0);
      expect(document.activeElement?.textContent).toBe("x-api-key");
      expect((await saveEdit()).auth).toBe("api_key");
    });

    it("checks which method works once Automatic is chosen, and saves the one found", async () => {
      await draw(saved);
      click("settings-providerwizard.auth_change");
      pickAuth(t("settings-providerwizard.auth_auto"));
      expect(text()).not.toContain(currentLine("Bearer"));
      await advance(AUTO);
      expect(probes("discover")[0]!.body).toMatchObject({ name: "gw", auth: "auto" });
      expect(probes("test")[0]!.body).toMatchObject({ name: "gw", auth: "auto" });
      expect(text()).toContain(foundLine("x-api-key"));
      expect((await saveEdit()).auth).toBe("api_key");
    });

    it("keeps what is stored when Automatic finds nothing", async () => {
      answer = (b) => ({ ok: false, ms: 80, model: b.model, error: "The gateway refused this key", code: "auth" });
      await draw(saved);
      click("settings-providerwizard.auth_change");
      pickAuth(t("settings-providerwizard.auth_auto"));
      await advance(AUTO);
      expect(probes("test")).toHaveLength(1);
      const body = await saveEdit();
      expect(body.auth).toBe("bearer");
      expect(sentAuth().filter((a) => a !== "auto")).toEqual(["bearer"]);
    });
  });

  describe("an older hub", () => {
    beforeEach(() => {
      Object.assign(getState(), { features: OLD_HUB });
    });

    it("keeps Bearer / x-api-key on the step, Bearer for a new gateway, and never sends Automatic", async () => {
      await newGateway();
      expect(authOptions()).toEqual([["Bearer", "true"], ["x-api-key", "false"]]);
      expect(moreOptions().textContent).toContain(t("settings-providerwizard.startup_id"));
      expect(moreOptions().textContent).not.toContain(t("settings-providerwizard.more_options_badge_auth"));
      expect(buttons("settings-providerwizard.auth_change")).toHaveLength(0);
      expect(text()).not.toContain(currentLine("Bearer"));
      expect(probes("test")[0]!.body).toMatchObject({ auth: "bearer" });
      pickAuth("x-api-key");
      await advance(AUTO);
      expect(probes("test").at(-1)!.body).toMatchObject({ auth: "api_key" });
      expect((await saveNew()).auth).toBe("api_key");
      expect(sentAuth()).not.toContain("auto");
    });

    it("takes Bearer for Automatic when the hub turns out not to find the method", async () => {
      Object.assign(getState(), { features: NEW_HUB });
      await draw("new");
      click("settings-providerwizard.custom");
      Object.assign(getState(), { features: OLD_HUB });
      await draw("new");
      expect(authOptions()).toEqual([["Bearer", "true"], ["x-api-key", "false"]]);
      type(urlInput(), "https://gw.example.com");
      act(() => { urlInput().focus(); urlInput().blur(); });
      type(keyInput(), "sk-example-123456");
      await advance(AUTO);
      expect(sentAuth()).toEqual(["bearer", "bearer"]);
    });

    it("opens a saved gateway with its method on the step", async () => {
      await draw({ ...saved, auth: "api_key" });
      expect(authOptions()).toEqual([["Bearer", "false"], ["x-api-key", "true"]]);
      expect(text()).not.toContain(currentLine("x-api-key"));
      expect((await saveEdit()).auth).toBe("api_key");
    });
  });

  describe("an agent that does not launch with the method", () => {
    it("asks nothing for Codex or Antigravity and names no method to the hub: they launch with their own key variables", async () => {
      for (const agent of ["Codex", "Antigravity"]) {
        calls = [];
        await draw(null);
        await draw("new");
        click("settings-providerwizard.custom");
        const kind = [...document.body.querySelectorAll<HTMLButtonElement>('[role="radio"]')].find((b) => b.textContent === agent);
        act(() => kind!.click());
        type(urlInput(), "https://gw.example.com");
        act(() => { urlInput().focus(); urlInput().blur(); });
        type(keyInput(), "sk-example-123456");
        await advance(AUTO);
        act(() => moreOptions().click());
        expect(authGroup(), agent).toBeNull();
        expect(probes("discover").length, agent).toBeGreaterThan(0);
        expect(sentAuth(), agent).toEqual([]);
        expect(text()).not.toContain(foundLine("x-api-key"));
      }
    });
  });
});

// #11075: provider request headers belong on Connect, before the checks that send them. These are mounted acceptance
// tests through the real form and HTTP client: add/edit, automatic/manual test and discovery, saved-name-only reads,
// replacement/removal, Chat Completions, and the runtime support or limitation said before a check.
describe("headers", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = headersStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  type Pending = Call & { resolve: (value: unknown, status?: number) => void; reject: (error: Error) => void };

  type Editor = ProviderView | "new" | null;

  type Runtime = {
    id: string;
    label: string;
    kind: "launcher" | "api";
    agent?: string;
    api: ProviderAPI;
    hint: string;
  };

  const RUNTIMES: Runtime[] = [
    { id: "claude", label: "Claude Code", kind: "launcher", agent: "claude", api: "messages", hint: "headers_runtime_claude" },
    { id: "codex", label: "Codex", kind: "launcher", agent: "codex", api: "messages", hint: "headers_runtime_codex" },
    { id: "agy", label: "Antigravity", kind: "launcher", agent: "agy", api: "messages", hint: "headers_runtime_agy" },
    { id: "messages", label: "Anthropic Messages", kind: "api", api: "messages", hint: "headers_runtime_direct" },
    { id: "responses", label: "OpenAI Responses", kind: "api", api: "responses", hint: "headers_runtime_direct" },
    { id: "chat", label: "Chat Completions", kind: "api", api: "chat", hint: "headers_runtime_direct" },
  ];

  // Codex is supported through env_http_headers; Antigravity has no arbitrary-header launch channel.
  const CONNECT_CASES = RUNTIMES.filter((r) => r.id === "claude" || r.id === "codex" || r.kind === "api");

  const HEADER = "X-Custom-Header: example-value";

  const REPLACEMENT = "X-Custom-Header: replacement-value\nX-Team: blue";

  const AUTO = 700;

  let calls: Call[];

  let pending: Pending[];

  let host: HTMLDivElement;

  let root: Root;

  let saved: Mock<() => void>;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  function button(key: string) {
    const found = [...document.body.querySelectorAll("button")].find((el) => el.textContent?.trim().startsWith(t(key)));
    expect(found, key).toBeDefined();
    return found!;
  }

  function click(key: string) { act(() => button(key).click()); }

  function clickText(label: string) {
    const found = [...document.body.querySelectorAll("button")].find((el) => el.textContent?.trim() === label);
    expect(found, label).toBeDefined();
    act(() => found!.click());
  }

  function input(selector: string) {
    const found = document.body.querySelector<HTMLInputElement>(selector);
    expect(found, selector).not.toBeNull();
    return found!;
  }

  function type(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
    const prototype = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    act(() => {
      Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  function headerLabel() {
    const found = [...document.body.querySelectorAll("label")].find((el) => el.textContent?.trim() === t("settings-providerwizard.headers"));
    expect(found, "Request headers on Connect").toBeDefined();
    return found!;
  }

  function headersBox() {
    const label = headerLabel();
    const found = document.getElementById(label.htmlFor);
    expect(found, "Request headers textarea").toBeInstanceOf(HTMLTextAreaElement);
    return found as HTMLTextAreaElement;
  }

  function headersText() {
    const label = headerLabel();
    return (label.closest("[data-provider-field]") ?? label.parentElement)?.textContent ?? "";
  }

  function typeHeaders(value: string) { type(headersBox(), value); }

  const urlInput = () => input('input[inputmode="url"]');

  const keyInput = () => input('input[type="password"]');

  const onConnect = () => expect(document.querySelector('[aria-current="step"]')?.textContent).toContain(t("settings-providerwizard.step_connect"));

  const probes = (kind: "test" | "discover") => pending.filter((r) => r.path.endsWith(`/launchers/${kind}`));

  const saves = () => calls.filter((c) => (c.method === "POST" && c.path === "/api/v1/launchers") || c.method === "PUT");

  function render(existing: Editor) {
    root.render(<ProviderWizard existing={existing} onClose={() => {}} onSaved={() => saved()} />);
  }

  async function draw(existing: Editor) {
    act(() => render(existing));
    await flush();
  }

  async function advance(ms: number) {
    await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await flush();
  }

  async function resolve(request: Pending, value?: unknown) {
    const answer = value ?? (request.path.endsWith("/test")
      ? { ok: true, ms: 123, model: String(request.body?.model || "m1") }
      : { models: [{ id: "m1" }] });
    await act(async () => request.resolve(answer));
    await flush();
  }

  function leave(el: HTMLInputElement) { act(() => { el.focus(); el.blur(); }); }

  function existingFor(runtime: Runtime, withHeaders = false): ProviderView {
    return {
      name: `${runtime.id}-gw`,
      kind: runtime.kind,
      ...(runtime.kind === "launcher" ? { agent: runtime.agent } : {}),
      api: runtime.api,
      base_url: "https://gw.example.com/v1",
      has_key: true,
      auth: runtime.kind === "api" && runtime.api !== "messages" ? "api_key" : "bearer",
      model: "m1",
      models: [{ id: "m1" }],
      ...(withHeaders ? { has_headers: true, header_names: ["X-Custom-Header", "X-Team"] } : {}),
    } as ProviderView;
  }

  async function choose(runtime: Runtime) {
    if (runtime.kind === "api") {
      click("settings-providerwizard.direct_api");
      if (runtime.api !== "messages") clickText(runtime.label);
    } else if (runtime.agent !== "claude") clickText(runtime.label);
  }

  async function startNew(runtime: Runtime, connect = true) {
    await draw("new");
    click("settings-providerwizard.custom");
    await choose(runtime);
    if (!connect) return;
    type(urlInput(), "https://gw.example.com/v1");
    leave(urlInput());
    type(keyInput(), "sk-example-123456");
  }

  async function saveEdit() {
    click("common.save");
    await flush();
    const call = saves().at(-1);
    expect(call?.method).toBe("PUT");
    return call!.body!;
  }

  beforeEach(() => {
    // Only timers are faked: promises, fetch and React scheduling keep running for real.
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    pending = [];
    saved = vi.fn();
    Object.assign(getState(), { features: ["builtin_presets", "launcher_auto_name", "launcher_auth_auto"], machines: [] });
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call: Call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (/\/launchers\/(discover|test)$/.test(call.path)) {
        return new Promise<Response>((resolve, reject) => pending.push({ ...call, resolve: (value, status) => resolve(json(value, status)), reject }));
      }
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/assistant/readiness")) return Promise.resolve(json({ error: "not found" }, 404));
      if (call.path === "/api/v1/launchers" && call.method === "POST") return Promise.resolve(json({ launcher: { name: "new-gw" } }));
      if (call.method === "PUT") return Promise.resolve(json({ launcher: { name: call.path.split("/").at(-1) } }));
      return Promise.resolve(json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("request headers on Connect (#11075)", () => {
    it.each(CONNECT_CASES)("add $label: headers precede and are sent by automatic and manual checks and Save", async (runtime) => {
      await startNew(runtime);
      onConnect();
      typeHeaders(HEADER);

      // The editor was available before the automatic model discovery and its follow-up inference check.
      await advance(AUTO);
      expect(probes("discover")).toHaveLength(1);
      expect(probes("discover")[0]!.body).toMatchObject({ headers: HEADER, api: runtime.api });
      await resolve(probes("discover")[0]!);
      expect(probes("test")).toHaveLength(1);
      expect(probes("test")[0]!.body).toMatchObject({ headers: HEADER, model: runtime.id === "codex" ? "gpt-5.4" : "m1" });
      await resolve(probes("test")[0]!);

      // The same draft, not a stale pre-header connection, is used by both manual operations too.
      click("settings-providerwizard.test");
      click("settings-providerwizard.discover");
      expect(probes("test")[1]!.body).toMatchObject({ headers: HEADER });
      expect(probes("discover")[1]!.body).toMatchObject({ headers: HEADER });
      await resolve(probes("test")[1]!);
      await resolve(probes("discover")[1]!);

      click("settings-providerwizard.next");
      click("common.save");
      await flush();
      expect(saved).toHaveBeenCalledOnce();
      expect(saves().at(-1)?.body).toMatchObject({ kind: runtime.kind, api: runtime.api, headers: HEADER });
    });

    it.each(CONNECT_CASES)("edit $label: replacement is used by manual test, discovery and Save", async (runtime) => {
      await draw(existingFor(runtime, true));
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      onConnect();
      expect(headersBox().value).toBe("");
      expect(headersText()).toContain("X-Custom-Header");
      expect(headersText()).toContain("X-Team");

      typeHeaders(REPLACEMENT);
      click("settings-providerwizard.test");
      click("settings-providerwizard.discover");
      expect(probes("test")[0]!.body).toMatchObject({ name: `${runtime.id}-gw`, headers: REPLACEMENT });
      expect(probes("discover")[0]!.body).toMatchObject({ name: `${runtime.id}-gw`, headers: REPLACEMENT });
      await resolve(probes("test")[0]!);
      await resolve(probes("discover")[0]!);
      expect(await saveEdit()).toMatchObject({ headers: REPLACEMENT });
    });

    it.each(CONNECT_CASES)("edit $label: removal is explicit and reaches manual test, discovery and Save", async (runtime) => {
      await draw(existingFor(runtime, true));
      onConnect();
      click("settings-providerwizard.headers_clear");
      expect(headersText()).toContain(t("settings-providerwizard.headers_cleared"));
      expect(headersBox().value).toBe("");

      click("settings-providerwizard.test");
      click("settings-providerwizard.discover");
      expect(probes("test")[0]!.body).toHaveProperty("headers", "");
      expect(probes("discover")[0]!.body).toHaveProperty("headers", "");
      await resolve(probes("test")[0]!);
      await resolve(probes("discover")[0]!);
      expect(await saveEdit()).toHaveProperty("headers", "");
    });

    it("a reopened editor shows configured names but never saved values, and an unchanged Save keeps them", async () => {
      // Be defensive even if an older or buggy hub includes values: the reopened form must not put them in the DOM.
      const read = {
        ...existingFor(RUNTIMES[0]!, true),
        headers: "X-Custom-Header: saved-header-secret\nX-Team: other-saved-secret",
      } as unknown as ProviderView;
      await draw(read);
      onConnect();
      expect(headersBox().value).toBe("");
      expect(headersText()).toContain("X-Custom-Header");
      expect(headersText()).toContain("X-Team");
      expect(text()).not.toContain("saved-header-secret");
      expect(text()).not.toContain("other-saved-secret");
      expect(await saveEdit()).not.toHaveProperty("headers");
    });

    it("a saved provider automatically checks replacement headers, and a later edit retires earlier results", async () => {
      await draw(existingFor(RUNTIMES[0]!, true));
      typeHeaders("X-Custom-Header: first-value");
      click("settings-providerwizard.test");
      click("settings-providerwizard.discover");
      expect(probes("test")[0]!.body).toHaveProperty("headers", "X-Custom-Header: first-value");
      expect(probes("discover")[0]!.body).toHaveProperty("headers", "X-Custom-Header: first-value");

      typeHeaders("X-Custom-Header: current-value");
      await resolve(probes("test")[0]!);
      await resolve(probes("discover")[0]!);
      expect(text()).not.toContain(t("lib-providers.test_ok", { ms: 123 }));
      expect(text()).not.toContain(t("settings-providerwizard.discover_found", { count: 1 }));

      await advance(AUTO);
      expect(probes("discover")).toHaveLength(2);
      expect(probes("discover")[1]!.body).toHaveProperty("headers", "X-Custom-Header: current-value");
      await resolve(probes("discover")[1]!);
      expect(probes("test")).toHaveLength(2);
      expect(probes("test")[1]!.body).toHaveProperty("headers", "X-Custom-Header: current-value");
      await resolve(probes("test")[1]!);
      expect(text()).toContain(t("lib-providers.test_ok", { ms: 123 }));
    });

    it("rejects a reserved header before checks or Next can send it", async () => {
      await startNew(RUNTIMES[0]!);
      typeHeaders("Authorization: protocol-managed");
      expect(headersBox().getAttribute("aria-invalid")).toBe("true");
      expect(button("settings-providerwizard.test").disabled).toBe(true);
      expect(button("settings-providerwizard.discover").disabled).toBe(true);
      click("settings-providerwizard.next");
      onConnect();
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      expect(saves()).toHaveLength(0);
    });
  });

  describe("runtime header support is explained before checks (#11075)", () => {
    it.each(RUNTIMES)("add and edit $label show their support or limitation on Connect", async (runtime) => {
      await startNew(runtime, false);
      onConnect();
      expect(headersText()).toContain(t(`settings-providerwizard.${runtime.hint}`));
      expect(pending).toHaveLength(0);

      await draw(null);
      await draw(existingFor(runtime));
      onConnect();
      expect(headersText()).toContain(t(`settings-providerwizard.${runtime.hint}`));
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
    });

    it.each(RUNTIMES.filter((r) => r.id === "agy"))("$label cannot report a misleading successful header-dependent model check", async (runtime) => {
      await startNew(runtime);
      typeHeaders(HEADER);
      expect(headersText()).toContain(t(`settings-providerwizard.${runtime.hint}`));
      expect(button("settings-providerwizard.test").disabled).toBe(true);
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
    });

    it("Antigravity keeps saved names and the explicit removal action visible beside its limitation", async () => {
      const runtime = RUNTIMES.find((r) => r.id === "agy")!;
      await draw(existingFor(runtime, true));
      expect(headersText()).toContain(t("settings-providerwizard.headers_runtime_agy"));
      expect(headersText()).toContain("X-Custom-Header");
      expect(headersText()).toContain("X-Team");

      click("settings-providerwizard.headers_clear");
      expect(headersText()).toContain(t("settings-providerwizard.headers_cleared"));
      click("settings-providerwizard.test");
      click("settings-providerwizard.discover");
      expect(probes("test")[0]!.body).toHaveProperty("headers", "");
      expect(probes("discover")[0]!.body).toHaveProperty("headers", "");
      await resolve(probes("test")[0]!);
      await resolve(probes("discover")[0]!);
      expect(await saveEdit()).toHaveProperty("headers", "");
    });
  });
});

// The wizard's side of #5193: "Found on your computers" on its first step (only on a hub that has it and with aliases to
// show; picking one hands it to the import), and a stored provider opened with what a paste brought: the models it
// lacks, checked, at "Choose models", or the pasted key at "Connect", saved only on Save.
describe("paste", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = pasteStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  const FOUND: FoundAlias[] = [
    { name: "cc_team", base_url: "https://gw.example.com", machine: "laptop", computer: "Laptop", online: true },
    { name: "cc_relay", base_url: "https://relay.example.org", machine: "desk", computer: "Desk", online: false },
  ];

  const STORED: ProviderView = { name: "gw_full", display_name: "Team gateway", base_url: "https://gw.example.com", auth: "bearer", has_key: true, model: "example-5", models: [{ id: "example-5" }] };

  let calls: Call[];

  let host: HTMLDivElement;

  let root: Root;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  const button = (label: string) => {
    const found = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
    expect(found, label).toBeDefined();
    return found!;
  };

  const foundList = () => document.body.querySelector("section ul");

  const put = () => calls.find((c) => c.method === "PUT");

  async function draw(existing: ProviderView | "new", props: { found?: FoundAlias[]; draft?: EditDraft | null; onImportAlias?: (a: FoundAlias) => void } = {}, features = ["builtin_presets", "launcher_auto_name", "launcher_import_parse"]) {
    Object.assign(getState(), { features });
    act(() => root.render(<ProviderWizard existing={existing} onClose={() => {}} onSaved={() => {}} {...props} />));
    await flush();
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (call.path.endsWith("/assistant/readiness")) return Promise.resolve(json({ error: "not found" }, 404));
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: [] }));
      if (call.path.endsWith("/launchers/test")) return Promise.resolve(json({ ok: true, ms: 90, model: "example-5" }));
      if (call.method === "PUT") return Promise.resolve(json({ launcher: STORED }));
      return Promise.resolve(json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("found on your computers", () => {
    it("lists the aliases with their host and computer, offline ones said so, and hands a picked one to the import", async () => {
      const picked: FoundAlias[] = [];
      await draw("new", { found: FOUND, onImportAlias: (a) => picked.push(a) });
      expect(text()).toContain(t("settings-providerwizard.found_title"));
      const rows = [...foundList()!.querySelectorAll("li")];
      expect(rows.map((li) => li.querySelector(".font-mono")?.textContent)).toEqual(["cc_team", "cc_relay"]);
      expect(rows[0]!.textContent).toContain("gw.example.com");
      expect(rows[0]!.textContent).toContain(t("settings-providerwizard.found_on", { computer: "Laptop" }));
      expect(rows[1]!.textContent).toContain(t("settings-providerwizard.found_on_offline", { computer: "Desk" }));
      act(() => rows[1]!.querySelector("button")!.click());
      expect(picked).toEqual([FOUND[1]]);
    });

    it("shows no group with nothing found, nor on a hub without the feature", async () => {
      await draw("new", { found: [] });
      expect(text()).not.toContain(t("settings-providerwizard.found_title"));
      expect(text()).toContain(t("settings-providerwizard.paste_title"));
      act(() => root.unmount());
      root = createRoot(host);
      await draw("new", { found: FOUND }, ["builtin_presets", "launcher_auto_name"]);
      expect(text()).not.toContain(t("settings-providerwizard.found_title"));
      expect(text()).not.toContain(t("settings-providerwizard.paste_title"));
      // the list is what it was: no rows other than the custom gateway
      expect(document.body.querySelectorAll("ul li")).toHaveLength(1);
    });
  });

  describe("a stored provider opened from a paste", () => {
    it("opens at Choose models with the models it lacks, checked, and saves them only on Save", async () => {
      await draw(STORED, { draft: { step: "models", models: [{ id: "example-5" }, { id: "example-5-air", context_window: 64000 }] } });
      expect(document.body.querySelector('[aria-current="step"]')!.textContent).toContain(t("settings-providerwizard.step_models"));
      const rows = [...document.body.querySelectorAll("li[data-model]")].map((li) => [li.getAttribute("data-model"), li.querySelector('[role="checkbox"]')!.getAttribute("aria-checked")]);
      expect(rows).toEqual([["example-5", "true"], ["example-5-air", "true"]]);
      expect(put()).toBeUndefined();
      act(() => button(t("common.save")).click());
      await flush();
      expect(put()!.path).toMatch(/\/launchers\/gw_full$/);
      // no_effort is named for every model: the hub clears a report the web leaves out (#8796)
      expect(put()!.body!.models).toEqual([{ id: "example-5", no_effort: false }, { id: "example-5-air", context_window: 64000, no_effort: false }]);
      expect(put()!.body!.api_key).toBeUndefined();
    });

    it("opens at Connect with the pasted key, checks it by itself, and saves it on Save", async () => {
      await draw(STORED, { draft: { step: "connect", api_key: "sk-example-new" } });
      expect(document.body.querySelector('[aria-current="step"]')!.textContent).toContain(t("settings-providerwizard.step_connect"));
      expect(document.body.querySelector<HTMLInputElement>('input[type="password"]')!.value).toBe("sk-example-new");
      await act(async () => { await vi.advanceTimersByTimeAsync(700); });
      await flush();
      expect(calls.find((c) => c.path.endsWith("/launchers/discover"))!.body).toMatchObject({ name: "gw_full", api_key: "sk-example-new" });
      act(() => button(t("common.save")).click());
      await flush();
      expect(put()!.body).toMatchObject({ api_key: "sk-example-new", base_url: "https://gw.example.com" });
      expect(put()!.body!.models).toBeUndefined();
    });

    it("opens as before without one", async () => {
      await draw(STORED);
      expect(document.body.querySelector('[aria-current="step"]')!.textContent).toContain(t("settings-providerwizard.step_connect"));
      expect(document.body.querySelector<HTMLInputElement>('input[type="password"]')!.value).toBe("");
    });
  });
});

// Exercise the mounted Settings wizard through its real HTTP client and form controls.
describe("requests", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = requestsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Editor = ProviderView | "new" | null;

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  type Pending = Call & { signal?: AbortSignal | null; resolve: (value: unknown, status?: number) => void; reject: (error: Error) => void };

  const a: ProviderView = { name: "provider-a", base_url: "https://a.example.com", has_key: true, auth: "bearer" };

  const b: ProviderView = { name: "provider-b", base_url: "https://b.example.com", has_key: true, auth: "bearer" };

  let calls: Call[];

  let pending: Pending[];

  let deferSave: boolean;

  let host: HTMLDivElement;

  let root: Root;

  let saved: () => void;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  function button(key: string) {
    const found = [...document.body.querySelectorAll("button")].find((el) => el.textContent?.trim().startsWith(t(key)));
    expect(found, key).toBeDefined();
    return found!;
  }

  function click(key: string) { act(() => button(key).click()); }

  function input(selector: string) {
    const found = document.body.querySelector<HTMLInputElement>(selector);
    expect(found, selector).not.toBeNull();
    return found!;
  }

  function type(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
    const prototype = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    act(() => {
      Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  function render(existing: Editor) {
    root.render(<ProviderWizard existing={existing} onClose={() => render(null)} onSaved={saved} />);
  }

  async function draw(existing: Editor) {
    act(() => render(existing));
    await flush();
  }

  async function settle(request: Pending, outcome: "success" | "http error" | "network error", id = "a-only-model") {
    await act(async () => {
      if (outcome === "network error") request.reject(new Error("Retired request failed"));
      else if (outcome === "http error") request.resolve({ error: "Retired request failed" }, 502);
      else request.resolve(request.path.endsWith("/test") ? { ok: true, ms: 123, model: id } : { models: [{ id }] });
    });
    await flush();
  }

  async function addModel(id: string) {
    type(input(`[aria-label="${t("settings-providerwizard.add_model_id")}"]`), id);
    click("settings-providerwizard.add");
  }

  async function save() {
    click("common.save");
    await flush();
    expect(saved).toHaveBeenCalledOnce();
    return calls.find((c) => c.method === "PUT")!;
  }

  // The Connect step's automatic check waits this long after the address and key stop changing (PROVIDER_INPUT_IDLE_MS in lib/providers.ts). Timers are fake, so nothing fires unless a test advances them.
  const AUTO = 700;

  async function advance(ms: number) {
    await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await flush();
  }

  const nameInput = () => input('input[placeholder*="my_gateway"]');

  const urlInput = () => input('input[inputmode="url"]');

  const keyInput = () => input('input[type="password"]');

  const primary = (key: string) => button(key).classList.contains("bg-ink");

  async function resolve(request: Pending, value: unknown) {
    await act(async () => request.resolve(value));
    await flush();
  }

  /** Leaves a field (focus, then away), as Tab or a click elsewhere does. */
  function leave(el: HTMLInputElement) {
    act(() => { el.focus(); el.blur(); });
  }

  /** Pastes `text`: over all the field's text (`whole`), or at the caret after it. As a browser does, the paste event
   *  carries the text, then the field changes (only when its text does). */
  function paste(el: HTMLInputElement, text: string, whole = true) {
    act(() => {
      const before = el.value;
      if (whole) el.setSelectionRange(0, before.length);
      else el.setSelectionRange(before.length, before.length);
      const event = new Event("paste", { bubbles: true });
      Object.defineProperty(event, "clipboardData", { value: { getData: () => text } });
      el.dispatchEvent(event);
      const after = whole ? text.replace(/[\r\n]+/g, "") : before + text;
      if (after === before) return;
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, after);
      el.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertFromPaste" }));
    });
  }

  async function newGateway(url = "https://a.example.com", key = "example-key-a") {
    await draw("new");
    click("settings-providerwizard.custom");
    type(urlInput(), url);
    leave(urlInput());
    type(keyInput(), key);
  }

  beforeEach(() => {
    // only timers are faked: promises, fetch and React's scheduling keep running for real
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    pending = [];
    deferSave = false;
    saved = vi.fn();
    Object.assign(getState(), { features: ["builtin_presets"], machines: [{ id: "computer-b", name: "Computer B", online: true }] });
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (/\/launchers\/(discover|test)$/.test(call.path) || (deferSave && call.method === "PUT")) {
        return new Promise<Response>((resolve, reject) => pending.push({ ...call, signal: init?.signal, resolve: (value, status) => resolve(json(value, status)), reject }));
      }
      return Promise.resolve(json(call.path.endsWith("/presets") ? { presets: [{ id: "example/preset", plugin: "example", name: "Synthetic provider", kind: "launcher", base_url: "https://preset.example.com", model: "preset-model" }] } : {}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("provider discovery ownership", () => {
    it("does not save A's deferred models into B after closing and reopening (#1314)", async () => {
      await draw(a);
      click("settings-providerwizard.discover");
      expect(pending[0]!.body).toEqual({ name: "provider-a", base_url: "https://a.example.com", auth: "bearer", api: "messages", agent: "claude" });
      click("common.cancel");
      expect(pending[0]!.signal?.aborted).toBe(true);
      await draw(b);
      await settle(pending[0]!, "success");
      click("settings-providerwizard.next");
      expect(document.querySelector('[data-model="a-only-model"]')).toBeNull();
      await addModel("b-manual");
      expect(await save()).toMatchObject({ path: "/api/v1/launchers/provider-b", body: { name: "provider-b", base_url: "https://b.example.com", model: "b-manual", models: [{ id: "b-manual" }] } });
    });

    it("aborts both probes when a direct API switches the computer that sends requests", async () => {
      await draw({ ...a, kind: "api", api: "messages", model: "saved-model" });
      click("settings-providerwizard.discover");
      click("settings-providerwizard.test");
      expect(pending[0]!.body).toMatchObject({ via_machine: "" });
      expect(pending[1]!.body).toMatchObject({ via_machine: "" });

      const via = document.querySelector<HTMLSelectElement>(`select[aria-label="${t("settings-providerwizard.via")}"]`)!;
      act(() => {
        via.value = "computer-b";
        via.dispatchEvent(new Event("change", { bubbles: true }));
      });
      expect(pending.map((r) => r.signal?.aborted)).toEqual([true, true]);
      click("settings-providerwizard.discover");
      click("settings-providerwizard.test");
      expect(pending[2]!.body).toMatchObject({ via_machine: "computer-b" });
      expect(pending[3]!.body).toMatchObject({ via_machine: "computer-b" });

      await settle(pending[0]!, "success");
      await settle(pending[1]!, "success");
      expect(button("settings-providerwizard.discover").getAttribute("aria-busy")).toBe("true");
      expect(button("settings-providerwizard.test").getAttribute("aria-busy")).toBe("true");
      await settle(pending[2]!, "success", "computer-b-model");
      await settle(pending[3]!, "success");
      click("settings-providerwizard.next");
      expect(document.querySelector('[data-model="a-only-model"]')).toBeNull();
      expect(document.querySelector('[data-model="computer-b-model"]')).not.toBeNull();
    });

    it.each(["switch provider", "reopen same provider"] as const)("retires a request when we %s, even with identical connection inputs", async (transition) => {
      await draw(a);
      click("settings-providerwizard.discover");
      if (transition === "reopen same provider") { await draw(null); await draw(a); }
      else await draw({ ...b, base_url: a.base_url });
      expect(button("settings-providerwizard.discover").disabled).toBe(false);
      click("settings-providerwizard.next");
      await addModel("current-edit");
      await settle(pending[0]!, "success");
      expect(document.querySelector('[data-model="a-only-model"]')).toBeNull();
      expect((await save()).body).toMatchObject({ model: "current-edit", models: [{ id: "current-edit" }] });
    });

    it.each(["success", "http error", "network error"] as const)("ignores retired %s and finally while the new editor is discovering", async (outcome) => {
      await draw(a);
      click("settings-providerwizard.discover");
      await draw(null);
      await draw(b);
      click("settings-providerwizard.discover");
      expect(pending).toHaveLength(2);
      await settle(pending[0]!, outcome);
      expect(button("settings-providerwizard.discover").getAttribute("aria-busy")).toBe("true");
      expect(text()).not.toContain("Retired request failed");
      expect(text()).not.toContain(t("settings-providerwizard.discover_found", { count: 1 }));
      await settle(pending[1]!, "success", "b-only-model");
      expect(button("settings-providerwizard.discover").disabled).toBe(false);
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ model: "b-only-model", models: [{ id: "b-only-model" }] });
    });

    it.each(["success", "http error", "network error"] as const)("ignores %s and finally from an earlier connection in the same editor", async (outcome) => {
      await draw(a);
      click("settings-providerwizard.discover");
      type(input('input[inputmode="url"]'), "https://b.example.com");
      expect(button("settings-providerwizard.discover").disabled).toBe(false);
      click("settings-providerwizard.discover");
      expect(pending[1]!.body).toMatchObject({ name: "provider-a", base_url: "https://b.example.com" });
      await settle(pending[0]!, outcome);
      expect(button("settings-providerwizard.discover").getAttribute("aria-busy")).toBe("true");
      expect(text()).not.toContain("Retired request failed");
      await settle(pending[1]!, "success", "current-model");
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ base_url: "https://b.example.com", model: "current-model", models: [{ id: "current-model" }] });
    });

    it("does not replace a completed fresh result with a retired failure", async () => {
      await draw(a);
      click("settings-providerwizard.discover");
      await draw(b);
      click("settings-providerwizard.discover");
      await settle(pending[1]!, "success", "b-model");
      await settle(pending[0]!, "network error");
      expect(text()).toContain(t("settings-providerwizard.discover_found", { count: 1 }));
      expect(text()).not.toContain("Retired request failed");
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ model: "b-model", models: [{ id: "b-model" }] });
    });

    it("retires custom discovery when picking a preset and returning to the same custom form", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      type(input('input[placeholder*="my_gateway"]'), "my_gateway");
      type(input('input[inputmode="url"]'), "https://a.example.com");
      type(input('input[type="password"]'), "example-key-a");
      click("settings-providerwizard.discover");
      act(() => document.querySelector<HTMLButtonElement>("ol button")!.click());
      act(() => [...document.querySelectorAll("button")].find((el) => el.textContent?.startsWith("Synthetic provider"))!.click());
      act(() => document.querySelector<HTMLButtonElement>("ol button")!.click());
      click("settings-providerwizard.custom");
      await settle(pending[0]!, "success");
      expect(button("settings-providerwizard.discover").disabled).toBe(false);
      expect(input('input[type="password"]').value).toBe("example-key-a");
      click("settings-providerwizard.next");
      expect(document.querySelector('[data-model="a-only-model"]')).toBeNull();
    });

    it.each(["endpoint", "key", "auth", "type", "protocol", "headers", "endpoint changed back"] as const)("invalidates discovery on %s edits without resetting the form", async (field) => {
      await draw("new");
      click("settings-providerwizard.custom");
      type(input('input[placeholder="e.g. my_gateway"], input[placeholder*="my_gateway"]'), "my_gateway");
      type(input('input[inputmode="url"]'), "https://a.example.com");
      type(input('input[type="password"]'), "example-key-a");
      click("settings-providerwizard.discover");
      if (field.startsWith("endpoint")) {
        type(input('input[inputmode="url"]'), "https://b.example.com");
        if (field === "endpoint changed back") type(input('input[inputmode="url"]'), "https://a.example.com");
      } else if (field === "key") type(input('input[type="password"]'), "example-key-b");
      else if (field === "auth") act(() => [...document.querySelectorAll("button")].find((el) => el.textContent === "x-api-key")!.click());
      else if (field === "type" || field === "protocol") {
        click("settings-providerwizard.direct_api");
        if (field === "protocol") act(() => [...document.querySelectorAll("button")].find((el) => el.textContent === "OpenAI Responses")!.click());
      } else {
        const headers = document.querySelector<HTMLTextAreaElement>('textarea[placeholder^="X-Name"]')!;
        type(headers, "X-Example: changed");
      }
      const expectedURL = field === "endpoint" ? "https://b.example.com" : "https://a.example.com";
      await settle(pending[0]!, "success");
      if (field !== "headers") {
        expect(input('input[inputmode="url"]').value).toBe(expectedURL);
        expect(input('input[type="password"]').value).toBe(field === "key" ? "example-key-b" : "example-key-a");
      }
      click("settings-providerwizard.next");
      expect(document.querySelector('[data-model="a-only-model"]')).toBeNull();
      await addModel("manual-model");
      click("common.save");
      await flush();
      const body = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))!.body;
      expect(body).toMatchObject({ base_url: expectedURL, model: "manual-model", models: [{ id: "manual-model" }] });
      if (field === "headers") expect(body?.headers).toBe("X-Example: changed");
    });

    it("allows retry after current discovery fails, then auto-selects models in the empty form", async () => {
      await draw(a);
      click("settings-providerwizard.discover");
      await settle(pending[0]!, "http error");
      expect(text()).toContain("Retired request failed");
      expect(button("settings-providerwizard.discover").disabled).toBe(false);
      click("settings-providerwizard.discover");
      expect(text()).not.toContain("Retired request failed");
      await settle(pending[1]!, "success", "discovered-model");
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ model: "discovered-model", models: [{ id: "discovered-model" }] });
    });

    it("merges valid results with current model edits, checked choices and an intentional default", async () => {
      await draw({ ...a, model: "original", models: [{ id: "original" }, { id: "keep-unchecked" }] });
      click("settings-providerwizard.discover");
      click("settings-providerwizard.next");
      act(() => document.querySelector<HTMLButtonElement>('[data-model="keep-unchecked"] [role="checkbox"]')!.click());
      type(input(`[aria-label="${t("settings-providerwizard.context_window", { id: "original" })}"]`), "12345");
      await addModel("manual-default");
      act(() => [...document.querySelectorAll<HTMLButtonElement>('[data-model="manual-default"] button')].find((el) => el.textContent === t("settings-providerwizard.set_default"))!.click());
      await act(async () => pending[0]!.resolve({ models: [{ id: "original", context_window: 99999 }, { id: "keep-unchecked" }, { id: "new-unchecked" }] }));
      await flush();
      expect(document.querySelector('[data-model="new-unchecked"] [role="checkbox"]')?.getAttribute("aria-checked")).toBe("false");
      expect(document.querySelector('[data-model="keep-unchecked"] [role="checkbox"]')?.getAttribute("aria-checked")).toBe("false");
      expect((await save()).body).toMatchObject({ model: "manual-default", models: [{ id: "original", context_window: 12345 }, { id: "manual-default" }] });
    });
  });

  describe("provider save ownership", () => {
    it("clears edited optional values while omitting untouched secrets and model metadata", async () => {
      await draw({
        ...a, display_name: "Displayed name", kind: "api", api: "messages",
        model: "saved-model", models: [{ id: "saved-model", image_input: false }],
        has_headers: true, has_env: true, via_machine: "computer-b", timeout_ms: 30000,
      });
      type(input('[data-provider-field="display_name"] input'), "");
      const via = document.querySelector<HTMLSelectElement>(`select[aria-label="${t("settings-providerwizard.via")}"]`)!;
      act(() => {
        via.value = "";
        via.dispatchEvent(new Event("change", { bubbles: true }));
      });
      const request = await save();
      expect(request.path).toBe("/api/v1/launchers/provider-a");
      expect(request.body).toMatchObject({ model: "saved-model", display_name: "", via_machine: "" });
      for (const key of ["api_key", "api_key_reference", "headers", "env", "models", "timeout_ms", "share"]) {
        expect(request.body).not.toHaveProperty(key);
      }
    });

    it("refreshes the saved list after a submitted edit completes without closing a newer editor", async () => {
      deferSave = true;
      await draw({ ...a, model: "saved-model" });
      click("common.save");
      expect(pending).toHaveLength(1);
      click("common.cancel");
      await draw({ ...b, model: "second-model" });

      await resolve(pending[0]!, { launcher: { name: "provider-a" } });
      expect(saved).toHaveBeenCalledOnce();
      expect(pending[0]!.signal).toBeUndefined();
      expect(urlInput().value).toBe(b.base_url);
      expect(button("common.save").disabled).toBe(false);
    });
  });

  it.each(["discover", "test"] as const)("keeps the latest %s request's busy/result ownership when clicks overlap before rerender", async (operation) => {
    await draw(a);
    const key = `settings-providerwizard.${operation}`;
    act(() => { button(key).click(); button(key).click(); });
    expect(pending).toHaveLength(2);
    await settle(pending[0]!, "http error");
    expect(button(key).getAttribute("aria-busy")).toBe("true");
    expect(text()).not.toContain("Retired request failed");
    await settle(pending[1]!, "success", "latest-model");
    expect(button(key).disabled).toBe(false);
    if (operation === "test") expect(document.querySelector('[role="status"]')?.textContent).toContain("123");
    else {
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ model: "latest-model", models: [{ id: "latest-model" }] });
    }
  });

  describe("connection test ownership", () => {
    it.each(["success", "http error", "network error"] as const)("ignores retired %s and finally while the new editor is testing", async (outcome) => {
      await draw(a);
      click("settings-providerwizard.test");
      await draw(null);
      await draw(b);
      click("settings-providerwizard.test");
      expect(pending).toHaveLength(2);
      await settle(pending[0]!, outcome);
      expect(button("settings-providerwizard.test").getAttribute("aria-busy")).toBe("true");
      expect(document.querySelector('[role="status"]')?.textContent).toBe(t("settings-providerwizard.testing"));
      await settle(pending[1]!, "http error");
      expect(text()).toContain("Retired request failed");
      click("settings-providerwizard.test");
      await settle(pending[2]!, "success", "b-model");
      expect(text()).not.toContain("Retired request failed");
      expect(document.querySelector('[role="status"]')?.textContent).toContain("123");
      expect(button("settings-providerwizard.test").disabled).toBe(false);
    });

    it.each(["endpoint", "key", "test model"] as const)("invalidates a test on %s edits and lets the current request complete", async (field) => {
      await draw(a);
      click("settings-providerwizard.test");
      if (field === "endpoint") type(input('input[inputmode="url"]'), "https://b.example.com");
      else if (field === "key") type(input('input[type="password"]'), "example-key-b");
      else type(input(`[aria-label="${t("settings-providerwizard.test_model")}"]`), "new-test-model");
      expect(button("settings-providerwizard.test").disabled).toBe(false);
      click("settings-providerwizard.test");
      await settle(pending[0]!, "network error");
      expect(button("settings-providerwizard.test").getAttribute("aria-busy")).toBe("true");
      expect(text()).not.toContain("Retired request failed");
      await settle(pending[1]!, "success");
      expect(document.querySelector('[role="status"]')?.textContent).toContain("123");
    });

    it("keeps discovery alive when only the test model changes, and keeps a current test alive when discovery fails", async () => {
      await draw(a);
      click("settings-providerwizard.discover");
      type(input(`[aria-label="${t("settings-providerwizard.test_model")}"]`), "explicit-model");
      click("settings-providerwizard.test");
      await settle(pending[0]!, "http error");
      expect(button("settings-providerwizard.test").getAttribute("aria-busy")).toBe("true");
      await settle(pending[1]!, "success");
      expect(document.querySelector('[role="status"]')?.textContent).toContain("123");
      click("settings-providerwizard.discover");
      await settle(pending[2]!, "success", "valid-model");
      click("settings-providerwizard.next");
      expect((await save()).body).toMatchObject({ model: "valid-model", models: [{ id: "valid-model" }] });
    });
  });

  describe("the Connect step's own check (#4881)", () => {
    it("tests and fetches whatever the name is; only Next waits for a valid one", async () => {
      await newGateway();
      for (const name of ["", "1 bad name"]) {
        type(nameInput(), name);
        expect(button("settings-providerwizard.test").disabled).toBe(false);
        expect(button("settings-providerwizard.discover").disabled).toBe(false);
      }
      click("settings-providerwizard.test");
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/test"]);
      click("settings-providerwizard.next");
      // said under the startup ID, which takes the focus (audit item 19)
      expect(document.getElementById(nameInput().getAttribute("aria-describedby")!)?.textContent).toBe(t("lib-launcher-presets.name_invalid"));
      expect(document.activeElement).toBe(nameInput());
      expect(urlInput().value).toBe("https://a.example.com");
      // a check started by hand is the check: nothing more is sent by itself
      await advance(AUTO * 3);
      expect(pending).toHaveLength(1);
    });

    it("fetches the models once the address and key stop changing, then tests the default model once", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      expect(text()).toContain(t("settings-providerwizard.check_hint"));
      type(urlInput(), "https://a.example.com");
      leave(urlInput());
      type(keyInput(), "example-key");
      expect(text()).toContain(t("settings-providerwizard.check_wait"));
      await advance(AUTO - 1);
      type(keyInput(), "example-key-a");
      await advance(AUTO - 1);
      expect(pending).toHaveLength(0);
      await advance(1);
      expect(pending).toHaveLength(1);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { base_url: "https://a.example.com", api_key: "example-key-a", auth: "bearer", api: "messages" } });
      expect(text()).toContain(t("settings-providerwizard.discovering"));
      expect(primary("settings-providerwizard.next")).toBe(true);
      await resolve(pending[0]!, { models: [{ id: "first-model" }, { id: "second-model" }] });
      expect(pending).toHaveLength(2);
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/test", body: { base_url: "https://a.example.com", api_key: "example-key-a", model: "first-model" } });
      expect(text()).toContain(t("settings-providerwizard.testing"));
      await resolve(pending[1]!, { ok: true, ms: 412, model: "first-model" });
      expect(text()).toContain(t("lib-providers.test_ok", { ms: 412 }));
      expect(text()).toContain(t("settings-providerwizard.discover_found", { count: 2 }));
      // the same connection is not checked again: naming it, waiting, or going to the models and back
      type(nameInput(), "my_gateway");
      await advance(AUTO * 3);
      click("settings-providerwizard.next");
      expect(document.querySelector('[data-model="first-model"] [role="checkbox"]')?.getAttribute("aria-checked")).toBe("true");
      click("settings-providerwizard.back");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(2);
      expect(text()).toContain(t("lib-providers.test_ok", { ms: 412 }));
    });

    it("tests the first model found when a long list leaves nothing checked", async () => {
      await newGateway();
      await advance(AUTO);
      await resolve(pending[0]!, { models: Array.from({ length: 12 }, (_, i) => ({ id: `listed-${i + 1}` })) });
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "listed-1" } });
    });

    it.each(["key", "address"] as const)("checks again once the %s changes", async (field) => {
      await newGateway();
      await advance(AUTO);
      await resolve(pending[0]!, { models: [{ id: "first-model" }] });
      await resolve(pending[1]!, { ok: true, ms: 412, model: "first-model" });
      if (field === "key") type(keyInput(), "example-key-b");
      else {
        type(urlInput(), "https://b.example.com");
        leave(urlInput());
      }
      expect(text()).not.toContain(t("lib-providers.test_ok", { ms: 412 }));
      await advance(AUTO);
      expect(pending).toHaveLength(3);
      expect(pending[2]).toMatchObject({ path: "/api/v1/launchers/discover", body: field === "key" ? { api_key: "example-key-b" } : { base_url: "https://b.example.com" } });
      await resolve(pending[2]!, { models: [{ id: "first-model" }] });
      expect(pending[3]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "first-model" } });
    });

    it("sends nothing on its own while a new gateway's address or key is incomplete", async () => {
      await newGateway("https://a.example.com", "short");
      await advance(AUTO * 3);
      type(keyInput(), "example-key-a");
      type(urlInput(), "a.example.com");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      expect(text()).toContain(t("settings-providerwizard.check_hint"));
    });

    it.each(["address", "key"] as const)("sends nothing for a saved provider until its %s changes", async (field) => {
      await draw(a);
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      expect(text()).not.toContain(t("settings-providerwizard.check_hint"));
      expect(primary("common.save")).toBe(true);
      expect(primary("settings-providerwizard.next")).toBe(false);
      if (field === "key") type(keyInput(), "example-key-b");
      else paste(urlInput(), "https://b.example.com");
      await advance(AUTO);
      expect(pending).toHaveLength(1);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { name: "provider-a", ...(field === "key" ? { api_key: "example-key-b" } : { base_url: "https://b.example.com" }) } });
      await resolve(pending[0]!, { models: [{ id: "new-model" }] });
      // models to choose from: Next is the step's one primary action, Save steps back
      expect(primary("settings-providerwizard.next")).toBe(true);
      expect(primary("common.save")).toBe(false);
    });

    it.each(["saved", "new"] as const)("never sends a key to an address still being typed (%s provider)", async (kind) => {
      if (kind === "saved") await draw(a);
      else {
        await draw("new");
        click("settings-providerwizard.custom");
        type(keyInput(), "example-key-a");
      }
      // typed a character at a time, paused partway: "https://b.example.co" may be someone else's host
      type(urlInput(), "https://b.example.co");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      type(urlInput(), "https://b.example.com");
      leave(urlInput());
      await advance(AUTO);
      expect(pending).toHaveLength(1);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { base_url: "https://b.example.com" } });
    });

    it("still tests a model it already knows when the gateway lists none, and does not test it again on Retry", async () => {
      await draw({ ...a, model: "known-model", models: [{ id: "known-model" }] });
      type(keyInput(), "example-key-b");
      await advance(AUTO);
      await resolve(pending[0]!, { models: [], error: "The gateway has no model list", code: "not_found" });
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/test", body: { name: "provider-a", api_key: "example-key-b", model: "known-model" } });
      await resolve(pending[1]!, { ok: true, ms: 412, model: "known-model" });
      // Retry is the list's: the test that passed is not paid for again
      click("settings-providerwizard.retry");
      await resolve(pending[2]!, { models: [], error: "The gateway has no model list", code: "not_found" });
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/discover", "/api/v1/launchers/test", "/api/v1/launchers/discover"]);
      expect(text()).toContain(t("lib-providers.test_ok", { ms: 412 }));
    });

    it.each([
      // a key may answer without being allowed to list models: the list's 401 / 403 says nothing about chatting
      ["a list refused for the key", { models: [], error: "The gateway refused this key", code: "auth" }],
      ["a busy gateway", { models: [], error: "Too many requests" }],
      ["an unreadable list", { models: [], error: "The model list could not be read" }],
      ["a list that failed after its first page", { models: [{ id: "first-model" }], error: "The next page could not be read" }],
    ] as const)("still tests the model after %s", async (_, answer) => {
      await draw({ ...a, model: "known-model", models: [{ id: "known-model" }] });
      type(keyInput(), "example-key-b");
      await advance(AUTO);
      await resolve(pending[0]!, answer);
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "known-model" } });
    });

    it("still tests the model when the hub itself could not fetch the list", async () => {
      await draw({ ...a, model: "known-model", models: [{ id: "known-model" }] });
      type(keyInput(), "example-key-b");
      await advance(AUTO);
      await settle(pending[0]!, "http error");
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "known-model" } });
    });

    it("does not send a second test when the list is retried while the check's test runs", async () => {
      await draw({ ...a, model: "known-model", models: [{ id: "known-model" }] });
      type(keyInput(), "example-key-b");
      await advance(AUTO);
      await resolve(pending[0]!, { models: [], error: "The gateway has no model list", code: "not_found" });
      expect(text()).toContain(t("settings-providerwizard.testing"));
      click("settings-providerwizard.retry");
      await resolve(pending[2]!, { models: [], error: "The gateway has no model list", code: "not_found" });
      await resolve(pending[1]!, { ok: true, ms: 412, model: "known-model" });
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/discover", "/api/v1/launchers/test", "/api/v1/launchers/discover"]);
      expect(text()).toContain(t("lib-providers.test_ok", { ms: 412 }));
    });

    it("counts a paste into part of the URL as typing", async () => {
      await draw(a);
      const url = urlInput();
      act(() => url.focus());
      type(url, "https://b.exa");
      paste(url, "mple", false);
      expect(url.value).toBe("https://b.example");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      paste(url, "https://b.example.com\n");
      await advance(AUTO);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { base_url: "https://b.example.com" } });
    });

    it("counts pasting the same URL over all of it, though nothing changes", async () => {
      await draw(a);
      const url = urlInput();
      act(() => url.focus());
      type(url, "https://b.example.com");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      paste(url, "https://b.example.com");
      await advance(AUTO);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { base_url: "https://b.example.com" } });
    });

    it("keeps a half-typed URL waiting when Next is refused for the name", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      type(nameInput(), "1 bad");
      type(keyInput(), "example-key-a");
      type(urlInput(), "https://api.exa");
      click("settings-providerwizard.next");
      // said under the startup ID, which takes the focus (audit item 19)
      expect(document.getElementById(nameInput().getAttribute("aria-describedby")!)?.textContent).toBe(t("lib-launcher-presets.name_invalid"));
      expect(document.activeElement).toBe(nameInput());
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
    });

    it("takes leaving the step as the URL being entered, even when the field never blurs", async () => {
      await draw("new");
      click("settings-providerwizard.custom");
      type(nameInput(), "my_gateway");
      type(keyInput(), "example-key-a");
      type(urlInput(), "https://a.example.com");
      expect(text()).toContain(t("settings-providerwizard.check_leave_url"));
      click("settings-providerwizard.next");
      click("settings-providerwizard.back");
      await advance(AUTO);
      expect(pending[0]).toMatchObject({ path: "/api/v1/launchers/discover", body: { base_url: "https://a.example.com" } });
    });

    it("keeps waiting while the window, not the field, loses focus, and says leaving the field starts the check", async () => {
      await draw(a);
      const url = urlInput();
      act(() => url.focus());
      type(url, "https://b.example.co");
      expect(text()).toContain(t("settings-providerwizard.check_leave_url"));
      // switching to another app blurs the field but leaves it the page's focused element
      act(() => { url.dispatchEvent(new FocusEvent("focusout", { bubbles: true })); });
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      // typing after a paste is typing again
      paste(url, "https://b.example.com");
      type(url, "https://b.example.com/x");
      await advance(AUTO * 3);
      expect(pending).toHaveLength(0);
      leave(url);
      await advance(AUTO);
      expect(pending).toHaveLength(1);
    });

    it("does not repeat a test pressed by hand while the check is fetching", async () => {
      await newGateway();
      await advance(AUTO);
      click("settings-providerwizard.test");
      await resolve(pending[0]!, { models: [{ id: "first-model" }] });
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/discover", "/api/v1/launchers/test"]);
    });

    it("retries a fetch pressed by hand as a fetch only", async () => {
      await newGateway();
      click("settings-providerwizard.discover");
      await resolve(pending[0]!, { models: [], error: "The gateway has no model list" });
      click("settings-providerwizard.retry");
      await resolve(pending[1]!, { models: [{ id: "first-model" }] });
      await advance(AUTO * 3);
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/discover", "/api/v1/launchers/discover"]);
    });

    it("says the hub's words with Retry, and tests nothing after a failed fetch with no model known", async () => {
      await newGateway();
      await advance(AUTO);
      await resolve(pending[0]!, { models: [], error: "The gateway has no model list" });
      expect(pending).toHaveLength(1);
      expect(text()).toContain(t("settings-providerwizard.discover_failed", { error: "The gateway has no model list" }));
      expect(primary("settings-providerwizard.next")).toBe(true);
      click("settings-providerwizard.retry");
      expect(pending[1]).toMatchObject({ path: "/api/v1/launchers/discover" });
      await resolve(pending[1]!, { models: [{ id: "first-model" }] });
      expect(pending[2]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "first-model" } });
      await resolve(pending[2]!, { ok: false, ms: 80, model: "first-model", error: "The gateway refused this key" });
      expect(text()).toContain("The gateway refused this key");
      click("settings-providerwizard.retry");
      expect(pending).toHaveLength(4);
      expect(pending[3]).toMatchObject({ path: "/api/v1/launchers/test", body: { model: "first-model" } });
      await resolve(pending[3]!, { ok: true, ms: 412, model: "first-model" });
      expect(text()).not.toContain("The gateway refused this key");
      expect(document.body.querySelectorAll("button").length).toBeGreaterThan(0);
      expect([...document.body.querySelectorAll("button")].some((el) => el.textContent === t("settings-providerwizard.retry"))).toBe(false);
    });

    it("only fetches when Fetch models is pressed by hand", async () => {
      await newGateway();
      click("settings-providerwizard.discover");
      await resolve(pending[0]!, { models: [{ id: "first-model" }] });
      await advance(AUTO * 3);
      expect(pending.map((r) => r.path)).toEqual(["/api/v1/launchers/discover"]);
    });
  });
});

// "Choose models" for a Claude Code gateway (#4975): the tiers summary fills itself in from the checked models and says
// so, Adjust edits it in place, a lighter model is offered when the Haiku tier lands on Opus, a saved provider changes
// only when a suggestion is applied, and a model typed by hand is looked up in the hub's catalog.
describe("tiers", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = tiersStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const OPUS = "claude-opus-5-5";

  const SONNET = "claude-sonnet-5-5";

  const HAIKU = "claude-haiku-5-5";

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  let calls: Call[];

  let catalog: Record<string, unknown>[] | null;

  // set: the catalog answers only when this is resolved
  let catalogGate: Promise<void> | null;

  let host: HTMLDivElement;

  let root: Root;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  function button(label: string) {
    const found = [...document.body.querySelectorAll("button")].find((el) => el.textContent?.trim().startsWith(label));
    expect(found, label).toBeDefined();
    return found!;
  }

  const click = (label: string) => act(() => button(label).click());

  const hasButton = (label: string) => [...document.body.querySelectorAll("button")].some((el) => el.textContent?.trim() === label);

  /** A step in the wizard's step list (its number, then its title). */
  const toStep = (title: string) => act(() => [...document.body.querySelectorAll("ol button")].find((el) => el.textContent?.includes(title))!.dispatchEvent(new MouseEvent("click", { bubbles: true })));

  function input(selector: string) {
    const found = document.body.querySelector<HTMLInputElement>(selector);
    expect(found, selector).not.toBeNull();
    return found!;
  }

  function type(el: HTMLInputElement, value: string) {
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const tierSelect = (label: string) => input(`select[aria-label="${label}"]`) as unknown as HTMLSelectElement;

  function choose(label: string, value: string) {
    const el = tierSelect(label);
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("change", { bubbles: true }));
    });
  }

  const summary = () => document.body.querySelector("section dl")?.textContent ?? "";

  const posted = () => calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"))?.body;

  const put = () => calls.find((c) => c.method === "PUT")?.body;

  async function draw(existing: ProviderView | "new") {
    act(() => root.render(<ProviderWizard existing={existing} onClose={() => {}} onSaved={() => {}} />));
    await flush();
  }

  /** A new custom gateway whose model list is Opus, Sonnet and Haiku, checked by itself, on "Choose models". */
  async function newGateway() {
    await draw("new");
    click(t("settings-providerwizard.custom"));
    type(input('input[placeholder*="my_gateway"]'), "gw");
    type(input('input[inputmode="url"]'), "https://gw.example.com");
    act(() => { input('input[inputmode="url"]').focus(); input('input[inputmode="url"]').blur(); });
    type(input('input[type="password"]'), "sk-example-key");
    await act(async () => { await vi.advanceTimersByTimeAsync(700); });
    await flush();
    click(t("settings-providerwizard.next"));
    await flush();
  }

  async function save() {
    click(t("common.save"));
    await flush();
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    catalog = [];
    catalogGate = null;
    Object.assign(getState(), { features: ["builtin_presets"] });
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: [{ id: OPUS }, { id: SONNET }, { id: HAIKU }] }));
      if (call.path.endsWith("/launchers/test")) return Promise.resolve(json({ ok: true, ms: 120, model: OPUS }));
      if (call.path.endsWith("/launchers/catalog")) return (catalogGate ?? Promise.resolve()).then(() => (catalog ? json({ models: catalog }) : json({ error: "not found" }, 404)));
      if (call.path.endsWith("/launchers") && call.method === "POST") return Promise.resolve(json({ launcher: { name: "gw" } }));
      return Promise.resolve(json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("Claude Code tiers on Choose models", () => {
    it("fills the tiers in from the checked models, marks them Auto, and saves them", async () => {
      await newGateway();
      expect(text()).toContain(t("settings-providerwizard.tiers_title"));
      expect(summary()).toContain(SONNET);
      expect(summary()).toContain(HAIKU);
      expect(summary()).toContain(t("settings-providerwizard.tier_auto"));
      expect(text()).toContain(t("settings-providerwizard.tiers_auto_note"));
      // the Opus tier is the default model already: left empty, said so
      expect(summary()).toContain(t("settings-providerwizard.tier_is_default"));
      expect(hasButton(t("settings-providerwizard.tiers_apply"))).toBe(false);
      // the default model is offered as "the session's model", not again by name (empty already runs it)
      click(t("settings-providerwizard.tiers_adjust"));
      expect([...tierSelect("Opus").querySelectorAll("option")].map((o) => o.value)).toEqual(["", SONNET, HAIKU]);
      await save();
      expect(posted()).toMatchObject({ model: OPUS, sonnet_model: SONNET, small_model: HAIKU });
      expect(posted()).not.toHaveProperty("opus_model");
    });

    it("keeps what the user picks in Adjust, and offers the lighter model when Haiku lands on Opus", async () => {
      await newGateway();
      click(t("settings-providerwizard.tiers_adjust"));
      expect(button(t("settings-providerwizard.tiers_close")).getAttribute("aria-expanded")).toBe("true");
      choose(t("settings-providerwizard.tier_light"), "");
      choose("Sonnet", HAIKU);
      // a change of default afterwards leaves both as picked
      const sonnetRow = document.body.querySelector(`[data-model="${SONNET}"]`)!;
      act(() => [...sonnetRow.querySelectorAll("button")].find((b) => b.textContent === t("settings-providerwizard.set_default"))!.click());
      await flush();
      expect(tierSelect("Sonnet").value).toBe(HAIKU);
      expect(tierSelect(t("settings-providerwizard.tier_light")).value).toBe("");
      // the Opus tier, still automatic, followed the new default
      expect(tierSelect("Opus").value).toBe(OPUS);
      click(t("settings-providerwizard.set_default"));
      await flush();
      // back on Opus as the default: Haiku / small model now runs on it while Haiku is checked
      const hint = text();
      expect(hint).toContain(t("settings-providerwizard.tiers_same_as_opus", { model: OPUS, list: t("settings-providerwizard.tier_pair", { tier: t("settings-providerwizard.tier_light"), model: HAIKU }) }));
      click(t("settings-providerwizard.tiers_apply"));
      expect(tierSelect(t("settings-providerwizard.tier_light")).value).toBe(HAIKU);
      expect(hasButton(t("settings-providerwizard.tiers_apply"))).toBe(false);
      await save();
      expect(posted()).toMatchObject({ model: OPUS, sonnet_model: HAIKU, small_model: HAIKU });
    });

    it("looks a model typed by hand up in the hub's catalog, and a tier fills itself in from it", async () => {
      catalog = [{ id: "claude-fable-5-1", name: "Fable 5.1", context_window: 1000000, efforts: ["low", "medium", "high"], default_effort: "medium" }];
      await newGateway();
      type(input(`[aria-label="${t("settings-providerwizard.add_model_id")}"]`), "claude-fable-5-1");
      click(t("settings-providerwizard.add"));
      await flush();
      expect(calls.find((c) => c.path.endsWith("/launchers/catalog"))?.body).toEqual({ ids: ["claude-fable-5-1"] });
      expect(input(`input[aria-label="${t("settings-providerwizard.context_window", { id: "claude-fable-5-1" })}"]`).value).toBe("1000000");
      expect(text()).toContain("Fable 5.1");
      await save();
      const fable = (posted()!.models as Record<string, unknown>[]).find((m) => m.id === "claude-fable-5-1");
      expect(fable).toMatchObject({ context_window: 1000000, efforts: ["low", "medium", "high"], default_effort: "medium" });
      expect(posted()).toMatchObject({ fable_model: "claude-fable-5-1" });
    });

    it("drops a catalog answer that comes after the wizard was opened again", async () => {
      let open!: () => void;
      catalogGate = new Promise<void>((resolve) => { open = resolve; });
      catalog = [{ id: "claude-fable-5-1", name: "Fable 5.1", context_window: 1000000 }];
      await newGateway();
      type(input(`[aria-label="${t("settings-providerwizard.add_model_id")}"]`), "claude-fable-5-1");
      click(t("settings-providerwizard.add"));
      await flush();
      // reopened for a saved provider with the same model before the answer
      await draw({ name: "gw", source: "persona", base_url: "https://gw.example.com", has_key: true, model: "claude-fable-5-1", models: [{ id: "claude-fable-5-1" }] } as ProviderView);
      toStep(t("settings-providerwizard.step_models"));
      await act(async () => open());
      await flush();
      expect(input(`input[aria-label="${t("settings-providerwizard.context_window", { id: "claude-fable-5-1" })}"]`).value).toBe("");
    });

    it("keeps a typed model as it is on a hub without the catalog", async () => {
      catalog = null;
      await newGateway();
      type(input(`[aria-label="${t("settings-providerwizard.add_model_id")}"]`), "my-model");
      click(t("settings-providerwizard.add"));
      await flush();
      expect(input(`input[aria-label="${t("settings-providerwizard.context_window", { id: "my-model" })}"]`).value).toBe("");
      expect(text()).not.toContain("not found");
    });

    it("changes a saved provider's tiers only when its suggestion is applied", async () => {
      const view: ProviderView = { name: "gw", source: "persona", base_url: "https://gw.example.com", has_key: true, auth: "bearer", model: OPUS, models: [{ id: OPUS }, { id: SONNET }, { id: HAIKU }] } as ProviderView;
      await draw({ ...view });
      toStep(t("settings-providerwizard.step_models"));
      await flush();
      expect(summary()).not.toContain(t("settings-providerwizard.tier_auto"));
      expect(hasButton(t("settings-providerwizard.tiers_apply"))).toBe(true);
      await save();
      for (const k of ["opus_model", "sonnet_model", "haiku_model", "small_model"]) expect(put()?.[k] ?? "").toBe("");

      calls = [];
      await draw({ ...view });
      toStep(t("settings-providerwizard.step_models"));
      await flush();
      click(t("settings-providerwizard.tiers_apply"));
      expect(summary()).toContain(SONNET);
      await save();
      expect(put()).toMatchObject({ sonnet_model: SONNET, small_model: HAIKU });
    });

    it("is not shown for other kinds of provider", async () => {
      await draw({ name: "cx", source: "persona", agent: "codex", base_url: "https://gw.example.com", has_key: true, model: "gpt-5.4", models: [{ id: "gpt-5.4" }] } as ProviderView);
      toStep(t("settings-providerwizard.step_models"));
      await flush();
      expect(text()).not.toContain(t("settings-providerwizard.tiers_title"));
    });

    it("draws step circles in neutral high-contrast ink and inset, never brand orange", async () => {
      await draw({ name: "gw", source: "persona", base_url: "https://gw.example.com", has_key: true, model: OPUS, models: [{ id: OPUS }] } as ProviderView);
      toStep(t("settings-providerwizard.step_models"));
      await flush();
      const badges = [...document.body.querySelectorAll<HTMLElement>('[role="dialog"] ol li button > span:first-child')];
      expect(badges).toHaveLength(2);
      expect(badges[0]!.className).toContain("bg-inset");
      expect(badges[0]!.className).toContain("text-ink");
      expect(badges[0]!.className).toContain("shadow-hairline");
      expect(badges[0]!.className).not.toContain("bg-accent-tint");
      expect(badges[0]!.className).not.toContain("text-accent");
      expect(badges[1]!.className).toContain("bg-ink");
      expect(badges[1]!.className).toContain("text-page");
      expect(badges[1]!.className).not.toContain("bg-accent");
    });
  });
});
