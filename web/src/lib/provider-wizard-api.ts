import { t } from "../i18n";
import { contextPolicy, samePolicy } from "./context-policy";
import { api, enc, errorText } from "./api";
import type { HarnessDescriptor } from "./harness-descriptors";
import { presetBody, presetDefaultModel, presetTestBody, type AddResult, type LauncherPreset, type PresetForm } from "./launcher-presets";
import type { PasteResult } from "./provider-paste";
import { scopeBody, type ScopeForm } from "./provider-scope";
import { probeBody, providerBody, type ProviderForm, type ProviderModel, type ProviderProbeForm, type ProviderView, type TestResult } from "./providers";
import type { Machine } from "./types";

export interface ProviderDiscovery {
  models?: ProviderModel[];
  error?: string;
}

function post<T>(path: string, json: unknown, signal?: AbortSignal) {
  return api<T>(path, { method: "POST", json, signal, isAuthContextCurrent: signal && (() => !signal.aborted) });
}

async function testProvider(json: unknown, signal: AbortSignal): Promise<TestResult> {
  try {
    return await post<TestResult>("/launchers/test", json, signal);
  } catch (error) {
    return { ok: false, ms: 0, error: errorText(error) };
  }
}

export function testGateway(form: ProviderProbeForm, stored: string | null, model: string, signal: AbortSignal, desc?: HarnessDescriptor) {
  return testProvider(probeBody(form, stored, model, desc), signal);
}

export function testPreset(preset: LauncherPreset, form: PresetForm, signal: AbortSignal) {
  return testProvider(presetTestBody(preset, form.api_key, form.model === presetDefaultModel(preset) ? "" : form.model), signal);
}

export async function discoverProvider(form: ProviderProbeForm, stored: string | null, signal: AbortSignal, desc?: HarnessDescriptor): Promise<ProviderDiscovery> {
  try {
    const { models, error } = await post<ProviderDiscovery>("/launchers/discover", probeBody(form, stored, undefined, desc), signal);
    return { models: models ?? [], error };
  } catch (error) {
    return { error: errorText(error) };
  }
}

export async function lookupProviderModel(id: string, signal: AbortSignal) {
  const result = await post<{ models?: ProviderModel[] }>("/launchers/catalog", { ids: [id] }, signal);
  return result.models ?? [];
}

export function parseProviderPaste(text: string, signal: AbortSignal) {
  return post<PasteResult>("/launchers/import/parse", { text }, signal);
}

export interface ProviderScopeDraft {
  form: ScopeForm;
  machines: Machine[];
}

export function savePreset(preset: LauncherPreset, form: PresetForm, assign: boolean, scope: ProviderScopeDraft | null) {
  return post<AddResult>("/launchers", {
    ...presetBody(preset, form, assign),
    ...(scope && scopeBody(scope.form, null, scope.machines, assign)),
  });
}

export async function saveGateway(
  form: ProviderForm,
  stored: ProviderView | null,
  clearLegacyChat: boolean,
  scope: ProviderScopeDraft | null,
  desc?: HarnessDescriptor,
) {
  const json = {
    ...providerBody(form, stored, clearLegacyChat, desc),
    ...(scope && scopeBody(scope.form, stored, scope.machines)),
  };
  const result = stored
    ? await api<{ launcher: ProviderView }>(`/launchers/${enc(stored.name)}`, { method: "PUT", json })
    : await post<{ launcher: ProviderView }>("/launchers", json);
  for (const [model, draft] of Object.entries(form.contextEdits ?? {})) {
    const saved = model ? result.launcher?.model_context_policies?.[model] : result.launcher?.context_policy;
    if (!result.launcher || !samePolicy(saved, contextPolicy(draft))) throw new Error(t("context-policy.stale"));
  }
  return result?.launcher ?? { name: form.name.trim(), display_name: form.display_name.trim() };
}
