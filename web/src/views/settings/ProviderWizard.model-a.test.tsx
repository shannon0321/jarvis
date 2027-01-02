// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { EndpointSpec, HarnessDescriptor } from "../../lib/harness-descriptors";
import { getState } from "../../lib/store";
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
