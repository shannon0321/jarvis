// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import type { ModelBinding, ModelProvider, ModelPurpose } from "../../lib/model-config";
import { getState, reset } from "../../lib/store";
import { ModelConfiguration, useModelConfiguration } from "./ModelConfiguration";
import { BYPASS_WARNING, modeTitle } from "../../lib/session-actions";
import { isolateBlock } from "../../test-support/shared-suite";
import { pressEscape, pressOutside } from "../../test-support/stray-close";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
vi.mock("../../ui/atoms", async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Settings › Models › Advanced: each use's state, and its editor behind a press.
describe("basics", () => {
  isolateBlock({ language: true });

  const agents: ModelPurpose = {
    id: "agent.new", category_id: "agent.new", name: "Agents", group: "Agents", kind: "launcher", launch: "engine", revision: 99,
    override: { provider: "launcher.default", model: "default-model", effort: "medium" },
    effective: { provider: "launcher.default", model: "default-model", effort: "medium" },
    fields: ["provider", "model", "effort"],
  };

  const providers: ModelProvider[] = [
    { id: "launcher.default", name: "Default launcher", kind: "launcher" },
    { id: "launcher.custom", name: "Custom launcher", kind: "launcher" },
    { id: "launcher.messages", name: "Messages provider", kind: "api", api: "messages", model: "api-default" },
    { id: "launcher.codex", name: "Codex", kind: "launcher", source: "zshrc", agent: "codex" },
    { id: "launcher.codex-responses", name: "Codex Responses", kind: "launcher", source: "persona", agent: "codex", api: "responses", has_key: true },
    { id: "launcher.codex-messages", name: "Codex Messages", kind: "launcher", source: "persona", agent: "codex", api: "messages", has_key: true },
    { id: "launcher.codex-managed-unkeyed", name: "Codex Managed Unkeyed", kind: "launcher", source: "persona", agent: "codex" },
    { id: "launcher.agy", name: "Antigravity", kind: "launcher", agent: "agy" },
    { id: "launcher.responses", name: "Responses provider", kind: "api", api: "responses" },
  ];

  const main: ModelPurpose = { ...agents, id: "assistant", category_id: "assistant", name: "主对话", launch: "headless", provider_ids: providers.map((p) => p.id) };

  const lark: ModelPurpose = {
    id: "lark.agent", name: "Lark /agent", group: "Agents", kind: "launcher", launch: "headless", parent: "agent.new", category_id: "agent.new",
    override: {}, effective: agents.effective, revision: 7, inherited_from: "agent.new", fields: ["provider", "model", "effort"],
  };

  const kb: ModelPurpose = {
    id: "kb", category_id: "kb", name: "后台处理", group: "默认模型", kind: "api", revision: 1,
    description: "仅用于按需草拟收件箱回复、主对话切换交接与扩展模型调用；平时后台不自动调用。",
    override: {}, effective: { provider: "launcher.messages", model: "api-default" },
    fields: ["provider", "model", "effort"], provider_ids: ["launcher.messages"],
  };

  /** An extension's own use: an API use under the knowledge base category, with a record of its own. */
  const extension = (override: ModelBinding = {}, revision = 7): ModelPurpose => ({
    id: "extension.example", name: "Example extension", group: "扩展", kind: "api", parent: "kb", category_id: "kb", revision,
    override, effective: { provider: "launcher.messages", model: "api-default", ...override },
    inherited_from: Object.keys(override).length ? undefined : "kb",
    fields: ["provider", "model", "effort"], provider_ids: ["launcher.messages", "launcher.responses"],
  });

  let current: ModelPurpose;

  let writes: { path: string; body: Record<string, unknown> }[];

  let listFails: boolean;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status });

  const hub = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = String(input).split("?")[0];
    if (init?.method === "PATCH") {
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      writes.push({ path, body });
      expect(body.revision).toBe(current.revision);
      const override: ModelBinding = {};
      for (const field of ["provider", "model", "effort"] as const) {
        if (typeof body[field] === "string") override[field] = body[field];
      }
      current = { ...extension(override, current.revision + 1), provider_ids: current.provider_ids };
      return json({ purpose: current, providers });
    }
    if (path.endsWith("/model-config")) return json({ purposes: [main, agents, kb, lark, current], providers });
    if (path.endsWith(`/purposes/${current.id}`)) return json({ purpose: current, providers });
    if (path.endsWith("/models")) return listFails ? json({ error: "unavailable" }, 404) : json({
      agent: "claude", models: [{ id: "default-model", name: "Default model", default: true, efforts: ["low", "medium", "high"] }],
    });
    throw new Error(`Unexpected request: ${path}`);
  };

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');

  const button = (label: string, scope: ParentNode = document) => [...scope.querySelectorAll("button")].find((b) => b.textContent === label)!;

  const purposeRow = (id: string) => host.querySelector<HTMLElement>(`[data-model-purpose="${id}"]`)!;

  const row = () => purposeRow(current.id).querySelector("button")!;

  async function choose(id: string) {
    await act(async () => {
      const select = dialog()!.querySelector("select")!;
      select.value = id;
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
  }

  async function open() {
    await act(async () => row().click());
    await flush();
  }

  async function render(opened: string | null = null) {
    function Harness() {
      const [open, onOpen] = useState<string | null>(opened);
      const config = useModelConfiguration("assistant");
      return <ModelConfiguration manager="assistant" config={config} open={open} onOpen={onOpen} />;
    }
    await act(async () => root.render(<Harness />));
    await flush();
  }

  beforeEach(async () => {
    await initI18n("zh-Hans");
    reset();
    Object.assign(getState(), { features: [], machines: [] });
    current = extension();
    writes = [];
    listFails = false;
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    reset();
    await initI18n("zh-Hans");
  });

  describe("the model uses", () => {
    it("shows four execution groups, backend chips and inheritance without nested controls", async () => {
      await render();
      const headings = [...host.querySelectorAll("section h2")].map((h) => h.textContent);
      expect(headings).toEqual(["Persona 对话 · 后台进程", "Agents · 交互式", "后台处理 · 直接 API", "扩展"]);
      expect(purposeRow("lark.agent").textContent).toContain("后台进程 · claude -p");
      expect(purposeRow("lark.agent").querySelector(".rounded-full")?.classList.contains("whitespace-normal")).toBe(true);
      expect(purposeRow("lark.agent").textContent).toContain("继承自 Agents 的模型 · 以后台进程运行");
      expect(purposeRow("assistant").closest("section")!.querySelector('[data-model-purpose="lark.agent"]')).not.toBeNull();
      expect(purposeRow("agent.new").textContent).toContain("新建 Agent");
      expect(purposeRow("kb").textContent).toContain("直接 API · Messages");
      expect(purposeRow("kb").querySelector('[data-testid="purpose-description"]')?.textContent).toBe(kb.description);
      expect(host.querySelector("button button")).toBeNull();
    });

    it("closes on a press outside while nothing was changed, and keeps a choice made in it", async () => {
      const open_ = () => document.querySelector('[role="dialog"][aria-modal="true"]') !== null;
      await render();
      await open();
      pressOutside();
      await flush();
      expect(open_()).toBe(false);
      await open();
      await choose("launcher.responses");
      pressOutside();
      pressEscape();
      await flush();
      expect(open_()).toBe(true);
      expect(dialog()!.querySelector("select")!.value).toBe("launcher.responses");
      expect(writes).toEqual([]);
    });

    it("opens the editor of any use, from its row and by a link", async () => {
      await render();
      expect([...host.querySelectorAll<HTMLElement>("[data-model-purpose]")].map((r) => r.dataset.modelPurpose)).toEqual(["assistant", "lark.agent", "agent.new", "kb", "extension.example"]);
      await open();
      expect(dialog()).not.toBeNull();
      act(() => root.unmount());
      root = createRoot(host);
      await render("extension.example");
      expect(dialog()?.textContent).toContain("Example extension");
    });

    it("shows each use's last 7 days, broken down by actual use with its failures", async () => {
      await render();
      const row = purposeRow("kb");
      expect(row.querySelector('[data-testid="purpose-usage"]')).toBeNull();
      kb.usage = { calls: 10, failures: 1, input_tokens: 9000, output_tokens: 3000, cache_read_input_tokens: 500, cache_creation_input_tokens: 0 };
      kb.usage_breakdown = [
        { id: "conversation.handoff", name: "主对话切换交接", calls: 7, failures: 0, input_tokens: 6000, output_tokens: 2000 },
        { id: "inbox.draft", name: "草拟回复", calls: 3, failures: 1, input_tokens: 3000, output_tokens: 1000 },
      ];
      try {
        await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("settings-modelconfiguration.refresh")}"]`)!.click());
        await flush();
        const usage = purposeRow("kb").querySelector('[data-testid="purpose-usage"]')!;
        expect(usage.textContent).toContain("10");
        expect(usage.getAttribute("title")).toContain("500");
        const inline = purposeRow("kb").querySelector('[data-testid="purpose-usage-breakdown"]')!;
        expect(inline.textContent).toContain("主对话切换交接");
        expect(inline.textContent).toContain("7 次");
        expect(inline.textContent).toContain("草拟回复");
        expect(inline.textContent).toContain("失败 1");
        expect(inline.textContent).not.toContain("失败 0");
      } finally {
        delete kb.usage;
        delete kb.usage_breakdown;
      }
    });
  });

  describe("an extension's own use, edited here", () => {
    it("opens its editor from its row and saves its own record", async () => {
      await render();
      await open();
      expect(dialog()!.textContent).toContain(t("settings-modelconfiguration.inherited_from", { name: "后台处理" }));
      await choose("launcher.responses");
      await act(async () => button(t("common.save"), dialog()!).click());
      await flush();
      expect(writes).toEqual([{ path: "/api/v1/model-config/purposes/extension.example", body: { revision: 7, provider: "launcher.responses", model: null, effort: null } }]);
      expect(purposeRow(current.id).textContent).toContain("直接 API · Responses");
    });

    it("keeps a saved level that the model does not list, and says so", async () => {
      current = { ...extension({ provider: "launcher.codex", effort: "ultra" }), provider_ids: ["launcher.codex"] };
      await render();
      await open();
      const effort = () => dialog()!.querySelector<HTMLInputElement>("input[list=model-efforts]")!;
      const mark = () => effort().closest("label")!.querySelector("[role=status]")?.textContent;
      expect(effort().value).toBe("ultra");
      expect([...dialog()!.querySelectorAll<HTMLOptionElement>("#model-efforts option")].map((o) => o.value)).not.toContain("ultra");
      expect(mark()).toBe(t("lib-launcher-models.effort_not_offered", { effort: "ultra" }));
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(effort(), "low");
        effort().dispatchEvent(new Event("input", { bubbles: true }));
      });
      expect(mark()).toBeUndefined();
      expect(writes).toEqual([]);
    });

    it("names a provider it can't pick by the provider's name (a launcher's display name, #5029), or its ID once gone", async () => {
      const picked = () => dialog()!.querySelector("select")!.selectedOptions[0].textContent;
      current = extension({ provider: "launcher.custom" });
      await render();
      await open();
      expect(picked()).toBe(t("settings-modelconfiguration.provider_unavailable", { id: "Custom launcher" }));
      await act(async () => button(t("common.cancel"), dialog()!).click());
      current = extension({ provider: "launcher.gone" });
      await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("settings-modelconfiguration.refresh")}"]`)!.click());
      await flush();
      await open();
      expect(picked()).toBe(t("settings-modelconfiguration.provider_unavailable", { id: "launcher.gone" }));
    });
  });

  describe("API-kind purpose CLI backend badges (#12027)", () => {
    beforeEach(() => {
      current = {
        ...extension(),
        provider_ids: ["launcher.messages", "launcher.default", "launcher.codex", "launcher.codex-responses", "launcher.codex-messages", "launcher.codex-managed-unkeyed", "launcher.agy"],
      };
    });

    it("previews and renders codex exec, agy -p, and claude -p for launcher-backed API purposes", async () => {
      await render();
      await open();
      await choose("launcher.default");
      expect(dialog()!.querySelector("[data-execution-preview]")?.textContent).toBe("直接 API · claude -p");
      await choose("launcher.codex");
      expect(dialog()!.querySelector("[data-execution-preview]")?.textContent).toBe("直接 API · codex exec");
      await act(async () => button(t("common.save"), dialog()!).click());
      await flush();
      expect(row().textContent).toContain("直接 API · codex exec");

      await open();
      await choose("launcher.agy");
      expect(dialog()!.querySelector("[data-execution-preview]")?.textContent).toBe("直接 API · agy -p");
      await act(async () => button(t("common.save"), dialog()!).click());
      await flush();
      expect(row().textContent).toContain("直接 API · agy -p");
    });

    it("offers minimal and ultra efforts only for Codex launchers on API-kind purposes", async () => {
      listFails = true;
      await render();
      await open();
      const effortValues = () => [...dialog()!.querySelectorAll<HTMLOptionElement>("#model-efforts option")].map((o) => o.value);

      await choose("launcher.codex");
      expect(effortValues()).toContain("minimal");
      expect(effortValues()).toContain("ultra");

      await choose("launcher.codex-responses");
      expect(effortValues()).toContain("minimal");
      expect(effortValues()).toContain("ultra");

      await choose("launcher.codex-messages");
      expect(effortValues()).not.toContain("minimal");
      expect(effortValues()).not.toContain("ultra");

      await choose("launcher.codex-managed-unkeyed");
      expect(dialog()!.querySelector("[data-execution-preview]")?.textContent).toBe("直接 API · Messages");
      expect(effortValues()).not.toContain("minimal");
      expect(effortValues()).not.toContain("ultra");

      await choose("launcher.default");
      expect(effortValues()).not.toContain("minimal");
      expect(effortValues()).not.toContain("ultra");

      await choose("launcher.agy");
      expect(effortValues()).not.toContain("minimal");
      expect(effortValues()).not.toContain("ultra");
    });
  });
});

// The permission mode of the uses whose editor Settings keeps: the main chat's own use (opened by its link, the recovery
// card's way out) and, without one, an extension's own direct API use.
describe("permission mode", () => {
  isolateBlock({ language: true });

  const PROVIDERS: ModelProvider[] = [
    { id: "launcher.claude", name: "Claude Code", kind: "launcher", agent: "claude" },
    { id: "launcher.codex", name: "Codex", kind: "launcher", agent: "codex" },
    { id: "launcher.agy", name: "Antigravity", kind: "launcher", agent: "agy" },
    { id: "launcher.solo", name: "One mode", kind: "launcher", agent: "solo", permission_modes: ["default"] },
    { id: "launcher.grok", name: "Grok", kind: "launcher", agent: "acme", permission_modes: ["default", "bypassPermissions"] },
    { id: "launcher.messages", name: "Direct API", kind: "api", api: "messages", model: "api-model", has_key: true },
  ];

  let chat: ModelPurpose;

  let own: ModelPurpose;

  let extension: ModelPurpose;

  let writes: { path: string; body: Record<string, unknown> }[] = [];

  let host: HTMLDivElement;

  let root: Root;

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  function makeChat(binding: ModelBinding = { provider: "launcher.claude", permission_mode: "acceptEdits" }): ModelPurpose {
    return {
      id: "assistant", name: "Main chat", group: "Default models", kind: "launcher", launch: "headless", category_id: "assistant",
      override: binding, effective: { provider: "launcher.claude", ...binding }, revision: 3,
      fields: ["provider", "model", "effort", "permission_mode"],
      provider_ids: ["launcher.claude", "launcher.codex", "launcher.agy", "launcher.solo", "launcher.grok"],
    };
  }

  function makeOwn(override: ModelBinding = {}, revision = 5): ModelPurpose {
    const effective = override.provider && override.provider !== chat.effective.provider
      ? override
      : { ...chat.effective, ...override };
    return {
      id: "assistant.main", name: "Main chat's own", group: "Main chat", kind: "launcher", launch: "headless",
      parent: "assistant", category_id: "assistant",
      override, effective, revision, inherited_from: override.provider ? "" : "Main chat",
      fields: ["provider", "model", "effort", "permission_mode"],
      provider_ids: ["launcher.claude", "launcher.codex", "launcher.agy", "launcher.solo", "launcher.grok"],
    };
  }

  function makeExtension(): ModelPurpose {
    return {
      id: "extension.sorting", name: "Sorting", group: "Extensions", kind: "api", parent: "kb", category_id: "kb",
      override: { provider: "launcher.messages", model: "api-model" },
      effective: { provider: "launcher.messages", model: "api-model" },
      revision: 2, fields: ["provider", "model", "effort"], provider_ids: ["launcher.messages"],
    };
  }

  async function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = String(input).split("?")[0];
    if (path === "/api/v1/model-config") return json({ purposes: [chat, own, extension], providers: PROVIDERS });
    if (path.endsWith("/models")) {
      const providerId = decodeURIComponent(path.split("/").slice(-2)[0] ?? "");
      const provider = PROVIDERS.find((p) => p.id === providerId);
      return json({ agent: provider?.agent ?? "claude", models: [{ id: "default", name: "Default", default: true }] });
    }
    const purpose = [chat, own, extension].find((p) => path === `/api/v1/model-config/purposes/${p.id}`);
    if (purpose && init?.method === "PATCH") {
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      writes.push({ path, body });
      const next: ModelBinding = { ...purpose.override };
      for (const k of ["provider", "model", "effort", "permission_mode"] as const) {
        if (k in body) {
          if (body[k] == null) delete next[k];
          else next[k] = String(body[k]);
        }
      }
      if (purpose.id === "assistant.main") own = makeOwn(next, purpose.revision + 1);
      return json({ purpose: own, providers: PROVIDERS });
    }
    if (purpose) return json({ purpose, providers: PROVIDERS });
    if (path.startsWith("/api/v1/model-config/purposes/")) return json({ error: "not found" }, 404);
    return json({ error: `unexpected ${path}` }, 500);
  }

  const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;

  const button = (label: string, scope: ParentNode = document) => [...scope.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === label)!;

  const permSelect = () => dialog().querySelector<HTMLSelectElement>("[data-permission-mode-select]");

  const providerSelect = () => dialog().querySelector<HTMLSelectElement>("select")!;

  async function render(opened: string | null = null) {
    function Harness() {
      const [open, onOpen] = useState<string | null>(opened);
      const config = useModelConfiguration("assistant");
      return <ModelConfiguration manager="assistant" config={config} open={open} onOpen={onOpen} />;
    }
    await act(async () => root.render(<Harness />));
    await flush();
  }

  /** The main chat's own use by its link (the recovery card's "Change launcher"), another from its row. */
  async function openPurpose(id: string) {
    if (id === "assistant.main") return render(id);
    await act(async () => host.querySelector<HTMLButtonElement>(`[data-model-purpose="${id}"] button`)!.click());
    await flush();
  }

  async function selectValue(el: HTMLSelectElement, value: string) {
    await act(async () => {
      el.value = value;
      el.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
  }

  beforeEach(async () => {
    await initI18n("en");
    reset();
    Object.assign(getState(), { features: [], machines: [], sessions: {}, assistant: undefined });
    chat = makeChat();
    own = makeOwn();
    extension = makeExtension();
    writes = [];
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    reset();
    await initI18n("zh-Hans");
  });

  describe("ModelConfiguration unified permission mode", () => {
    it("shows permission mode for launcher purposes, inherits parent mode, warns on bypass, saves and resets", async () => {
      await openPurpose("assistant.main");
      const select = permSelect()!;
      expect(select).not.toBeNull();
      // Default option shows inherited mode from Main chat
      expect(select.options[0].textContent).toContain(modeTitle("acceptEdits"));
      expect([...select.options].map((o) => o.value)).toEqual(["", "default", "acceptEdits", "plan", "auto", "bypassPermissions"]);

      await selectValue(select, "bypassPermissions");
      expect(dialog().textContent).toContain(BYPASS_WARNING);
      await act(async () => button(t("common.save"), dialog()).click());
      await flush();
      expect(writes[0]).toEqual({
        path: "/api/v1/model-config/purposes/assistant.main",
        body: { revision: 5, provider: null, model: null, effort: null, permission_mode: "bypassPermissions" },
      });

      // Resetting clears permission_mode back to null
      await openPurpose("assistant.main");
      await act(async () => button(t("settings-modelconfiguration.follow_category", { name: "Main chat" }), dialog()).click());
      await flush();
      expect(writes[1].body).toEqual({ revision: 6, provider: null, model: null, effort: null, permission_mode: null });
    });

    it("filters permission modes by provider capability and hides selector on a one-mode launcher and direct API purposes", async () => {
      await render();
      // Direct API purpose never renders permission mode selector
      await openPurpose("extension.sorting");
      expect(permSelect()).toBeNull();
      await act(async () => button(t("common.cancel"), dialog()).click());
      await flush();

      // Launcher purpose: a one-mode launcher hides permission mode; Grok lists only its supported modes; Codex/AGY show all 5
      await openPurpose("assistant.main");
      await selectValue(providerSelect(), "launcher.solo");
      expect(permSelect()).toBeNull();

      await selectValue(providerSelect(), "launcher.grok");
      expect([...permSelect()!.options].map((o) => o.value)).toEqual(["", "default", "bypassPermissions"]);

      await selectValue(providerSelect(), "launcher.agy");
      expect([...permSelect()!.options].map((o) => o.value)).toEqual(["", "default", "acceptEdits", "plan", "auto", "bypassPermissions"]);

      await selectValue(providerSelect(), "launcher.codex");
      expect([...permSelect()!.options].map((o) => o.value)).toEqual(["", "default", "acceptEdits", "plan", "auto", "bypassPermissions"]);
    });
  });
});
