// Live CLI harness descriptors (GET /api/v1/launchers/descriptors), reusable ProviderEndpoint CRUD
// (/api/v1/provider-endpoints), and structured ValidationError decoding.
// Pure lib module: views/settings/* consume this registry instead of hardcoding per-CLI switches.
import { t } from "../i18n";
import { api, ApiError, enc } from "./api";
import type { ProviderAPI, ProviderModel } from "./providers";
import { EFFORTS } from "./session-actions";

export type ProtocolID = "anthropic_messages" | "openai_responses" | "openai_chat" | "google_genai" | string;
export type AuthScheme = "bearer" | "api_key" | "auto";

export interface OptionFieldSpec {
  key: string;
  type: "string" | "bool" | "int" | "string_list" | "enum" | string;
  enum?: string[];
  default?: unknown;
  section?: "models" | "tiers" | "advanced" | string;
  description: string;
  label_key?: string;
  hint_key?: string;
}

export interface HarnessDescriptor {
  id: string;
  display_name: string;
  kind: "cli" | "direct_api" | string;
  supported_protocols: ProtocolID[];
  default_protocol: ProtocolID;
  auth_schemes: AuthScheme[];
  default_auth: AuthScheme;
  effort_levels?: string[];
  start_speeds?: string[];
  supports_custom_endpoint: boolean;
  requires_base_url: boolean;
  supports_custom_headers: boolean;
  supports_proxy: boolean;
  supports_catalog_only: boolean;
  supports_own_service: boolean;
  supports_model_probe: boolean;
  supports_cli_args: boolean;
  default_own_service: string;
  option_fields?: OptionFieldSpec[];
  url_hint_key?: string;
}

export interface ProtocolSummary {
  id: ProtocolID;
  display_name: string;
  supported_auth?: AuthScheme[];
}

export interface LauncherDescriptorsPayload {
  descriptors: HarnessDescriptor[];
  protocols: ProtocolSummary[];
}

export interface EndpointSpec {
  id: string;
  display_name?: string;
  base_url: string;
  protocol?: ProtocolID;
  protocol_routes?: Record<string, string>;
  auth?: AuthScheme;
  has_key?: boolean;
  has_headers?: boolean;
  header_names?: string[];
  has_env?: boolean;
  proxy?: string;
  no_proxy?: string;
  timeout_ms?: number;
  models?: ProviderModel[];
  preset?: string;
  source?: string;
  via_machine?: string;
  bindings?: string[];
}

export interface EndpointWriteInput {
  id?: string;
  display_name?: string;
  base_url?: string;
  protocol?: ProtocolID;
  protocol_routes?: Record<string, string>;
  auth?: string;
  api_key?: string;
  headers?: string;
  env?: string;
  proxy?: string;
  no_proxy?: string;
  timeout_ms?: number;
  models?: ProviderModel[];
  via_machine?: string;
}

export interface ValidationIssue {
  field: string;
  code: string;
  message: string;
  allowed_values?: string[];
  hint?: string;
}

const DEFAULT_EFFORTS = EFFORTS.map((e) => e.id);

export const FALLBACK_PROTOCOLS: readonly ProtocolSummary[] = [
  { id: "anthropic_messages", display_name: "Anthropic Messages", supported_auth: ["bearer", "api_key", "auto"] },
  { id: "openai_responses", display_name: "OpenAI Responses", supported_auth: ["bearer"] },
  { id: "openai_chat", display_name: "Chat Completions", supported_auth: ["bearer"] },
  { id: "google_genai", display_name: "Google GenAI", supported_auth: ["bearer", "api_key", "auto"] },
];

/** Minimal graceful fallback used only while GET /api/v1/launchers/descriptors is loading or on older hubs. */
export const FALLBACK_DESCRIPTORS: readonly HarnessDescriptor[] = [
  {
    id: "claude",
    display_name: "Claude Code",
    kind: "cli",
    supported_protocols: ["anthropic_messages"],
    default_protocol: "anthropic_messages",
    auth_schemes: ["api_key", "bearer", "auto"],
    default_auth: "api_key",
    effort_levels: DEFAULT_EFFORTS,
    supports_custom_endpoint: true,
    requires_base_url: true,
    supports_custom_headers: true,
    supports_proxy: true,
    supports_catalog_only: true,
    supports_own_service: true,
    supports_model_probe: true,
    supports_cli_args: true,
    default_own_service: "use",
    url_hint_key: "settings-providerwizard.url_gateway_hint",
    option_fields: [
      { key: "catalog_only", type: "bool", section: "models", default: false, description: "Restrict sessions strictly to the declared model list in an isolated profile." },
    ],
  },
  {
    id: "codex",
    display_name: "Codex",
    kind: "cli",
    supported_protocols: ["openai_responses"],
    default_protocol: "openai_responses",
    auth_schemes: ["bearer"],
    default_auth: "bearer",
    effort_levels: ["minimal", "low", "medium", "high", "xhigh", "max"],
    start_speeds: ["standard", "fast"],
    supports_custom_endpoint: true,
    requires_base_url: false,
    supports_custom_headers: true,
    supports_proxy: true,
    supports_catalog_only: false,
    supports_own_service: true,
    supports_model_probe: true,
    supports_cli_args: true,
    default_own_service: "use",
    url_hint_key: "settings-providerwizard.url_codex_hint",
    option_fields: [
      { key: "catalog_discovery", type: "bool", section: "advanced", default: true, description: "Probe the gateway for Codex model catalog metadata at launch." },
    ],
  },
  {
    id: "agy",
    display_name: "Antigravity",
    kind: "cli",
    supported_protocols: ["openai_chat", "google_genai"],
    default_protocol: "openai_chat",
    auth_schemes: ["bearer", "api_key"],
    default_auth: "bearer",
    effort_levels: DEFAULT_EFFORTS,
    supports_custom_endpoint: true,
    requires_base_url: false,
    supports_custom_headers: true,
    supports_proxy: true,
    supports_catalog_only: false,
    supports_own_service: false,
    supports_model_probe: true,
    supports_cli_args: true,
    default_own_service: "use",
    url_hint_key: "settings-providerwizard.url_agy_hint",
    option_fields: [
      { key: "gateway_mode", type: "enum", enum: ["gateway", "direct_byok"], default: "gateway", section: "advanced", description: "Native gateway mode (default) or direct developer BYOK." },
      { key: "tier_pro", type: "string", section: "tiers", description: "Model ID mapped to Pro tier." },
      { key: "tier_flash", type: "string", section: "tiers", description: "Model ID mapped to Flash tier." },
      { key: "tier_flash_lite", type: "string", section: "tiers", description: "Model ID mapped to Flash Lite tier." },
    ],
  },
  {
    id: "direct_api",
    display_name: "Direct API",
    kind: "direct_api",
    supported_protocols: ["anthropic_messages", "openai_responses", "openai_chat"],
    default_protocol: "anthropic_messages",
    auth_schemes: ["bearer", "api_key", "auto"],
    default_auth: "bearer",
    effort_levels: ["none", ...DEFAULT_EFFORTS],
    supports_custom_endpoint: true,
    requires_base_url: true,
    supports_custom_headers: true,
    supports_proxy: false,
    supports_catalog_only: false,
    supports_own_service: false,
    supports_model_probe: true,
    supports_cli_args: false,
    default_own_service: "use",
  },
];

export function normalizeProtocolId(raw?: string): ProtocolID {
  switch ((raw ?? "").trim().toLowerCase()) {
    case "":
      return "";
    case "messages":
    case "anthropic_messages":
      return "anthropic_messages";
    case "responses":
    case "openai_responses":
      return "openai_responses";
    case "chat":
    case "chat_completions":
    case "openai":
    case "openai_chat":
      return "openai_chat";
    case "genai":
    case "google_genai":
      return "google_genai";
    default:
      return (raw ?? "").trim().toLowerCase();
  }
}

export function legacyApiFromProtocol(p?: string): ProviderAPI {
  switch (normalizeProtocolId(p)) {
    case "openai_responses":
      return "responses";
    case "openai_chat":
      return "chat";
    case "google_genai":
      return "genai";
    default:
      return "messages";
  }
}

export function protocolLabel(raw: string, protocols: readonly ProtocolSummary[] = FALLBACK_PROTOCOLS): string {
  const norm = normalizeProtocolId(raw);
  if (norm === "openai_chat") return t("settings-providerwizard.protocol_chat");
  if (norm === "google_genai") return t("settings-providerwizard.protocol_genai");
  const found = protocols.find((p) => normalizeProtocolId(p.id) === norm);
  if (found?.display_name) return found.display_name;
  switch (norm) {
    case "anthropic_messages":
      return "Anthropic Messages";
    case "openai_responses":
      return "OpenAI Responses";
    default:
      return raw || "Anthropic Messages";
  }
}

export function harnessDisplayName(desc: HarnessDescriptor): string {
  if (desc.kind === "direct_api" || desc.id === "direct_api") return t("settings-providerwizard.direct_api");
  return desc.display_name || desc.id;
}

export function findDescriptor(
  descriptors: readonly HarnessDescriptor[],
  target: { kind?: string; agent?: string; harness?: string },
): HarnessDescriptor | undefined {
  const list = descriptors.length ? descriptors : FALLBACK_DESCRIPTORS;
  const want = (target.harness ?? "").trim().toLowerCase();
  if (want) {
    const id = want === "api" ? "direct_api" : want;
    const hit = list.find((d) => d.id.toLowerCase() === id);
    if (hit) return hit;
  }
  if (target.kind === "api" || target.kind === "direct_api") {
    return list.find((d) => d.kind === "direct_api" || d.id === "direct_api");
  }
  const agent = (target.agent ?? "").trim().toLowerCase();
  if (agent) {
    return list.find((d) => d.id.toLowerCase() === agent);
  }
  return undefined;
}

export function resolveDescriptor(
  descriptors: readonly HarnessDescriptor[],
  target: { kind?: string; agent?: string; harness?: string },
): HarnessDescriptor {
  const hit = findDescriptor(descriptors, target);
  if (hit) return hit;
  const list = descriptors.length ? descriptors : FALLBACK_DESCRIPTORS;
  if (target.kind === "api" || target.kind === "direct_api") {
    return FALLBACK_DESCRIPTORS[3]!;
  }
  return list.find((d) => d.kind === "cli") ?? list[0] ?? FALLBACK_DESCRIPTORS[0]!;
}

/** Concrete authentication schemes (excluding "auto") supported by a protocol. */
export function protocolAuthSchemes(protocol: string, protocols: readonly ProtocolSummary[] = FALLBACK_PROTOCOLS): ("bearer" | "api_key")[] {
  const norm = normalizeProtocolId(protocol);
  const found = protocols.find((p) => normalizeProtocolId(p.id) === norm)
    ?? FALLBACK_PROTOCOLS.find((p) => normalizeProtocolId(p.id) === norm);
  const raw = found?.supported_auth ?? [];
  return raw.filter((a): a is "bearer" | "api_key" => a === "bearer" || a === "api_key");
}

export function defaultProtocolFor(desc: HarnessDescriptor, baseUrl?: string): ProtocolID {
  if (desc.id === "agy" && baseUrl) {
    try {
      const host = new URL(baseUrl.trim()).hostname.toLowerCase();
      if (host === "generativelanguage.googleapis.com" || host.endsWith(".googleapis.com")) return "google_genai";
    } catch {
      // ignore partial URLs while typing
    }
  }
  return normalizeProtocolId(desc.default_protocol) || desc.supported_protocols[0] || "anthropic_messages";
}

export function effectiveProtocolFor(desc: HarnessDescriptor, protocolOrApi?: string, baseUrl?: string): ProtocolID {
  const norm = normalizeProtocolId(protocolOrApi);
  if (norm && desc.supported_protocols.some((p) => normalizeProtocolId(p) === norm)) return norm;
  return defaultProtocolFor(desc, baseUrl);
}

export function harnessEfforts(desc: HarnessDescriptor): string[] {
  return desc.effort_levels?.length ? [...desc.effort_levels] : [...DEFAULT_EFFORTS];
}

export function harnessSupportsAuthChoice(desc: HarnessDescriptor, protocol?: string): boolean {
  const norm = effectiveProtocolFor(desc, protocol);
  if (norm === "openai_responses" || norm === "openai_chat") return false;
  const concrete = (desc.auth_schemes ?? []).filter((a) => a !== "auto");
  return concrete.length > 1;
}

export function harnessURLHint(desc: HarnessDescriptor, protocol?: string): string {
  const norm = effectiveProtocolFor(desc, protocol);
  if (desc.kind === "direct_api") {
    if (norm === "openai_chat") return t("settings-providerwizard.url_chat_hint");
    if (norm === "openai_responses") return t("settings-providerwizard.url_responses_hint");
    if (norm === "google_genai") return t("settings-providerwizard.url_genai_hint");
    return t("settings-providerwizard.url_gateway_hint");
  }
  if (norm === "google_genai") return t("settings-providerwizard.url_genai_hint");
  if (norm === "openai_chat") return t("settings-providerwizard.url_chat_hint");
  if (norm === "openai_responses") return t("settings-providerwizard.url_codex_hint");
  if (desc.url_hint_key === "settings-providerwizard.url_codex_hint") return t("settings-providerwizard.url_codex_hint");
  if (desc.url_hint_key === "settings-providerwizard.url_agy_hint") return t("settings-providerwizard.url_agy_hint");
  return t("settings-providerwizard.url_gateway_hint");
}

export function harnessHeadersRuntimeKey(desc: HarnessDescriptor): string {
  if (!desc.supports_custom_headers) return "headers_runtime_unsupported";
  if (desc.kind === "direct_api") return "headers_runtime_direct";
  if (desc.id === "codex") return "headers_runtime_codex";
  if (desc.id === "agy") return "headers_runtime_agy";
  if (desc.id === "claude") return "headers_runtime_claude";
  return "headers_runtime_generic";
}

export function harnessHeadersRuntimeText(desc: HarnessDescriptor): string {
  const key = harnessHeadersRuntimeKey(desc);
  if (key === "headers_runtime_generic") return t("settings-providerwizard.headers_runtime_generic", { agent: harnessDisplayName(desc) });
  if (key === "headers_runtime_unsupported") return t("settings-providerwizard.headers_runtime_unsupported", { agent: harnessDisplayName(desc) });
  return t(`settings-providerwizard.${key}`);
}

/** Claude legacy fields that already have dedicated rich controls in ProviderWizardModels / ProviderWizardConnect. */
const DEDICATED_OPTION_KEYS = new Set([
  "opus_model", "sonnet_model", "haiku_model", "fable_model",
  "small_model", "subagent_model", "subagent_force",
  "custom_model", "custom_model_name", "custom_model_description",
  "compact_window", "max_context", "via_machine",
]);

/** Reports whether desc declares a typed option field named key. */
export function hasDescriptorOption(desc: HarnessDescriptor, key: string): boolean {
  return (desc.option_fields ?? []).some((f) => f.key === key);
}

/** Extra typed harness options rendered dynamically from the descriptor for any harness (built-in or future CLI). */
export function harnessExtraOptionFields(desc: HarnessDescriptor): OptionFieldSpec[] {
  return (desc.option_fields ?? []).filter((f) => !DEDICATED_OPTION_KEYS.has(f.key));
}

const KNOWN_OPTION_KEYS = new Set([
  "catalog_only", "catalog_discovery", "gateway_mode", "tier_pro", "tier_flash", "tier_flash_lite",
]);

export function harnessOptionLabel(field: OptionFieldSpec): string {
  if (KNOWN_OPTION_KEYS.has(field.key)) return t(`settings-providerwizard.opt_${field.key}_label`);
  return field.key.replace(/_/g, " ");
}

export function harnessOptionHint(field: OptionFieldSpec): string {
  if (KNOWN_OPTION_KEYS.has(field.key)) return t(`settings-providerwizard.opt_${field.key}_hint`);
  return field.description;
}

export function harnessOptionEnumLabel(key: string, value: string): string {
  if (key === "gateway_mode" && (value === "gateway" || value === "direct_byok")) {
    return t(`settings-providerwizard.opt_gateway_mode_${value}`);
  }
  return value;
}

export function endpointUrlForProtocol(ep: EndpointSpec, protocol?: string): string {
  const norm = normalizeProtocolId(protocol);
  if (norm && ep.protocol_routes?.[norm]) return ep.protocol_routes[norm];
  return ep.base_url;
}

/** Extracts structured field-level validation issues from an ApiError (zero secret echo). */
export function parseValidationIssues(error: unknown): ValidationIssue[] {
  if (!(error instanceof ApiError)) return [];
  const raw = error.body.issues;
  if (!Array.isArray(raw)) return [];
  const out: ValidationIssue[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const message = typeof rec.message === "string" ? rec.message : "";
    if (!message) continue;
    out.push({
      field: typeof rec.field === "string" ? rec.field : "",
      code: typeof rec.code === "string" ? rec.code : "",
      message,
      allowed_values: Array.isArray(rec.allowed_values) ? rec.allowed_values.filter((v): v is string => typeof v === "string") : undefined,
      hint: typeof rec.hint === "string" ? rec.hint : undefined,
    });
  }
  return out;
}

export async function loadLauncherDescriptors(signal?: AbortSignal): Promise<LauncherDescriptorsPayload> {
  try {
    const res = await api<{ descriptors?: HarnessDescriptor[]; protocols?: ProtocolSummary[] }>("/launchers/descriptors", {
      signal,
      isAuthContextCurrent: signal && (() => !signal.aborted),
    });
    if (Array.isArray(res?.descriptors) && res.descriptors.length > 0) {
      return {
        descriptors: res.descriptors,
        protocols: Array.isArray(res.protocols) && res.protocols.length > 0 ? res.protocols : [...FALLBACK_PROTOCOLS],
      };
    }
  } catch (e) {
    if (signal?.aborted) throw e;
    // Older hub or stub response without /launchers/descriptors falls back cleanly.
  }
  return { descriptors: [...FALLBACK_DESCRIPTORS], protocols: [...FALLBACK_PROTOCOLS] };
}

export async function listProviderEndpoints(signal?: AbortSignal): Promise<EndpointSpec[]> {
  try {
    const res = await api<{ endpoints?: EndpointSpec[] }>("/provider-endpoints", {
      signal,
      isAuthContextCurrent: signal && (() => !signal.aborted),
    });
    return Array.isArray(res?.endpoints) ? res.endpoints : [];
  } catch (e) {
    if (signal?.aborted) throw e;
    return [];
  }
}

export async function createProviderEndpoint(json: EndpointWriteInput): Promise<EndpointSpec> {
  const res = await api<{ endpoint: EndpointSpec }>("/provider-endpoints", { method: "POST", json });
  return res.endpoint;
}

export async function updateProviderEndpoint(id: string, json: EndpointWriteInput): Promise<EndpointSpec> {
  const res = await api<{ endpoint: EndpointSpec }>(`/provider-endpoints/${enc(id)}`, { method: "PUT", json });
  return res.endpoint;
}

export async function deleteProviderEndpoint(id: string): Promise<void> {
  await api(`/provider-endpoints/${enc(id)}`, { method: "DELETE" });
}
