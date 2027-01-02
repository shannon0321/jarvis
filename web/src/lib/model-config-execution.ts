// Settings-only presentation stays out of the shared API module and first-screen catalog.
import { legacyHarness } from "./harness-capabilities";
import { t } from "../i18n";
import { api, enc } from "./api";
import { MANAGER_HEADER } from "./manager-choice";
import type { CandidateUpdate } from "./model-candidates";
import { providerAgent, providerName, runtimeLabel, type ModelBinding, type ModelConfigurationBody, type ModelDraft, type ModelProvider, type ModelPurpose, type ModelPurposeBody } from "./model-config";
import { listedModeOption, PERMISSION_MODES, type ModeOption } from "./session-actions";
import type { ContextPolicy, Machine, TierContextReceipt } from "./types";

/** Older hubs omit launch; keep their known launcher purposes readable without using inheritance-group names. */
function purposeLaunch(p: ModelPurpose): ModelPurpose["launch"] {
  if (p.kind !== "launcher") return undefined;
  if (p.launch) return p.launch;
  if (p.id === "lark.agent") return "headless";
  return [p.id, p.parent].some((id) => id === "assistant" || id === "schedule" || id?.startsWith("task.")) ? "headless" : "engine";
}

function executionLabel(form: string): string {
  return form === "api" ? t("settings.direct_api") : form === "plugin" ? t("settings-nav.tab_extensions") : t(`settings-modelconfiguration.${form}`);
}

/** Whether a launcher provider on an API purpose routes via model.run (CLI) rather than an HTTP Messages gateway.
 *  A Persona-managed launcher with an empty or "messages" API always uses HTTP Messages regardless of has_key; older
 *  hubs that omit `source` fall back to `has_key` only when `api` is omitted. */
export function isModelRunLauncher(provider?: ModelProvider): boolean {
  if (provider?.kind !== "launcher") return false;
  if (provider.api === "messages") return false;
  if (provider.source === "persona") return !!provider.api;
  return provider.source !== undefined || !!provider.api || !provider.has_key;
}

export function executionForm(p: ModelPurpose, providers: ModelProvider[] = [], machines: Machine[] = []): { label: string; backend: string } {
  const provider = providers.find((v) => v.id === p.effective?.provider);
  const launch = purposeLaunch(p);
  const agent = providerAgent(provider, p.effective?.provider);
  const harness = legacyHarness(agent);
  let backend: string;
  if (p.kind === "plugin") backend = providerName(p.effective?.provider, providers) ?? "";
  // A launcher picked for an API purpose runs its CLI once per request on the main chat's computer (model.run), unless
  // it is a managed one with a Messages gateway, called over HTTP (#5823, #12027).
  else if (p.kind === "api" && isModelRunLauncher(provider)) {
    backend = harness.command ?? legacyHarness().command ?? "";
  }
  else if (p.kind === "api") backend = { messages: "Messages", responses: "Responses", chat: "Chat", genai: "GenAI" }[provider?.api || "messages"] ?? "Messages";
  else if (launch === "headless") {
    backend = harness.headless ?? runtimeLabel(agent);
  } else {
    const machine = p.machine_id ? machines.find((m) => m.id === p.machine_id) : undefined;
    // a chosen computer's Agents run in herdr, built into every computer
    backend = `${machine ? "herdr" : t("lib-agent-groups.by_machine")} · ${agent}`;
  }
  return { label: executionLabel(launch || p.kind), backend };
}

/** The description supplied by the hub in the owner's language. */
export function purposeDescription(p: Pick<ModelPurpose, "description">): string {
  return p.description?.trim() ?? "";
}

/** Move a purpose next to the purpose it follows. */
export function withPurposeAfter(catalog: ModelConfigurationBody, id: string, after: string): ModelConfigurationBody {
  const at = catalog.purposes.findIndex((p) => p.id === id);
  const row = catalog.purposes[at];
  const anchor = catalog.purposes.findIndex((p) => p.id === after);
  if (!row || anchor < 0 || at === anchor + 1) return catalog;
  const rest = catalog.purposes.filter((p) => p.id !== id);
  const to = rest.findIndex((p) => p.id === after) + 1;
  return { ...catalog, purposes: [...rest.slice(0, to), row, ...rest.slice(to)] };
}

/** The group of this page a purpose is listed in: by how it runs, with the extensions' own purposes under Extensions. */
function groupKey(p: ModelPurpose): string {
  return p.id.startsWith("extension.") || p.kind === "plugin" ? "plugin" : purposeLaunch(p) || "api";
}

export function purposeGroups(purposes: ModelPurpose[]): [string, ModelPurpose[]][] {
  return [[t("sidebar.persona_chats"), "headless"], [t("settings-modelconfiguration.agents"), "engine"], [t("settings-modelconfiguration.processing"), "api"], ["", "plugin"]].map(([name, key]): [string, ModelPurpose[]] =>
    [[name, executionLabel(key)].filter(Boolean).join(" · "), purposes.filter((p) => groupKey(p) === key)]).filter(([, rows]) => rows.length);
}

/** The purpose has a field of its own to write (an older hub sends a read-only use with `fields: []`). */
function ownFields(p: ModelPurpose): boolean {
  return (p.fields ?? []).some((field) => field === "provider" || field === "model" || field === "effort" || field === "permission_mode");
}

/** The category `p` is a use set apart from, told by the hub's data, not by id (#7980
 *  "Meeting minutes and the in-meeting conversation"): a purpose with fields of its own, no `uses` (it is a use itself),
 *  a `category_id` other than its id, and a `parent` that is a category of `purposes` (its `category_id` its own id)
 *  listed in the same group of this page. Main chat for the In-meeting conversation,
 *  Information processing for Meeting minutes. None for the categories and their read-only uses, nor for the uses of
 *  Agents (Lark /agent: they run in another group than Agents, with words of their own, `agentsOverride`) or
 *  an extension's purpose (under Extensions). */
export function setApartFrom(p: ModelPurpose, purposes: ModelPurpose[]): ModelPurpose | undefined {
  if (!ownFields(p) || p.uses?.length || !p.category_id || p.category_id === p.id || !p.parent) return undefined;
  const parent = purposes.find((c) => c.id === p.parent && c.category_id === c.id);
  return parent && groupKey(parent) === groupKey(p) ? parent : undefined;
}

/** Move each use directly after the category it follows, preserving the hub's order among the uses. */
export function withUsesAfterCategories(catalog: ModelConfigurationBody): ModelConfigurationBody {
  const uses = new Map<ModelPurpose, ModelPurpose[]>(); // each category's uses set apart, in the hub's order
  for (const p of catalog.purposes) {
    const parent = setApartFrom(p, catalog.purposes);
    if (parent) uses.set(parent, [...(uses.get(parent) ?? []), p]);
  }
  if (!uses.size) return catalog;
  const moved = new Set([...uses.values()].flat());
  const purposes = catalog.purposes.flatMap((p) => moved.has(p) ? [] : [p, ...(uses.get(p) ?? [])]);
  return purposes.every((p, i) => p === catalog.purposes[i]) ? catalog : { ...catalog, purposes };
}

// What only Model settings does with a purpose (its editor's draft, what it sends, the catalog): here, so the first
// screen's lib/model-config carries none of it (startup-preload's budget).

/** Permission mode options supported by a launcher; empty for one that lists a single mode. */
function permissionModesForLauncher(chosen: ModelProvider | undefined): ModeOption[] {
  const listed = chosen?.permission_modes;
  if (listed?.length) return listed.length >= 2 ? listed.map(listedModeOption) : [];
  return PERMISSION_MODES;
}

/** Permission mode options supported by `chosen` for a launcher-backed purpose; empty for direct API, plugin, or a
 *  launcher that lists a single mode. */
export function permissionModesForProvider(p: ModelPurpose, chosen: ModelProvider | undefined): ModeOption[] {
  if (p.kind !== "launcher" || !supportsField(p, "permission_mode")) return [];
  return permissionModesForLauncher(chosen);
}

export const modelConfiguration = (manager?: string) => api<ModelConfigurationBody>("/model-config", { headers: manager ? { [MANAGER_HEADER]: manager } : undefined });
export function draftFor(p: ModelPurpose): ModelDraft {
  const draft: ModelDraft = {
    provider: p.override?.provider ?? "",
    model: p.override?.model ?? "",
    effort: p.override?.effort ?? "",
  };
  if (p.kind === "launcher" && (supportsField(p, "permission_mode") || p.override?.permission_mode)) {
    draft.permission_mode = p.override?.permission_mode ?? "";
  }
  return draft;
}

export function chooseProvider(draft: ModelDraft, provider: string): ModelDraft {
  if (draft.provider === provider) return draft;
  const next: ModelDraft = { ...draft, provider, model: "", effort: "" };
  if ("permission_mode" in draft) next.permission_mode = "";
  return next;
}

export function supportsField(p: ModelPurpose, field: keyof ModelDraft): boolean {
  return (p.fields ?? ["provider", "model"]).includes(field);
}

/** A use of Agents the hub lets the user set apart (Lark /agent): it says so with fields of its own, and
 * follows Agents while they are empty. Other uses of a category have no fields and stay read-only. */
export function agentsOverride(p: ModelPurpose): boolean {
  return p.parent === "agent.new" && ownFields(p);
}

/** The binding says something of its own: the row says **Separately configured**. */
export function overridden(b: ModelBinding): boolean {
  return !!(b.provider || b.model || b.effort || b.speed || b.permission_mode);
}

/** A use with a record of its own under a category, told by its own data, whatever group this page lists it in and
 *  whether the catalog loaded at all: fields to write and a `category_id` other than its id (Lark /agent,
 *  a task's own use, or an extension's purpose). Empty, it follows
 *  that category. */
export function ownRecord(p: ModelPurpose): boolean {
  return ownFields(p) && !!p.category_id && p.category_id !== p.id;
}

/** The category such a use follows (`ownRecord`), as the catalog has it: its `parent` when that is a category there.
 *  Its binding is what the use runs on once its record is empty again. */
export function parentCategory(p: ModelPurpose, purposes: ModelPurpose[]): ModelPurpose | undefined {
  return ownRecord(p) && p.parent ? purposes.find((c) => c.id === p.parent && c.category_id === c.id) : undefined;
}

/** A provider that took a thinking effort before Chat support (#8779): a launcher, or a direct API connection on Messages
 *  or Responses (one that says no protocol is a Messages one). Unknown: the editor does not hold it back. */
function takesEffortProvider(v?: ModelProvider): boolean {
  return v?.kind !== "api" || v.api === "responses" || v.api === "messages" || !v.api;
}

/** Whether the editor offers a thinking effort for a draft that runs on `chosen`. A current hub lists `effort` for Chat
 *  and marks the provider `chat_effort`; without that mark, an older hub's field for Messages or Responses does not
 *  admit a different Chat provider. An effort field already supplied for any effective Chat provider remains valid.
 *  `chatEffortKnown` is another listed provider's current-hub mark: it restores Messages or Responses when the previous
 *  effective provider is missing. On an older hub that omits effort for Chat, picking Messages or Responses offers it
 *  again (#7980). */
export function effortOffered(p: ModelPurpose, chosen: ModelProvider | undefined, effective: ModelProvider | undefined, chatEffortKnown = false): boolean {
  const explicit = supportsField(p, "effort");
  const markedChat = chosen?.kind === "api" && chosen.api === "chat" && chosen.chat_effort === true;
  const field = explicit || (p.kind === "api" && !!p.fields?.includes("provider")
    && (markedChat || chatEffortKnown || (!!effective && !takesEffortProvider(effective))));
  const chat = chosen?.kind === "api" && chosen.api === "chat"
    && (chosen.chat_effort === true || (explicit && effective?.kind === "api" && effective.api === "chat"));
  return field && (chat || takesEffortProvider(chosen));
}

/** What Save sends: the revision and each field the purpose takes, explicit `null` for an empty one. `effort` says
 *  whether effort is among them, by default when the hub lists it; the editor passes `effortOffered` too. */
export function modelPatch(p: ModelPurpose, draft: ModelDraft, effort = supportsField(p, "effort"), permissionMode = supportsField(p, "permission_mode")): Record<string, string | number | null> {
  const patch: Record<string, string | number | null> = { revision: p.revision };
  for (const field of ["provider", "model", "effort"] as const) {
    if (field === "effort" ? effort : supportsField(p, field)) patch[field] = draft[field].trim() || null;
  }
  if (p.kind === "launcher" && (permissionMode || (supportsField(p, "permission_mode") && p.override?.permission_mode))) {
    patch.permission_mode = (draft.permission_mode ?? "").trim() || null;
  }
  return patch;
}

/** What the editor's reset sends (Inherit, Follow <the category>): the revision and `null` for each field the purpose
 *  takes. A use with a record of its own (`ownRecord`) goes back to following its category with explicit nulls for all
 *  fields, whatever fields the provider in effect takes now (#7980), so an effort or permission mode saved on an earlier
 *  provider goes too. */
export function resetPatch(p: ModelPurpose): Record<string, string | number | null> {
  const patch = modelPatch(p, { provider: "", model: "", effort: "", permission_mode: "" });
  if (p.fields?.includes("speed")) patch.speed = null;
  if (!ownRecord(p)) return patch;
  const cleared: Record<string, string | number | null> = { ...patch, provider: null, model: null, effort: null };
  if (p.kind === "launcher" && supportsField(p, "permission_mode")) cleared.permission_mode = null;
  return cleared;
}

export function saveTierSpeed(manager: string, profile: string, version: string, tier: string, speed: string) {
  return api<{ profile: string; tier: string; speed: string }>(`/model-config/tiers/${enc(tier)}/speed`, {
    method: "PATCH", json: { profile, version, speed }, headers: manager ? { [MANAGER_HEADER]: manager } : undefined,
  });
}

export function saveTierContext(manager: string, profile: string, version: string, tier: string, context_policy: ContextPolicy) {
  return api<TierContextReceipt>(`/model-config/tiers/${enc(tier)}/context`, {
    method: "PATCH", json: { profile, version, context_policy }, headers: manager ? { [MANAGER_HEADER]: manager } : undefined,
  });
}

export function saveModelPurpose(p: ModelPurpose, patch: Record<string, string | number | null | CandidateUpdate | ContextPolicy>, manager?: string): Promise<ModelPurposeBody> {
  return api(`/model-config/purposes/${enc(p.id)}`, { method: "PATCH", json: patch, headers: manager ? { [MANAGER_HEADER]: manager } : undefined });
}

export function providersFor(p: ModelPurpose, providers: ModelProvider[]): ModelProvider[] {
  const candidates = providers.filter((provider) =>
    p.provider_ids ? p.provider_ids.includes(provider.id) : provider.kind === p.kind,
  );
  return candidates.filter((provider) => !provider.hidden || provider.id === p.override?.provider || provider.id === p.effective?.provider);
}
