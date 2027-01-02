import { useLayoutEffect, useRef, useState } from "react";
import { errorText } from "../../lib/api";
import { defaultProtocolFor, legacyApiFromProtocol, type EndpointSpec, type HarnessDescriptor } from "../../lib/harness-descriptors";
import { loadPresets, presetDefaultModel, type LauncherPreset, type PresetForm } from "../../lib/launcher-presets";
import { draftForm, editDraft, newPaste, pasteChoice, type EditDraft } from "../../lib/provider-paste";
import { formModel, newForm } from "../../lib/providers";
import type { SetProviderForm } from "./use-provider-wizard-form";

export const CUSTOM = "custom";
const NO_PRESET_FORM: PresetForm = { name: "", display_name: "", api_key: "", model: "" };
type Presets = { list: LauncherPreset[]; error: string };

export function useProviderWizardSelection(
  open: boolean,
  isNew: boolean,
  link: string | null,
  setF: SetProviderForm,
  onEditWith?: (name: string, draft: EditDraft) => void,
  initialChoice = "",
) {
  const [presets, setPresets] = useState<Presets | null>(null);
  const [choice, setChoice] = useState(initialChoice);
  const [pf, setPf] = useState(NO_PRESET_FORM);
  const [pasting, setPasting] = useState(isNew && !!link);
  const [paste, setPaste] = useState(() => isNew && link ? { ...newPaste(), text: link, link: true } : newPaste());
  const pasteFilled = useRef(false);
  const preset = presets?.list.find((p) => p.id === choice);

  useLayoutEffect(() => {
    if (!open || !isNew) return;
    const request = new AbortController();
    void loadPresets(request.signal).then(
      (list) => { if (!request.signal.aborted) setPresets({ list, error: "" }); },
      (error) => { if (!request.signal.aborted) setPresets({ list: [], error: errorText(error) }); },
    );
    return () => request.abort();
  }, [open, isNew]);

  function pick(id: string) {
    if (id !== choice) {
      const next = presets?.list.find((p) => p.id === id);
      // A key belongs to the endpoint for which it was typed.
      setPf({ ...NO_PRESET_FORM, model: next ? presetDefaultModel(next) : "" });
    }
    setChoice(id);
    if (id === CUSTOM && pasteFilled.current) {
      pasteFilled.current = false;
      setF(newForm());
      return true;
    }
    if (id === CUSTOM) {
      setF((x) => (x.endpoint_id ? { ...newForm(), kind: x.kind, agent: x.agent, api: x.api } : x));
    }
    return id !== choice;
  }

  function pickEndpoint(ep: EndpointSpec, preferredHarness?: HarnessDescriptor) {
    pasteFilled.current = false;
    setChoice(CUSTOM);
    const models = (ep.models ?? []).map((m) => formModel(m, true));
    setF((cur) => {
      const kind = preferredHarness ? (preferredHarness.kind === "direct_api" ? "api" : "launcher") : cur.kind;
      const agent = preferredHarness ? (preferredHarness.kind === "direct_api" ? "claude" : preferredHarness.id) : cur.agent;
      const proto = preferredHarness ? defaultProtocolFor(preferredHarness, ep.base_url) : ep.protocol;
      return {
        ...newForm(),
        endpoint_id: ep.id,
        kind,
        agent,
        api: legacyApiFromProtocol(proto),
        models,
        model: models[0]?.id ?? "",
      };
    });
  }

  const pasted = pasteChoice(paste);
  function continuePaste() {
    if (!pasted) return false;
    const { draft, action } = pasted;
    if (action.type !== "new") {
      onEditWith?.(action.provider, editDraft(draft, action.type));
      return false;
    }
    setF(draftForm(draft));
    pasteFilled.current = true;
    setChoice(CUSTOM);
    return true;
  }

  return { presets, choice, preset, pf, setPf, pasting, setPasting, paste, setPaste, pasted, pick, pickEndpoint, continuePaste };
}
