import { expect, it } from "vitest";
import saved from "../../../spec/fixtures/wire/launcher_models.json";
import { contextDraft, contextField, contextOptions, contextPolicy, contextProblem } from "./context-policy";
import type { AgentModel } from "./launcher-models";
import { resolveFollowBinding } from "./new-agent-follow";
import { formFromView, formProblems, providerBody, providerContextModelIds, providerContextOptions, type ProviderView } from "./providers";
import type { ModelContextCapability, TierContextReceipt } from "./types";

const capability: ModelContextCapability = {
  contract: "example", version: "1", evidence: "catalog", meter_basis: "total", default_window_tokens: 500000,
  windows: [{ tokens: 500000 }, { tokens: 900000, usable_tokens: 786432 }],
  auto_compact: { min: 1000, max: 850000, step: 1000 }, efforts: ["high"],
};
const example: AgentModel = { id: "first", name: "First", aliases: ["alias"], default_effort: "high", context_capability: capability };
const stored: ProviderView = {
  name: "sample", model: "first", models: [{ id: "first", default_effort: "high" }, { id: "second" }],
  context_models: { first: capability },
  context_policy: { context_window_tokens: 900000 },
  model_context_policies: { first: { auto_compact_tokens: 350000 }, second: { auto_compact_tokens: 125000 } },
};

it("previews each field at the matching model without writing inherited values into an override", () => {
  const receipt = saved.find((item) => item.name === "tier_context_saved")!.input as TierContextReceipt;
  const followed = resolveFollowBinding({ provider: "sample", model: "alias", context_policy: receipt.context_policy }, null);
  const options = contextOptions([example], "first", "high", stored, followed!);
  expect(contextField("context_window_tokens", options).inherited).toBe(900000);
  expect(contextField("auto_compact_tokens", options).inherited).toBe(200000);
  const different = contextOptions([example], "alias", "high", stored, { model: "second", context_policy: receipt.context_policy });
  expect(contextField("auto_compact_tokens", different).inherited).toBe(350000);
  expect(contextPolicy({ context_window_tokens: "", auto_compact_tokens: "120000" })).toEqual({ auto_compact_tokens: 120000 });
});

it("validates a retained edit against dynamic window ceilings, step, effort and evidence", () => {
  const options = { capability, effort: "high" };
  expect(contextProblem({ context_window_tokens: "500000", auto_compact_tokens: "250000" }, options)).toBe("");
  // Default window is 500,000 -> auto_compact max tightens from 850,000 to 500,000.
  expect(contextProblem({ auto_compact_tokens: "500000" }, options)).toBe("");
  expect(contextProblem({ auto_compact_tokens: "501000" }, options)).toBeTruthy();
  // Selecting 900,000 uses usable_tokens 786,432 as the upper bound (not 850,000).
  expect(contextProblem({ context_window_tokens: "900000", auto_compact_tokens: "786000" }, options)).toBe("");
  expect(contextProblem({ context_window_tokens: "900000", auto_compact_tokens: "787000" }, options)).toBeTruthy();
  // Inherited window 900,000 applies when the draft omits context_window_tokens.
  expect(contextProblem({ auto_compact_tokens: "700000" }, { ...options, launcher: { context_window_tokens: 900000 } })).toBe("");
  expect(contextProblem({ auto_compact_tokens: "787000" }, { ...options, launcher: { context_window_tokens: 900000 } })).toBeTruthy();
  // Compact offset tightens ceiling against selected or default window.
  const withOffset: ModelContextCapability = {
    contract: "c", version: "1", evidence: "probe", meter_basis: "total", default_window_tokens: 200000,
    windows: [{ tokens: 200000 }, { tokens: 1000000 }], compact_window_offset: 33000,
    auto_compact: { min: 67000, max: 967000 },
  };
  expect(contextProblem({ auto_compact_tokens: "167000" }, { capability: withOffset })).toBe("");
  expect(contextProblem({ auto_compact_tokens: "168000" }, { capability: withOffset })).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "1000000", auto_compact_tokens: "967000" }, { capability: withOffset })).toBe("");
  expect(contextProblem({ context_window_tokens: "1000000", auto_compact_tokens: "968000" }, { capability: withOffset })).toBeTruthy();
  // Usable and auto-compact percentages tighten against continuous window ranges.
  const withPercents: ModelContextCapability = {
    contract: "c", version: "1", evidence: "probe", meter_basis: "total", default_window_tokens: 400000,
    window: { min: 100000, max: 900000 }, usable_percent: 95, auto_compact_percent: 90,
    auto_compact: { min: 50000, max: 810000 },
  };
  expect(contextProblem({ auto_compact_tokens: "360000" }, { capability: withPercents })).toBe("");
  expect(contextProblem({ auto_compact_tokens: "360001" }, { capability: withPercents })).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "600000", auto_compact_tokens: "540000" }, { capability: withPercents })).toBe("");
  expect(contextProblem({ context_window_tokens: "600000", auto_compact_tokens: "540001" }, { capability: withPercents })).toBeTruthy();
  // Invalid values, step, effort and missing evidence stay rejected.
  for (const value of ["0", "10.5", "-1", "1e4", "1001", "780000"]) expect(contextProblem({ auto_compact_tokens: value }, options)).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "400000" }, options)).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "500000" }, { capability, effort: "low" })).toBeTruthy();
  expect(contextField("context_window_tokens", { capability: { ...capability, windows: [{ tokens: 500000 }] }, effort: "high" }).editable).toBe(false);
  expect(contextField("context_window_tokens", {}).editable).toBe(false);
  expect(contextProblem({}, {})).toBe("");
});

it("resolves provider capabilities from Node models first while keeping legacy declarations and refusing unverified models", () => {
  const plain: ProviderView = { name: "managed", model: "first", models: [{ id: "first", default_effort: "high" }] };
  const form = formFromView(plain);
  expect(providerContextModelIds(form, plain, [example])).toEqual(["first"]);
  expect(providerContextOptions(form, "first", plain, [example]).capability).toEqual(capability);
  // Unverified Node capability is never enabled out of thin air.
  const unverified: AgentModel = { id: "first", name: "First", context_capability: { ...capability, evidence: "", reason: "launcher_version_unverified" } };
  expect(providerContextModelIds(form, plain, [unverified])).toEqual([]);
  // Node unverified capability overrides stale explicit declaration.
  expect(providerContextModelIds(formFromView(stored), stored, [unverified])).toEqual(["first", "second"]); // kept only because stored has model_context_policies
  expect(providerContextOptions(formFromView(stored), "first", stored, [unverified]).capability?.evidence).toBe("");
});

it("clears one model and the launcher independently without modifying another model or the catalog", () => {
  const form = formFromView(stored);
  const untouched = providerBody(form, stored);
  expect(untouched).not.toHaveProperty("context_policy");
  expect(untouched).not.toHaveProperty("model_context_policies");
  form.contextEdits = { first: contextDraft(stored.model_context_policies?.first) };
  expect(providerBody(form, stored)).not.toHaveProperty("model_context_policies");
  form.contextEdits = { "": {}, first: { auto_compact_tokens: "" } };
  const body = providerBody(form, stored);
  expect(body).toMatchObject({ context_policy: {} });
  expect(body.model_context_policies).toEqual({ second: { auto_compact_tokens: 125000 } });
  expect(body).not.toHaveProperty("context_models");
  form.contextEdits.first.auto_compact_tokens = "0";
  expect(formProblems(form, false, false, false, false, [], stored).models).toBeTruthy();
});
