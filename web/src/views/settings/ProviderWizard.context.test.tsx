// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { AgentModel } from "../../lib/launcher-models";
import type { ProviderView } from "../../lib/providers";
import type { ModelContextCapability } from "../../lib/types";
import { reset } from "../../lib/store";
import { ProviderWizard } from "./ProviderWizard";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  (globalThis as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const capability: ModelContextCapability = {
  contract: "fixture_v1", version: "1.0.0", evidence: "probe", meter_basis: "total",
  default_window_tokens: 200000, compact_window_offset: 33000,
  windows: [{ tokens: 200000 }, { tokens: 1000000 }],
  auto_compact: { min: 67000, max: 967000 },
};

const managed: ProviderView = {
  name: "team-cli", kind: "launcher", agent: "claude", base_url: "https://gw.example.com",
  model: "sonnet", has_key: true, auth: "bearer", models: [{ id: "sonnet", name: "Sonnet" }],
};

let host: HTMLDivElement;
let root: Root;

const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};

const clickButton = (label: string) => {
  const button = [...document.body.querySelectorAll("button")].find((el) => el.textContent?.trim() === label);
  expect(button, `button "${label}"`).toBeTruthy();
  act(() => button!.click());
};

const setInput = (input: HTMLInputElement, value: string) => {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  act(() => {
    setter.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
};

beforeEach(() => {
  reset();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe("ProviderWizard launcher context from Node models", () => {
  it("loads Node AgentModel.context_capability for a managed launcher, applies dynamic bounds and saves without context_models", async () => {
    const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
    const models: AgentModel[] = [{ id: "sonnet", name: "Sonnet", context_capability: capability }];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0]!;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      calls.push({ method, path, body });
      if (path.endsWith("/model-config/providers/launcher.team-cli/models")) {
        return Response.json({ agent: "claude", machine: "box", models });
      }
      if (method === "PUT" && path.endsWith("/launchers/team-cli")) {
        return Response.json({ launcher: { ...managed, ...body } });
      }
      return Response.json({});
    }));

    act(() => root.render(<ProviderWizard existing={managed} onClose={() => {}} onSaved={() => {}} />));
    await flush();
    // Opening connect step fetches nothing.
    expect(calls.some((c) => c.path.includes("/model-config/providers/"))).toBe(false);

    clickButton(t("settings-providerwizard.next"));
    await flush();
    expect(calls.some((c) => c.path.endsWith("/model-config/providers/launcher.team-cli/models"))).toBe(true);
    const section = document.body.querySelector("[data-launcher-context]")!;
    expect(section).not.toBeNull();
    const compactInput = section.querySelector<HTMLInputElement>("[data-context-fields] input")!;
    // At default 200,000 window with 33,000 offset, 200,000 is rejected by the tightened 167,000 ceiling.
    setInput(compactInput, "200000");
    await flush();
    expect(compactInput.getAttribute("aria-invalid")).toBe("true");
    // Raising window to 1,000,000 widens the dynamic ceiling to 967,000 so 200,000 becomes valid.
    const windowSelect = section.querySelector<HTMLSelectElement>("[data-context-fields] select")!;
    act(() => {
      windowSelect.value = "1000000";
      windowSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
    expect(compactInput.getAttribute("aria-invalid")).toBe("false");

    clickButton(t("common.save"));
    await flush();
    const put = calls.find((c) => c.method === "PUT" && c.path.endsWith("/launchers/team-cli"));
    expect(put?.body).toMatchObject({ context_policy: { context_window_tokens: 1000000, auto_compact_tokens: 200000 } });
    expect(put?.body).not.toHaveProperty("context_models");
  });

  it("hides context config for launchers without verified Node capability and works for new providers without crashing", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input).split("?")[0]!;
      if (path.endsWith("/model-config/providers/launcher.team-cli/models")) {
        return Response.json({ agent: "claude", models: [{ id: "sonnet", name: "Sonnet", context_capability: { ...capability, evidence: "", reason: "model_context_unverified" } }] });
      }
      if (path.endsWith("/launchers/presets")) return Response.json({ presets: [] });
      return Response.json({});
    }));

    act(() => root.render(<ProviderWizard existing={managed} onClose={() => {}} onSaved={() => {}} />));
    await flush();
    clickButton(t("settings-providerwizard.next"));
    await flush();
    expect(document.body.querySelector("[data-launcher-context]")).toBeNull();

    // New provider opens cleanly without dereferencing null.
    act(() => root.render(<ProviderWizard existing="new" onClose={() => {}} onSaved={() => {}} />));
    await flush();
    expect(document.body.querySelector("[role=dialog]")).not.toBeNull();
  });

  it("keeps explicit legacy context_models declarations editable when the node catalog is unavailable", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: "not found" }), { status: 404 })));
    const declared: ProviderView = { ...managed, context_models: { sonnet: capability } };
    act(() => root.render(<ProviderWizard existing={declared} onClose={() => {}} onSaved={() => {}} />));
    await flush();
    clickButton(t("settings-providerwizard.next"));
    await flush();
    expect(document.body.querySelector("[data-launcher-context]")).not.toBeNull();
  });
});
