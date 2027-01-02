import { useState, type RefObject } from "react";
import { contextError } from "../../lib/context-errors";
import { parseValidationIssues, type HarnessDescriptor, type ValidationIssue } from "../../lib/harness-descriptors";
import { assignByDefault, presetRunsClaude, presetTitle, type AddResult, type LauncherPreset, type PresetForm } from "../../lib/launcher-presets";
import { forgetProviderNames, providerTitle } from "../../lib/provider-names";
import { saveGateway, savePreset, type ProviderScopeDraft } from "../../lib/provider-wizard-api";
import type { ProviderForm, ProviderView, TestResult } from "../../lib/providers";
import { mainChatWorks, currentReadiness, readinessChanged, readinessSettled } from "../../lib/readiness";

export type AddedProvider = { result: AddResult; asked: boolean; fallback: string; direct: boolean };

type SaveRequest =
  | { type: "preset"; preset: LauncherPreset; form: PresetForm; hubNames: boolean; assign: boolean | null; test: TestResult | null }
  | { type: "gateway"; form: ProviderForm; old: ProviderView | null; clearLegacyChat: boolean; descriptor?: HarnessDescriptor };

type SaveState =
  | { type: "idle" | "saving" }
  | { type: "error"; error: string; issues: ValidationIssue[] }
  | { type: "added"; added: AddedProvider };

const NO_ISSUES: readonly ValidationIssue[] = [];

export function useProviderWizardSave(opening: RefObject<AbortSignal | null>, onSaved: () => void) {
  const [state, setState] = useState<SaveState>({ type: "idle" });

  async function save(request: SaveRequest, scope: ProviderScopeDraft | null, onGatewaySaved: (name: string) => void) {
    const signal = opening.current;
    if (!signal || state.type === "saving") return;

    setState({ type: "saving" });
    try {
      if (request.type === "preset") {
        const { preset, form, hubNames, assign, test } = request;
        const direct = !presetRunsClaude(preset);
        if (!direct) await readinessSettled();
        if (signal.aborted) return;
        const asked = !direct && hubNames && (assign ?? assignByDefault(mainChatWorks(currentReadiness()), test));
        const result = await savePreset(preset, form, asked, scope);
        refresh();
        if (!signal.aborted) {
          const fallback = form.display_name.trim() || form.name.trim() || presetTitle(preset);
          setState({ type: "added", added: { result, asked, fallback, direct } });
        }
      } else {
        const launcher = await saveGateway(request.form, request.old, request.clearLegacyChat, scope, request.descriptor);
        refresh();
        if (!signal.aborted) {
          setState({ type: "idle" });
          onGatewaySaved(providerTitle(launcher));
        }
      }
    } catch (error) {
      if (!signal.aborted) {
        const issues = parseValidationIssues(error);
        setState({ type: "error", error: issues.length ? "" : contextError(error), issues });
      }
    }
  }

  function refresh() {
    forgetProviderNames();
    onSaved();
    void readinessChanged();
  }

  return {
    save,
    busy: state.type === "saving",
    error: state.type === "error" ? state.error : "",
    issues: state.type === "error" ? state.issues : NO_ISSUES,
    added: state.type === "added" ? state.added : null,
    clearSaveError: () => setState((current) => current.type === "error" ? { type: "idle" } : current),
  };
}
