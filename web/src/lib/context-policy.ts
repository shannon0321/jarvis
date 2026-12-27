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

/** Match a model ID against a Node catalog row by ID, alias, resolved name, or default entry. */
export function matchedContextModel(models: readonly AgentModel[], id: string): AgentModel | undefined {
  return id ? listedModel(models, id) ?? models.find((m) => m.resolved === id) : defaultModel([...models]);
}

/** Preview the defaults for the catalog entry selected in this picker. Live measurements come only from the session. */
export function contextOptions(models: AgentModel[], id: string, effort: string | undefined, launcher?: ContextDefaults, followed?: { model?: string; context_policy?: ContextPolicy }): ContextOptions {
  const row = matchedContextModel(models, id);
  const ids = [id, row?.id, row?.resolved, ...(row?.aliases ?? [])];
  const key = ids.find((name) => name && launcher?.model_context_policies?.[name]);
  return {
    capability: row?.context_capability, effort: effort || row?.default_effort,
    purpose: !followed?.model || ids.includes(followed.model) ? followed?.context_policy : undefined,
    model: key ? launcher?.model_context_policies?.[key] : undefined,
    launcher: launcher?.context_policy,
  };
}

const percent = (value: number, rate: number) => Math.trunc(value / 100) * rate + Math.trunc(((value % 100) * rate) / 100);

function parsePositiveInt(value?: string): number | undefined {
  if (!value || !/^[0-9]+$/.test(value)) return undefined;
  const n = Number(value);
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
}

function inRange(value: number, range: ContextTokenRange): boolean {
  return value >= range.min && value <= range.max && (value - range.min) % (range.step || 1) === 0;
}

function verifiedCapability(cap?: ModelContextCapability): cap is ModelContextCapability {
  return Boolean(cap?.contract && cap.version && cap.evidence && cap.reason !== "context_policy_unsupported");
}

/** Whether a capability advertises verified evidence for at least one editable context control. */
export function hasEditableContextCapability(cap?: ModelContextCapability): boolean {
  if (!verifiedCapability(cap)) return false;
  return (cap.windows?.length ?? 0) > 1
    || Boolean(cap.window && cap.window.max > cap.window.min)
    || Boolean(cap.auto_compact && cap.meter_basis === "total" && cap.auto_compact.max >= cap.auto_compact.min);
}

function inheritedPolicyValue(field: Field, options: ContextOptions): number | undefined {
  return options.purpose?.[field] ?? options.model?.[field] ?? options.launcher?.[field] ?? options.capability?.defaults?.[field];
}

function resolveWindow(cap: ModelContextCapability, requested: number | undefined): { window: number; usable: number } | undefined {
  if (requested == null) return undefined;
  if (cap.windows?.length) {
    const choice = cap.windows.find((item) => item.tokens === requested);
    return choice ? { window: choice.tokens, usable: choice.usable_tokens ?? 0 } : undefined;
  }
  return cap.window && inRange(requested, cap.window) ? { window: requested, usable: 0 } : undefined;
}

/** Tighten auto-compaction bounds to the selected or inherited window and capability limits (contextpolicy/policy.go). */
function compactRange(cap: ModelContextCapability | undefined, options: ContextOptions, draftWindow?: string): ContextTokenRange | undefined {
  if (!cap?.auto_compact || cap.meter_basis !== "total") return undefined;
  const resolved = resolveWindow(cap, parsePositiveInt(draftWindow)) ?? resolveWindow(cap, inheritedPolicyValue("context_window_tokens", options));
  const window = resolved?.window ?? (cap.default_window_tokens ?? 0);
  let usable = resolved?.usable ?? 0;
  if (usable === 0 && window > 0) {
    usable = cap.windows?.find((item) => item.tokens === window)?.usable_tokens || percent(window, cap.usable_percent || 100);
  }
  if (usable <= 0) return undefined;
  let ceiling = usable;
  if (cap.auto_compact_percent && cap.auto_compact_percent > 0) ceiling = Math.min(ceiling, percent(window, cap.auto_compact_percent));
  if (cap.compact_window_offset && cap.compact_window_offset > 0) ceiling = Math.min(ceiling, window - cap.compact_window_offset);
  const max = Math.min(cap.auto_compact.max, ceiling);
  return max >= cap.auto_compact.min ? { ...cap.auto_compact, max } : undefined;
}

export function contextField(field: Field, options: ContextOptions, draft: ContextDraft = {}) {
  const { capability: cap, effort, purpose, model, launcher } = options;
  const value = draft[field] ?? "";
  const window = field === "context_window_tokens";
  const range = window ? cap?.window : compactRange(cap, options, draft.context_window_tokens);
  const choices = window ? cap?.windows?.map((choice) => choice.tokens) : undefined;
  const fixed = choices?.length === 1 ? choices[0] : range && range.min === range.max ? range.min : undefined;
  const inherited = inheritedPolicyValue(field, options) ?? (window ? cap?.default_window_tokens : undefined) ?? fixed;
  const source = purpose?.[field] != null ? "purpose" : model?.[field] != null ? "launcher_model" : launcher?.[field] != null ? "launcher"
    : inherited != null ? "model_catalog" : "native_default";
  const supported = Boolean(verifiedCapability(cap) && (window || cap.meter_basis === "total") && (!cap.efforts?.length || cap.efforts.includes(effort ?? "")) && (choices?.length || range));
  const n = parsePositiveInt(value);
  const valid = !value || (supported && n != null && (choices?.length ? choices.includes(n) : Boolean(range && inRange(n, range))));
  const allowed = fixed ? t("context-policy.fixed", { value: formatNumber(fixed) }) : rangeText(range, choices);
  const hint = !supported ? t("context-policy.unavailable") : !window && cap?.reason === "native_trigger_unconfirmed"
    ? t("context-policy.request_range", { range: allowed }) : allowed;
  return { field, label: contextLabel(field), value, choices, inherited, source: contextSource(value ? "call" : source), hint, editable: supported && !fixed, valid };
}

export function contextProblem(draft: ContextDraft, options: ContextOptions) {
  for (const key of contextFields) {
    const field = contextField(key, options, draft);
    if (!field.valid) return t("context-policy.invalid", { field: field.label, hint: field.hint });
  }
  return "";
}
