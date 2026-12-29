import type { HarnessCapabilities } from "./harness-caps-wire";
import { t } from "../i18n";
import { MANAGER_HEADER } from "./manager-choice";
import { api, enc } from "./api";
import type { ProviderAPI, ProviderModel } from "./providers";
import type { ModelCandidates } from "./model-candidates";
import type { ContextPolicy } from "./turn-model-wire";

export interface ModelBinding {
  speed?: string;
  context_policy?: ContextPolicy;
  provider?: string;
  model?: string;
  effort?: string;
  /** Launcher-backed purposes only: default, acceptEdits, plan, auto or bypassPermissions. */
  permission_mode?: string;
}

export interface ModelProvider {
  id: string;
  name: string;
  kind: "api" | "launcher" | "plugin";
  /** Launcher provenance: "persona" for managed providers, else "zshrc" / "path" / "builtin" / runtime name. */
  source?: string;
  agent?: string;
  api?: ProviderAPI;
  /** A current hub accepts purpose effort on this Chat connection; absent on older hubs. */
  chat_effort?: boolean;
  /** The connection's saved default, inherited when a purpose effort is unset. */
  effort?: string;
  model?: string;
  models?: ProviderModel[];
  /** Legacy Chat tier aliases resolved to the stored model IDs whose capabilities apply. */
  model_aliases?: Record<string, string>;
  /** Explicit permission modes supported by a runtime launcher when not using the standard set. */
  permission_modes?: string[];
  harness?: HarnessCapabilities;
  machines?: string[];
  hidden?: boolean;
  has_key?: boolean;
}

export interface ModelPurpose {
  id: string;
  name: string;
  /** What the purpose is for, one sentence in the request's language (#5086, #5806); none from an older hub, and
   *  none for a task's own, an extension's or a voice plugin's purpose. */
  description?: string;
  group: string;
  kind: "api" | "launcher" | "plugin";
  /** Read-only execution form; absent for direct API/plugin purposes and older hubs. */
  launch?: "headless" | "engine";
  parent?: string;
  /** Owning category; a child with nonempty fields can still have its own editable record. */
  category_id?: string;
  /** A category's read-only list of what follows it; none on a use (#7980: how a use set apart is told from a category). */
  uses?: { name: string }[];
  machine_id?: string;
  override: ModelBinding;
  effective: ModelBinding;
  revision: number;
  inherited_from?: string;
  status?: string;
  fields?: string[];
  provider_ids?: string[];
  /** Candidate model settings are offered by an extension's own purpose. */
  candidates?: ModelCandidates;
  /** What its calls of the last 7 UTC days added up to, the list's only (#10498): none without calls, none from an older hub. */
  usage?: ModelUsage;
  /** Per-sub-purpose 7-day breakdown when active sub-purposes roll up into a category. */
  usage_breakdown?: ModelPurposeUsage[];
}

export interface ModelPurposeUsage {
  id: string;
  name: string;
  calls: number;
  failures?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_input_tokens?: number;
  cache_creation_input_tokens?: number;
}

export interface ModelUsage {
  calls: number;
  failures: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_input_tokens: number;
  cache_creation_input_tokens: number;
}

/** The tokens Settings › Models shows for a purpose (#10498): input + output + cache writes. Cache reads cost a fraction
 *  and would swamp the number, so they are left out of it and listed apart. */
export function usageTokens(u: Pick<Partial<ModelUsage>, "input_tokens" | "output_tokens" | "cache_creation_input_tokens">): number {
  return (u.input_tokens ?? 0) + (u.output_tokens ?? 0) + (u.cache_creation_input_tokens ?? 0);
}

/** A tier of the model profile in use (GET /model-config): what the Agents of one kind of task start on. */
export interface ModelTier {
  speed?: string;
  context_policy?: ContextPolicy;
  name: string;
  launcher: string;
  model?: string;
  effort?: string;
  /** What people call the kind of work, in their language. */
  title?: string;
  /** When to use it, written for the main chat. */
  description?: string;
}

export interface ModelConfigurationBody {
  purposes: ModelPurpose[];
  providers: ModelProvider[];
  /** What the Agents of each kind of task start on, in the model profile in use; none from an older hub. */
  tiers?: ModelTier[];
  tiers_profile?: { id: string; name: string };
  /** Present when the manager accepts edits to the active profile at this version. */
  tier_context_version?: string;
}
export interface ModelPurposeBody {
  purpose: ModelPurpose;
  providers: ModelProvider[];
}
export interface ModelDraft {
  provider: string;
  model: string;
  effort: string;
  /** Launcher-backed purposes only; "" inherits from parent or launcher default. */
  permission_mode?: string;
}

/** The agent CLI/runtime a provider runs ("claude" by default). */
export function providerAgent(provider?: ModelProvider, id?: string): string {
  if (provider?.agent) return provider.agent;
  const pid = provider?.id ?? id ?? "";
  if (pid === "launcher.codex") return "codex";
  if (pid === "launcher.agy") return "agy";
  return "claude";
}

/** The name of the CLI an agent runs through; Claude Code's is the default. */
export function runtimeLabel(agent?: string): string {
  if (agent === "codex") return "Codex CLI";
  if (agent === "agy") return "Antigravity ACP";
  return "Claude Code CLI";
}

export const modelPurpose = (id: string, manager?: string) => api<ModelPurposeBody>(`/model-config/purposes/${enc(id)}`, { headers: manager ? { [MANAGER_HEADER]: manager } : undefined });

/** A provider's name for the page: its own, or nothing for one of the hub's old built-in ones (`legacy.*`) that is not
 *  set up, whose id means nothing to a person. */
export function providerName(id: string | undefined, providers: ModelProvider[] = []): string | undefined {
  if (!id) return undefined;
  return providers.find((v) => v.id === id)?.name || (id.startsWith("legacy.") ? undefined : id);
}

export function modelSummary(p: ModelPurpose, providers: ModelProvider[] = []): string {
  const name = providerName(p.effective?.provider, providers);
  return [name, p.effective?.model, p.effective?.effort && t("lib-model-config.effort", { effort: p.effective.effort })].filter(Boolean).join(" · ") || t("lib-model-config.not_configured");
}

export { runtimeFallbackText } from "./runtime-fallback";
