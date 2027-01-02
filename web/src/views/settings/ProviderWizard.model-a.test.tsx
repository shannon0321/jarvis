// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { FALLBACK_DESCRIPTORS, FALLBACK_PROTOCOLS, type EndpointSpec, type HarnessDescriptor } from "../../lib/harness-descriptors";
import type { ProviderView } from "../../lib/providers";
import { getState } from "../../lib/store";
import { chooseOption, selectOptions } from "../../test-support/select";
import { Toasts } from "../../ui/atoms";
import { ProviderEndpointDialog } from "./ProviderEndpointDialog";
import { ProviderWizard } from "./ProviderWizard";
import { isolateBlock } from "../../test-support/shared-suite";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
const flush = async () => { await act(async () => { await Promise.resolve(); }); };

function typeInto(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const set = Object.getOwnPropertyDescriptor(proto, "value")!.set!;
  act(() => {
    set.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

function clickButton(label: string) {
  const btn = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.textContent?.includes(label));
  expect(btn, `button ${label}`).toBeDefined();
  act(() => btn!.click());
}

beforeEach(() => {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("Model A registry-driven wizard and reusable ProviderEndpoints", () => {
  isolateBlock();

  const customBrandDescriptor: HarnessDescriptor = {
    id: "opencode",
    display_name: "OpenCode CLI",
    kind: "cli",
    supported_protocols: ["openai_chat", "openai_responses"],
    default_protocol: "openai_chat",
    auth_schemes: ["bearer"],
    default_auth: "bearer",
    effort_levels: ["minimal", "medium", "ultra"],
    supports_custom_endpoint: true,
    requires_base_url: true,
    supports_custom_headers: false,
    supports_proxy: true,
    supports_catalog_only: false,
    supports_own_service: false,
    supports_model_probe: true,
    supports_cli_args: true,
    default_own_service: "use",
    option_fields: [
      { key: "strict_tools", type: "bool", section: "advanced", default: false, description: "Require strict JSON tool schemas." },
      { key: "routing_tier", type: "enum", enum: ["fast", "balanced"], section: "advanced", default: "fast", description: "Gateway routing profile." },
    ],
  };

  const sharedEndpoint: EndpointSpec = {
    id: "ep_team_gw",
    display_name: "Team Gateway",
    base_url: "https://gw.example.com/v1",
    protocol: "openai_responses",
    protocol_routes: {
      anthropic_messages: "https://gw.example.com",
      openai_chat: "https://gw.example.com/v1",
    },
    has_key: true,
    has_headers: true,
    header_names: ["X-Team"],
    models: [
      { id: "model-alpha", name: "Model Alpha", context_window: 131072 },
      { id: "model-beta", name: "Model Beta", context_window: 200000 },
    ],
    bindings: ["codex-team"],
  };

  it("renders a newly registered 4th CLI brand dynamically from /launchers/descriptors including efforts, options, and unsupported-header guard", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (path.endsWith("/launchers/descriptors")) return Promise.resolve(json({ descriptors: [customBrandDescriptor], protocols: [] }));
      if (path.endsWith("/provider-endpoints")) return Promise.resolve(json({ endpoints: [] }));
      if (path.endsWith("/launchers") && method === "POST") return Promise.resolve(json({ launcher: { name: "opencode-gw", display_name: "OpenCode GW" } }));
      return Promise.resolve(json({}));
    }));

    act(() => root.render(<><ProviderWizard existing="new" onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
    await flush();
    await flush();

    // Open custom gateway flow
    clickButton(t("settings-providerwizard.custom"));
    await flush();

    // Dynamic 4th brand is automatically selected & displays both protocols
    expect(document.body.textContent).toContain("OpenCode CLI");
    expect(document.body.textContent).toContain(t("settings-providerwizard.protocol_chat"));
    expect(document.body.textContent).toContain("OpenAI Responses");

    // Because customBrandDescriptor sets supports_custom_headers=false, typing headers blocks probing cleanly
    const urlEl = document.body.querySelector<HTMLInputElement>('[data-provider-field="base_url"] input')!;
    const keyEl = document.body.querySelector<HTMLInputElement>('input[type="password"]')!;
    const hdrEl = document.body.querySelector<HTMLTextAreaElement>('[data-provider-field="headers"] textarea')!;
    typeInto(urlEl, "https://gw.example.com/v1");
    typeInto(keyEl, "sk-test-opencode");
    typeInto(hdrEl, "X-Forbidden: 1");
    expect(document.body.textContent).toContain(t("settings-providerwizard.headers_runtime_unsupported", { agent: "OpenCode CLI" }));
    const testBtn = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("settings-providerwizard.test"))!;
    expect(testBtn.disabled).toBe(true);

    // Clear headers -> advance to Models step -> verify custom effort levels & typed option_fields render dynamically
    typeInto(hdrEl, "");
    clickButton(t("settings-providerwizard.next"));
    await flush();
    const addInput = document.body.querySelector<HTMLInputElement>(`input[aria-label="${t("settings-providerwizard.add_model_id")}"]`)!;
    typeInto(addInput, "custom-1");
    clickButton(t("settings-providerwizard.add"));
    await flush();

    // Effort chips include descriptor's minimal & ultra!
    expect(document.body.textContent).toContain(t("lib-session-actions.codex_effort_minimal"));
    expect(document.body.textContent).toContain(t("lib-session-actions.codex_effort_ultra"));

    // Expand Advanced -> toggle bool option "strict_tools" -> Save
    clickButton(t("settings-providerwizard.advanced"));
    await flush();
    const strictSwitch = document.body.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="strict tools"]')!;
    expect(strictSwitch).not.toBeNull();
    act(() => strictSwitch.click());
    clickButton(t("common.save"));
    await flush();

    const saveCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
    expect(saveCall?.body).toMatchObject({
      harness: "opencode",
      agent: "opencode",
      protocol: "openai_chat",
      api: "chat",
      model: "custom-1",
      harness_options: { strict_tools: true },
    });
  });

  it("reuses a saved ProviderEndpoint without re-entering URL or API key and omits base_url on POST", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (path.endsWith("/provider-endpoints")) return Promise.resolve(json({ endpoints: [sharedEndpoint] }));
      if (path.endsWith("/launchers") && method === "POST") return Promise.resolve(json({ launcher: { name: "agy-team", display_name: "Team Gateway" } }));
      return Promise.resolve(json({}));
    }));

    act(() => root.render(<><ProviderWizard existing="new" onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
    await flush();
    await flush();

    // Pick step lists the reusable saved endpoint
    expect(document.body.textContent).toContain("Team Gateway");
    clickButton("Team Gateway");
    await flush();

    // Bound endpoint card hides URL & API key inputs and shows saved key/headers metadata
    expect(document.body.querySelector('[data-bound-endpoint="ep_team_gw"]')).not.toBeNull();
    expect(document.body.querySelector('[data-provider-field="base_url"]')).toBeNull();
    expect(document.body.querySelector('input[type="password"]')).toBeNull();

    // Switch CLI harness to Antigravity and save in 1 click without re-entering URL/key/models
    clickButton("Antigravity");
    await flush();
    clickButton(t("common.save"));
    await flush();

    const saveCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
    expect(saveCall?.body).toMatchObject({
      endpoint_id: "ep_team_gw",
      harness: "agy",
      agent: "agy",
      protocol: "openai_chat",
      api: "chat",
      model: "model-alpha",
    });
    expect(saveCall?.body).not.toHaveProperty("base_url");
    expect(saveCall?.body).not.toHaveProperty("api_key");
    expect(saveCall?.body).not.toHaveProperty("auth");
  });

  it("surfaces Connect-field ValidationError issues in Notice when saving from Step 3 (P0-1)", async () => {
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      if (path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (path.endsWith("/provider-endpoints")) return Promise.resolve(json({ endpoints: [sharedEndpoint] }));
      if (path.endsWith("/launchers") && method === "POST") {
        return Promise.resolve(json({
          code: "validation_failed",
          error: "name: reserved name",
          issues: [
            { field: "name", code: "invalid_name", message: "Startup ID is reserved.", hint: "Choose another name." },
            { field: "base_url", code: "invalid_base_url", message: "Endpoint host is blocked." },
          ],
        }, 400));
      }
      return Promise.resolve(json({}));
    }));

    act(() => root.render(
      <><ProviderWizard existing="new" initialEndpointId={sharedEndpoint.id} descriptors={FALLBACK_DESCRIPTORS} protocols={FALLBACK_PROTOCOLS} endpoints={[sharedEndpoint]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();

    // Advance to Step 3 (Choose models) and click Save -> Connect-step issues MUST remain visible in the Notice!
    clickButton(t("settings-providerwizard.next"));
    await flush();
    clickButton(t("common.save"));
    await flush();

    const alertText = [...document.body.querySelectorAll('[role="alert"]')].map((el) => el.textContent).join(" ");
    expect(alertText).toContain("Startup ID is reserved.");
    expect(alertText).toContain("Choose another name.");
    expect(alertText).toContain("Endpoint host is blocked.");
  });

  it("filters Codex-only effort values when reusing a Codex endpoint for Claude Code or Antigravity (P0-2)", async () => {
    const codexEndpoint: EndpointSpec = {
      ...sharedEndpoint,
      id: "ep_codex_efforts",
      models: [{ id: "model-codex", efforts: ["minimal", "low", "high"], default_effort: "minimal" }],
    };
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers") && method === "POST") return Promise.resolve(json({ launcher: { name: "agy-clean" } }));
      return Promise.resolve(json({}));
    }));

    act(() => root.render(
      <><ProviderWizard existing="new" initialEndpointId={codexEndpoint.id} descriptors={FALLBACK_DESCRIPTORS} protocols={FALLBACK_PROTOCOLS} endpoints={[codexEndpoint]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();

    // Immediately bound with zero manual URL/key flash (P1-4)
    expect(document.body.querySelector('[data-bound-endpoint="ep_codex_efforts"]')).not.toBeNull();
    expect(document.body.querySelector('[data-provider-field="base_url"]')).toBeNull();

    // Switch to Antigravity and Save -> "minimal" must be stripped from models[*].efforts & default_effort
    clickButton("Antigravity");
    await flush();
    clickButton(t("common.save"));
    await flush();

    const saveCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
    expect(saveCall?.body?.models).toEqual([{ id: "model-codex", efforts: ["low", "high"], no_effort: false }]);
    expect(saveCall?.body).not.toHaveProperty("auth");
  });

  it("preserves a saved 5th CLI launcher on Edit instead of overwriting it to Claude Code (P1-1)", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    const savedFifth: ProviderView = {
      name: "oc-prod",
      display_name: "OpenCode Prod",
      kind: "launcher",
      agent: "opencode",
      harness: "opencode",
      protocol: "openai_chat",
      api: "chat",
      base_url: "https://gw.example.com/v1",
      model: "oc-1",
      has_key: true,
      models: [{ id: "oc-1" }],
      harness_options: { strict_tools: true },
    };
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers/oc-prod") && method === "PUT") return Promise.resolve(json({ launcher: savedFifth }));
      return Promise.resolve(json({}));
    }));

    act(() => root.render(
      <><ProviderWizard existing={savedFifth} descriptors={[...FALLBACK_DESCRIPTORS, customBrandDescriptor]} protocols={FALLBACK_PROTOCOLS} endpoints={[]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();

    clickButton(t("common.save"));
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/oc-prod"));
    expect(putCall?.body).toMatchObject({ harness: "opencode", agent: "opencode", protocol: "openai_chat", api: "chat", harness_options: { strict_tools: true } });
  });

  it("keeps Step 2 reused-endpoint Default model in sync with Step 3 checked models (P1-5)", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers") && method === "POST") return Promise.resolve(json({ launcher: { name: "sync-gw" } }));
      return Promise.resolve(json({}));
    }));

    act(() => root.render(
      <><ProviderWizard existing="new" initialEndpointId={sharedEndpoint.id} descriptors={FALLBACK_DESCRIPTORS} protocols={FALLBACK_PROTOCOLS} endpoints={[sharedEndpoint]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();

    // Go to Step 3 and uncheck model-beta, then go Back to Step 2 and pick model-beta as Default model
    clickButton(t("settings-providerwizard.next"));
    await flush();
    const betaCheck = document.body.querySelector<HTMLButtonElement>(`button[role="checkbox"][aria-label="${t("settings-providerwizard.use_model", { id: "model-beta" })}"]`)!;
    act(() => betaCheck.click());
    clickButton(t("settings-providerwizard.back"));
    await flush();

    const modelTrigger = document.body.querySelector<HTMLButtonElement>(`button[aria-label="${t("settings-providerwizard.default_model")}"]`)!;
    chooseOption(modelTrigger, "model-beta");
    await flush();

    // Save button stays enabled and submits model-beta as checked & default!
    const saveBtn = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("common.save"))!;
    expect(saveBtn.disabled).toBe(false);
    act(() => saveBtn.click());
    await flush();

    const saveCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
    expect(saveCall?.body).toMatchObject({ endpoint_id: "ep_team_gw", model: "model-beta" });
  });

  it("supports auth selector, strict timeout_ms validation, and protocol error reset in ProviderEndpointDialog (P1-3, P2)", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      return Promise.resolve(json({ endpoint: { id: "ep_new", base_url: "https://gw.example.com", protocol: "anthropic_messages", auth: "api_key" } }));
    }));

    act(() => root.render(<><ProviderEndpointDialog open endpoint="new" protocols={FALLBACK_PROTOCOLS} onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
    await flush();

    // Default openai_responses is Bearer-only -> auth selector hidden
    expect(document.body.querySelector(`[role="radiogroup"][aria-label="${t("settings-providerwizard.auth")}"]`)).toBeNull();

    // Switch to Anthropic Messages -> auth selector appears with Bearer / x-api-key
    clickButton("Anthropic Messages");
    await flush();
    expect(document.body.querySelector(`[role="radiogroup"][aria-label="${t("settings-providerwizard.auth")}"]`)).not.toBeNull();
    clickButton("x-api-key");

    const urlEl = document.body.querySelector<HTMLInputElement>('[data-provider-field="base_url"] input')!;
    typeInto(urlEl, "https://gw.example.com");

    // Non-numeric timeout_ms shows inline error and disables Save
    clickButton(t("settings-providerwizard.advanced"));
    await flush();
    const timeoutEl = document.body.querySelector<HTMLInputElement>('input[placeholder="3000000"]')!;
    typeInto(timeoutEl, "10abc");
    expect(document.body.textContent).toContain(t("lib-providers.timeout_int"));
    const saveBtn = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("common.save"))!;
    expect(saveBtn.disabled).toBe(true);

    // Fix timeout_ms -> Save sends auth:"api_key" and numeric timeout_ms
    typeInto(timeoutEl, "5000");
    expect(saveBtn.disabled).toBe(false);
    act(() => saveBtn.click());
    await flush();

    const postCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/provider-endpoints"));
    expect(postCall?.body).toMatchObject({ protocol: "anthropic_messages", auth: "api_key", timeout_ms: 5000 });
  });

  it("renders distinct Unspecified and Off labels for direct_api efforts and supports string_list options (P2)", async () => {
    const noProbeBrand: HarnessDescriptor = {
      ...customBrandDescriptor,
      id: "custom_cli",
      display_name: "Custom CLI",
      supports_proxy: false,
      supports_model_probe: false,
      option_fields: [
        { key: "extra_tags", type: "string_list", section: "advanced", description: "Comma-separated tags." },
      ],
    };
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    getState().features = ["launcher_auto_name", "launcher_auth_auto"];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/launchers") && method === "POST") return Promise.resolve(json({ launcher: { name: "custom-1" } }));
      return Promise.resolve(json({}));
    }));

    // 1. Verify direct_api default effort select has distinct labels for "" and "none"
    const directView: ProviderView = { name: "d1", kind: "api", api: "responses", base_url: "https://gw.example.com/v1", model: "m1", has_key: true, models: [{ id: "m1" }] };
    act(() => root.render(
      <><ProviderWizard existing={directView} descriptors={FALLBACK_DESCRIPTORS} protocols={FALLBACK_PROTOCOLS} endpoints={[]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();
    clickButton(t("settings-providerwizard.next"));
    await flush();
    const effortTrigger = document.body.querySelector<HTMLButtonElement>(`button[aria-label="${t("settings-providerwizard.model_default_effort", { id: "m1" })}"]`)!;
    const options = selectOptions(effortTrigger);
    expect(options[0]?.textContent).toBe(t("settings-providerwizard.unspecified"));
    expect(options[1]?.textContent).toBe(t("settings-providerwizard.effort_off"));
    expect(options[0]?.textContent).not.toBe(options[1]?.textContent);

    // 2. Verify supports_model_probe:false hides probe controls, supports_proxy:false hides Proxy, and string_list submits string[]
    act(() => root.render(
      <><ProviderWizard existing="new" descriptors={[noProbeBrand]} protocols={FALLBACK_PROTOCOLS} endpoints={[]} onClose={() => {}} onSaved={() => {}} /><Toasts /></>,
    ));
    await flush();
    clickButton(t("settings-providerwizard.custom"));
    await flush();
    expect([...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("settings-providerwizard.test"))).toBeUndefined();

    typeInto(document.body.querySelector<HTMLInputElement>('[data-provider-field="base_url"] input')!, "https://gw.example.com/v1");
    typeInto(document.body.querySelector<HTMLInputElement>('input[type="password"]')!, "sk-test-custom");
    clickButton(t("settings-providerwizard.next"));
    await flush();
    typeInto(document.body.querySelector<HTMLInputElement>(`input[aria-label="${t("settings-providerwizard.add_model_id")}"]`)!, "m1");
    clickButton(t("settings-providerwizard.add"));
    await flush();
    clickButton(t("settings-providerwizard.advanced"));
    await flush();
    expect(document.body.querySelector('input[placeholder="http://127.0.0.1:7890"]')).toBeNull();
    const tagsInput = [...document.body.querySelectorAll<HTMLInputElement>("input")].find((i) => i.closest("div")?.textContent?.includes("extra tags"))!;
    typeInto(tagsInput, "alpha, beta");
    clickButton(t("common.save"));
    await flush();

    const saveCall = calls.find((c) => c.method === "POST" && c.path.endsWith("/launchers"));
    expect(saveCall?.body?.harness_options).toEqual({ extra_tags: ["alpha", "beta"] });
  });

  it("renders structured field-level ValidationError issues inline in ProviderEndpointDialog", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({
      code: "validation_failed",
      error: "proxy: proxy URL must not embed credentials.",
      issues: [
        { field: "proxy", code: "proxy_credentials_forbidden", message: "proxy URL must not embed credentials.", hint: "Remove user:pass@ from proxy." },
        { field: "base_url", code: "invalid_base_url", message: "Use an http(s) URL." },
      ],
    }, 400))));

    act(() => root.render(<><ProviderEndpointDialog open endpoint="new" onClose={() => {}} onSaved={() => {}} /><Toasts /></>));
    await flush();

    const urlEl = document.body.querySelector<HTMLInputElement>('[data-provider-field="base_url"] input')!;
    typeInto(urlEl, "https://gw.example.com/v1");
    clickButton(t("common.save"));
    await flush();

    expect(document.body.textContent).toContain("Use an http(s) URL.");
    expect(document.body.textContent).toContain("proxy URL must not embed credentials.");
    expect(document.body.textContent).toContain("Remove user:pass@ from proxy.");
  });
});
