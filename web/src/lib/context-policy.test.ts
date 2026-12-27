import { expect, it } from "vitest";
import saved from "../../../spec/fixtures/wire/launcher_models.json";
import { contextDraft, contextField, contextOptions, contextPolicy, contextProblem } from "./context-policy";
import { resolveFollowBinding } from "./new-agent-follow";
import { formFromView, formProblems, providerBody, type ProviderView } from "./providers";
import type { ModelContextCapability, TierContextReceipt } from "./types";

const capability: ModelContextCapability = {
  contract: "example", version: "1", evidence: "catalog", meter_basis: "total", default_window_tokens: 500000,
  windows: [{ tokens: 500000 }, { tokens: 900000, usable_tokens: 786432 }],
  auto_compact: { min: 1000, max: 750000, step: 1000 }, efforts: ["high"],
};
const example = { id: "first", name: "First", aliases: ["alias"], default_effort: "high", context_capability: capability };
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

it("validates a retained edit against new choices, step, effort and evidence", () => {
  const options = { capability, effort: "high" };
  expect(contextProblem({ context_window_tokens: "500000", auto_compact_tokens: "250000" }, options)).toBe("");
  for (const value of ["0", "10.5", "-1", "1e4", "1001", "780000"]) expect(contextProblem({ auto_compact_tokens: value }, options)).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "400000" }, options)).toBeTruthy();
  expect(contextProblem({ context_window_tokens: "500000" }, { capability, effort: "low" })).toBeTruthy();
  expect(contextField("context_window_tokens", { capability: { ...capability, windows: [{ tokens: 500000 }] }, effort: "high" }).editable).toBe(false);
  expect(contextField("context_window_tokens", {}).editable).toBe(false);
  expect(contextProblem({}, {})).toBe("");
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
  expect(formProblems(form, false).models).toBeTruthy();
});
