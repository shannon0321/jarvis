import { formatNumber, t } from "../i18n";
import { defaultModel, listedModel, type AgentModel } from "./launcher-models";
import type { ContextPolicy, ContextTokenRange, ModelContextCapability } from "./turn-model-wire";

export const contextFields = ["context_window_tokens", "auto_compact_tokens"] as const;
type Field = keyof ContextPolicy;
export type ContextDraft = Partial<Record<Field, string>>;
export type ContextDefaults = {
  context_policy?: ContextPolicy;
  model_context_policies?: Record<string, ContextPolicy>;
};

export function contextDraft(policy?: ContextPolicy): ContextDraft {
  const draft: ContextDraft = {};
  for (const field of contextFields) if (policy?.[field] != null) draft[field] = String(policy[field]);
  return draft;
}

/** Serialize only explicit edits. An empty object clears a saved policy, while a start omits it. */
export function contextPolicy(draft: ContextDraft): ContextPolicy {
  const policy: ContextPolicy = {};
  for (const field of contextFields) if (draft[field]) policy[field] = Number(draft[field]);
  return policy;
}

export function samePolicy(a?: ContextPolicy, b?: ContextPolicy) {
  return contextFields.every((field) => a?.[field] === b?.[field]);
}

export function contextSource(source?: string): string {
  switch (source) {
    case "call": return t("context-policy.custom");
    case "purpose": return t("context-policy.purpose");
    case "tier": return t("context-policy.tier");
    case "launcher_model": return t("context-policy.model_default");
    case "launcher": return t("context-policy.launcher");
    case "model_catalog": return t("context-policy.catalog");
    case "native_default": return t("context-policy.native");
    default: return "";
  }
}

export function contextLabel(field: Field) {
  return t(field === "context_window_tokens" ? "context-policy.window" : "context-policy.compact");
}

export function rangeText(range?: ContextTokenRange, choices?: number[]) {
  if (choices?.length) return choices.map((n) => formatNumber(n)).join(" / ");
  if (!range) return "";
  const min = formatNumber(range.min), max = formatNumber(range.max);
  if (min === max) return min;
  return range.step && range.step > 1 ? t("context-policy.step", { min, max, step: formatNumber(range.step) }) : t("context-policy.range", { min, max });
}

export interface ContextOptions {
  capability?: ModelContextCapability;
  effort?: string;
  purpose?: ContextPolicy;
  model?: ContextPolicy;
  launcher?: ContextPolicy;
}

/** Preview the defaults for the catalog entry selected in this picker. Live measurements come only from the session. */
export function contextOptions(models: AgentModel[], id: string, effort: string | undefined, launcher?: ContextDefaults, followed?: { model?: string; context_policy?: ContextPolicy }): ContextOptions {
  const row = id ? listedModel(models, id) ?? models.find((m) => m.resolved === id) : defaultModel(models);
  const ids = [id, row?.id, row?.resolved, ...(row?.aliases ?? [])];
  const key = ids.find((name) => name && launcher?.model_context_policies?.[name]);
  return {
    capability: row?.context_capability, effort: effort || row?.default_effort,
    purpose: !followed?.model || ids.includes(followed.model) ? followed?.context_policy : undefined,
    model: key ? launcher?.model_context_policies?.[key] : undefined,
    launcher: launcher?.context_policy,
  };
}

export function contextField(field: Field, options: ContextOptions, value = "") {
  const { capability: cap, effort, purpose, model, launcher } = options;
  const window = field === "context_window_tokens";
  const range = window ? cap?.window : cap?.auto_compact;
  const choices = window ? cap?.windows?.map((choice) => choice.tokens) : undefined;
  const fixed = choices?.length === 1 ? choices[0] : range && range.min === range.max ? range.min : undefined;
  const inherited = purpose?.[field] ?? model?.[field] ?? launcher?.[field] ?? cap?.defaults?.[field] ?? (window ? cap?.default_window_tokens : undefined) ?? fixed;
  const source = purpose?.[field] != null ? "purpose" : model?.[field] != null ? "launcher_model" : launcher?.[field] != null ? "launcher"
    : inherited != null ? "model_catalog" : "native_default";
  const supported = Boolean(cap?.contract && cap.version && cap.evidence && cap.reason !== "context_policy_unsupported" && (window || cap.meter_basis === "total") && (!cap.efforts?.length || cap.efforts.includes(effort ?? "")) && (choices?.length || range));
  const n = Number(value);
  const valid = !value || (supported && /^[0-9]+$/.test(value) && Number.isSafeInteger(n) && n > 0 && (choices?.length ? choices.includes(n) :
    range && n >= range.min && n <= range.max && (n - range.min) % (range.step || 1) === 0));
  const allowed = fixed ? t("context-policy.fixed", { value: formatNumber(fixed) }) : rangeText(range, choices);
  const hint = !supported ? t("context-policy.unavailable") : !window && cap?.reason === "native_trigger_unconfirmed"
    ? t("context-policy.request_range", { range: allowed }) : allowed;
  return { field, label: contextLabel(field), value, choices, inherited, source: contextSource(value ? "call" : source), hint, editable: supported && !fixed, valid };
}

export function contextProblem(draft: ContextDraft, options: ContextOptions) {
  for (const key of contextFields) {
    const field = contextField(key, options, draft[key]);
    if (!field.valid) return t("context-policy.invalid", { field: field.label, hint: field.hint });
  }
  return "";
}
