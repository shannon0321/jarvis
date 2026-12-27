// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { t } from "../../../i18n";
import type { ModelConfigurationBody } from "../../../lib/model-config";
import { ContextSettings } from "./ContextSettings";
import type { ModelNames } from "./names";

const launcher = { name: "example", source: "persona", context_policy: { context_window_tokens: 900000 } };
const capability = { contract: "fixture", version: "1", evidence: "fixture", meter_basis: "total",
  windows: [{ tokens: 500000 }, { tokens: 900000 }], auto_compact: { min: 1, max: 800000 } };
const names: ModelNames = {
  read: () => ({ engine: "example", account: "one", model: "Example" }), accountName: () => "One", known: [],
  listOf: () => ({ list: { agent: "example", models: [{ id: "m", name: "Example", context_capability: capability }] } }),
};
const config: ModelConfigurationBody = {
  tiers_profile: { id: "daily", name: "Daily" }, tier_context_version: "2026-01-01T00:00:00Z",
  tiers: [{ name: "review", launcher: "example", model: "m", context_policy: { auto_compact_tokens: 200000 } }],
  providers: [], purposes: [],
};
afterEach(() => vi.unstubAllGlobals());

it("restores inheritance in the active profile, checks the save receipt and keeps rejected input editable", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  const fetcher = vi.fn()
    .mockResolvedValueOnce(Response.json({ code: "context_policy_out_of_range", details: { field: "context_window_tokens", requested: 500000, choices: [{ tokens: 900000 }] } }, { status: 400 }))
    .mockResolvedValueOnce(Response.json({ profile: "daily", tier: "review", context_policy: {} }));
  vi.stubGlobal("fetch", fetcher);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const changed = vi.fn();
  const show = (data: ModelConfigurationBody) => act(async () => root.render(
    <ContextSettings manager="manager" config={data} launchers={[launcher]} names={names} onChanged={changed} />,
  ));
  try {
    await show({ ...config, tier_context_version: undefined });
    expect(host.children).toHaveLength(0);
    await show(config);
    await act(async () => host.querySelector("button")!.click());
    const window = host.querySelector<HTMLSelectElement>("[data-context-fields] select")!;
    expect(window.selectedOptions[0].textContent).toBe("900,000");
    expect(host.textContent).toContain(t("context-policy.launcher"));
    const save = () => [...host.querySelectorAll("button")].find((b) => b.textContent === t("common.save"))!;
    const clear = async () => act(async () => host.querySelector<HTMLButtonElement>("[data-context-fields] button")!.click());
    expect(save().disabled).toBe(true);
    await clear();
    await act(async () => {
      window.value = "500000";
      window.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await act(async () => save().click());
    expect(changed).not.toHaveBeenCalled();
    expect(host.querySelector("[role=alert]")?.textContent).toContain("900,000");
    expect(window.value).toBe("500000");
    await clear();
    await act(async () => save().click());
    expect(changed).toHaveBeenCalledOnce();
    expect(fetcher.mock.calls[1][0]).toMatch(/model-config\/tiers\/review\/context$/);
    expect(JSON.parse(fetcher.mock.calls[1][1].body)).toEqual({ version: config.tier_context_version, profile: "daily", context_policy: {} });
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});
