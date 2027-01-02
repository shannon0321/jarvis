import { useCallback, useLayoutEffect, useState, type Dispatch, type RefObject, type SetStateAction } from "react";
import { defaultProtocolFor, FALLBACK_DESCRIPTORS, legacyApiFromProtocol, type EndpointSpec, type HarnessDescriptor } from "../../lib/harness-descriptors";
import { withEditDraft, type EditDraft } from "../../lib/provider-paste";
import { newScope, scopeFromView } from "../../lib/provider-scope";
import { withAutoTiers } from "../../lib/provider-tiers";
import { lookupProviderModel } from "../../lib/provider-wizard-api";
import { fillFromCatalog, filterModelsForHarness, formFromView, formModel, newForm, withoutAutoAuth, type FormModel, type ProviderForm, type ProviderView } from "../../lib/providers";

export type SetProviderForm = Dispatch<SetStateAction<ProviderForm>>;

export function endpointBoundForm(ep: EndpointSpec, preferredHarness: HarnessDescriptor): ProviderForm {
  const isDirect = preferredHarness.kind === "direct_api";
  const proto = defaultProtocolFor(preferredHarness, ep.base_url);
  const models = filterModelsForHarness((ep.models ?? []).map((m) => formModel(m, true)), preferredHarness);
  return {
    ...newForm(),
    endpoint_id: ep.id,
    kind: isDirect ? "api" : "launcher",
    agent: isDirect ? "" : preferredHarness.id,
    api: legacyApiFromProtocol(proto),
    models,
    model: models[0]?.id ?? "",
  };
}

export function useProviderWizardForm(
  old: ProviderView | null,
  draft: EditDraft | null,
  autoAuth: boolean,
  opening: RefObject<AbortSignal | null>,
  descriptors: readonly HarnessDescriptor[] = FALLBACK_DESCRIPTORS,
  initialBound?: { ep: EndpointSpec; harness: HarnessDescriptor } | null,
) {
  const [form, setForm] = useState(() => {
    if (!old) {
      return initialBound ? withAutoTiers(endpointBoundForm(initialBound.ep, initialBound.harness)) : newForm();
    }
    const stored = formFromView(old, descriptors);
    return withAutoTiers(draft ? withEditDraft(stored, draft) : stored);
  });
  const [scope, setScope] = useState(() => scopeFromView(old) ?? newScope());
  const [clearLegacyChat, setClearLegacyChat] = useState(false);
  const f = autoAuth ? form : withoutAutoAuth(form);

  useLayoutEffect(() => {
    if (!autoAuth) setForm(withoutAutoAuth);
  }, [autoAuth]);

  const setF = useCallback<SetProviderForm>((update) => {
    setForm((current) => {
      const before = autoAuth ? current : withoutAutoAuth(current);
      const next = typeof update === "function" ? update(before) : update;
      return withAutoTiers(autoAuth ? next : withoutAutoAuth(next));
    });
  }, [autoAuth]);
  const set = <K extends keyof ProviderForm>(key: K) => (value: ProviderForm[K]) => setF((current) => ({ ...current, [key]: value }));

  function updateModel(index: number, patch: Partial<FormModel>) {
    setF((current) => {
      const models = current.models.map((model, i) => i === index ? { ...model, ...patch } : model);
      const model = models.some((m) => m.checked && m.id === current.model) ? current.model : models.find((m) => m.checked)?.id ?? "";
      return { ...current, models, model };
    });
  }

  function makeDefault(index: number) {
    setF((current) => ({
      ...current,
      model: current.models[index].id,
      models: current.models.map((model, i) => i === index ? { ...model, checked: true } : model),
    }));
  }

  async function addModel(id: string) {
    const known = f.models.some((model) => model.id === id);
    setF((current) => current.models.some((model) => model.id === id)
      ? { ...current, models: current.models.map((model) => model.id === id ? { ...model, checked: true } : model) }
      : { ...current, models: [...current.models, formModel({ id })], model: current.model || id });
    const signal = opening.current;
    if (known || !signal) return;
    try {
      const found = await lookupProviderModel(id, signal);
      if (found.length) setF((current) => signal.aborted ? current : {
        ...current,
        models: fillFromCatalog(current.models, found, current.kind === "api" && current.api === "chat"),
      });
    } catch {
      // A hub without a catalog leaves the model as typed.
    }
  }

  return { f, setF, set, scope, setScope, clearLegacyChat, setClearLegacyChat, updateModel, makeDefault, addModel };
}
