import { formatNumber, t } from "../i18n";
import { ApiError, errorText } from "./api";
import { contextLabel, contextSource, rangeText } from "./context-policy";
import type { ContextPolicy, ContextTokenRange, ContextWindowChoice } from "./turn-model-wire";

interface ContextRefusal {
  field?: keyof ContextPolicy;
  requested?: number;
  range?: ContextTokenRange;
  choices?: ContextWindowChoice[];
  source?: string;
}

export function contextError(error: unknown) {
  if (!(error instanceof ApiError)) return errorText(error);
  const details = error.body.details as ContextRefusal | undefined;
  const key = details?.field;
  const field = key === "context_window_tokens" || key === "auto_compact_tokens" ? contextLabel(key) : t("context-policy.title");
  const target = [field, details?.requested != null && formatNumber(details.requested), contextSource(details?.source)].filter(Boolean).join(" · ");
  switch (error.code) {
    case "context_policy_requires_rebind": return t("context-policy.rebind");
    case "context_policy_stale_binding": return t("context-policy.stale");
    case "context_policy_unsupported":
    case "context_policy_unverified": return t("context-policy.unsupported", { field: target });
    case "context_policy_out_of_range": return t("context-policy.invalid", { field: target, hint: rangeText(details?.range, details?.choices?.map((c) => c.tokens)) || t("context-policy.positive") });
    default: return errorText(error);
  }
}
