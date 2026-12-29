// Every use of a model, for Settings › Models' Advanced: what it runs on now, how it inherits that, its status and its last
// 7 days' calls, and the editor of each with all it takes. The page's first half (settings/models) leads with the few that
// people ask about and shares this configuration.
import { Select } from "../../ui/Select";
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, errorText } from "../../lib/api";
import {
  providerAgent, providerName, modelPurpose, modelSummary, usageTokens,
  type ModelBinding, type ModelConfigurationBody, type ModelDraft, type ModelProvider, type ModelPurpose, type ModelPurposeBody,
} from "../../lib/model-config";
import {
  agentsOverride, chooseProvider, draftFor, effortOffered, executionForm, setApartFrom, isModelRunLauncher, modelConfiguration, modelPatch, overridden,
  ownRecord, parentCategory, permissionModesForProvider, providersFor, purposeDescription, purposeGroups, resetPatch, saveModelPurpose, supportsField, withPurposeAfter,
  withUsesAfterCategories,
} from "../../lib/model-config-execution";
import { USE } from "../../lib/model-uses";
import { BYPASS_MODE, BYPASS_WARNING, modeTitle } from "../../lib/session-actions";
import { cliEfforts, effortChoices, savedEffort, takesEffort } from "../../lib/launcher-models";
import { useStore } from "../../lib/store";
import { formatTokens } from "../../lib/tokens";
import { formatNumber, t } from "../../i18n";
import { Button, Dialog, IconButton, Loading, toast } from "../../ui/atoms";
import { Group, Pill, Row } from "./SettingsParts";
import { ChatEffortSelect, chatEffortState } from "./ChatEffortSelect";
import { ModelPicker, useLauncherModels } from "./ModelBindingPickers";
import { candidateDraft, candidateProblem, candidateProviders, candidateUpdate, type CandidateDraft } from "../../lib/model-candidates";
import { ExtensionCandidates } from "./ExtensionCandidates";

const UNVERIFIED_STATUS = "未验证"; // i18n-ignore: stable wire sentinel, not user-facing text.

function agentsOverrideStatus(binding: ModelBinding): string {
  return overridden(binding)
    ? t("settings-modelconfiguration.separately_configured")
    : t("settings-modelconfiguration.follow_agents");
}

/** A use set apart from its category (#7980): **Separately configured** with anything of its own, else **Follows <the
 *  category>**, using the category's name from the catalog. */
function categoryStatus(binding: ModelBinding, category: ModelPurpose): string {
  return overridden(binding)
    ? t("settings-modelconfiguration.separately_configured")
    : t("settings-modelconfiguration.follows", { name: category.name });
}

export interface LoadedConfiguration {
  data: ModelConfigurationBody | null;
  error: string;
  load: () => Promise<void>;
}

/** The manager's model configuration ("": not known yet), and reading it again. */
export function useModelConfiguration(manager: string): LoadedConfiguration {
  const [data, setData] = useState<ModelConfigurationBody | null>(null);
  const [error, setError] = useState("");
  // Each load's number: only the latest one's answer is shown, so an older GET still on its way (the first one, a
  // Refresh) cannot put back what a save's reload has just replaced.
  const loads = useRef(0);
  const load = useCallback(async () => {
    if (!manager) return;
    const at = ++loads.current;
    try {
      const catalog = await modelConfiguration(manager);
      if (at !== loads.current) return;
      setData(withPurposeAfter(withUsesAfterCategories(catalog), USE.main, USE.chats));
      setError("");
    } catch (e) {
      if (at !== loads.current) return;
      setError(e instanceof ApiError && e.status === 404 ? t("settings-modelconfiguration.unsupported") : errorText(e));
    }
  }, [manager]);
  useEffect(() => { void load(); }, [load]);
  return { data, error, load };
}

export function ModelConfiguration({ manager, config: { data, error, load }, open, onOpen }: { manager: string; config: LoadedConfiguration; open: string | null; onOpen: (id: string | null) => void }) {
  const groups = useMemo(() => purposeGroups(data?.purposes ?? []), [data]);
  const sourceName = (id?: string) => data?.purposes.find((p) => p.id === id)?.name ?? id;
  const categoryOf = (p: ModelPurpose) => data ? setApartFrom(p, data.purposes) : undefined;
  return (
    <>
      <div className="mb-3 flex items-center gap-2">
        <h3 className="min-w-0 flex-1 text-sm font-semibold text-ink">{t("settings-models.all_uses")}</h3>
        <IconButton icon="retry" label={t("settings-modelconfiguration.refresh")} onClick={() => void load()} />
      </div>
      {!data && !error && <Loading />}
      {error && <p role="alert" className="mb-4 text-[13px] text-red">{error}</p>}
      {data && groups.length === 0 && <p className="py-10 text-center text-[13px] text-ink-3">{t("settings-modelconfiguration.no_purposes")}</p>}
      {groups.map(([group, purposes]) => (
        <Group key={group} title={group}>
          {purposes.map((p) => <PurposeRow key={p.id} purpose={p} providers={data?.providers ?? []} sourceName={sourceName} category={categoryOf(p)} onOpen={() => onOpen(p.id)} />)}
        </Group>
      ))}
      <PurposeEditor manager={manager} key={open} id={open} sourceName={sourceName} catalog={data?.purposes} onClose={() => onOpen(null)} onSaved={() => void load()} />
    </>
  );
}

/** A use: what it runs on, how it inherits, its status and its last 7 days' calls; a press opens its editor. */
function PurposeRow({ purpose: p, providers, sourceName, category, onOpen }: { purpose: ModelPurpose; providers: ModelProvider[]; sourceName: (id?: string) => string | undefined; category?: ModelPurpose; onOpen: () => void }) {
  const machines = useStore((s) => s.machines);
  const form = executionForm(p, providers, machines);
  const directAPI = p.kind === "api" && !ownRecord(p) && providers.find((v) => v.id === p.effective.provider)?.kind === "api";
  const status = directAPI && p.status === UNVERIFIED_STATUS ? "" : p.status;
  const inheritance = agentsOverride(p) ? (overridden(p.override) ? agentsOverrideStatus(p.override) : t("settings-modelconfiguration.lark_headless_inheritance"))
    : category ? categoryStatus(p.override, category)
    : p.inherited_from ? t("settings-modelconfiguration.follows", { name: sourceName(p.inherited_from) ?? "" })
    : !p.status ? t("settings-modelconfiguration.custom") : "";
  const description = purposeDescription(p);
  const name = p.id === "agent.new" ? t("newagent.title") : p.name;
  const summary = modelSummary(p, providers);
  const permissionMode = p.effective?.permission_mode;
  // the last 7 days' calls and tokens (#10498): which tokens, and the rest, in the line's tooltip
  const usage = p.usage?.calls ? p.usage : undefined;
  const breakdown = (p.usage_breakdown ?? []).filter((item) => item.calls > 0);
  const usageDetail = usage ? t("settings-modelconfiguration.usage_detail", {
    input: formatTokens(usage.input_tokens), output: formatTokens(usage.output_tokens), cache_write: formatTokens(usage.cache_creation_input_tokens),
    cache_read: formatTokens(usage.cache_read_input_tokens), failures: formatNumber(usage.failures),
  }) : "";
  const hint = <>
    {/* what the purpose is for, right under its name (#5806); the model and how it runs follow */}
    {description && <div data-testid="purpose-description" className="mb-1 whitespace-normal">{description}</div>}
    <div className="truncate">{p.kind === "launcher" && permissionMode ? `${summary} · ${modeTitle(permissionMode)}` : summary}</div>
    <div className="mt-1 flex flex-wrap items-center gap-1.5">
      <Pill wrap>{form.label} · {form.backend}</Pill>
      {inheritance && <span className="whitespace-normal">{inheritance}</span>}
      {status && <span>{status}</span>}
    </div>
    {usage && <div data-testid="purpose-usage" className="mt-1 truncate tabular-nums" title={usageDetail}>
      {t("settings-modelconfiguration.usage", { count: usage.calls, calls: formatNumber(usage.calls), tokens: formatTokens(usageTokens(usage)) })}
    </div>}
    {breakdown.length > 0 && (
      <div data-testid="purpose-usage-breakdown" className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 whitespace-normal text-[11px] tabular-nums text-ink-3">
        {breakdown.map((item) => (
          <span key={item.id} className="inline-flex items-baseline gap-1">
            <span className="font-medium text-ink-2">{item.name}</span>
            <span>{t("settings-modelconfiguration.usage_breakdown_item", { count: item.calls, calls: formatNumber(item.calls), tokens: formatTokens(usageTokens(item)) })}</span>
            {(item.failures ?? 0) > 0 && (
              <span className="text-red">{t("settings-modelconfiguration.usage_breakdown_failures", { count: item.failures!, failures: formatNumber(item.failures!) })}</span>
            )}
          </span>
        ))}
      </div>
    )}
  </>;
  return <div data-model-purpose={p.id}><Row label={name} onClick={onOpen} wrapHint hint={hint} /></div>;
}

const inputClass = "h-9 w-full rounded-control bg-field px-3 text-[13px] text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

function PurposeEditor({ manager, id, sourceName, catalog, onClose, onSaved }: {
  manager: string; id: string | null; sourceName: (id?: string) => string | undefined;
  /** The page's catalog, when it loaded: the category a use follows, its name and its binding. */
  catalog?: ModelPurpose[]; onClose: () => void; onSaved: () => void;
}) {
  const alive = useRef(true);
  const loads = useRef(0);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const [data, setData] = useState<ModelPurposeBody | null>(null);
  const [linkedParent, setLinkedParent] = useState<ModelPurpose>();
  const [draft, setDraft] = useState<ModelDraft>({ provider: "", model: "", effort: "" });
  const [candidateEdits, setCandidateEdits] = useState<CandidateDraft>();
  const [error, setError] = useState("");
  const [conflict, setConflict] = useState(false);
  const [busy, setBusy] = useState(false);
  const [picking, setPicking] = useState(false);
  const [query, setQuery] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const machines = useStore((s) => s.machines);
  const load = async () => {
    if (!id) return;
    const at = ++loads.current;
    try {
      const r = await modelPurpose(id, manager);
      if (!alive.current || at !== loads.current) return;
      // A direct link can outlive the catalog request. A saved model override hides the parent model that clearing it
      // will inherit, so load that parent before offering model-specific efforts; failure keeps the retry visible.
      const parent = !catalog && r.purpose.override.model && r.purpose.parent
        ? (await modelPurpose(r.purpose.parent, manager)).purpose : undefined;
      if (!alive.current || at !== loads.current) return;
      setLinkedParent(parent);
      setData(r);
      setDraft(draftFor(r.purpose));
      setCandidateEdits(candidateDraft(r.purpose));
      setError("");
      setConflict(false);
    } catch (e) {
      if (!alive.current || at !== loads.current) return;
      setError(errorText(e));
    }
  };
  useEffect(() => { void load(); }, [id]);

  const p = data?.purpose;
  const candidates = p ? providersFor(p, data.providers) : [];
  const directCandidates = p && candidateEdits ? candidateProviders(p, data.providers) : [];
  const candidateChange = p?.candidates && candidateEdits && candidateUpdate(p.candidates, candidateEdits);
  const candidateError = p?.candidates && candidateEdits ? candidateProblem(p.candidates, candidateEdits, directCandidates) : "";
  // The draft names no provider of its own: once saved it runs on what it follows. While nothing is overridden that is
  // what is in effect; with an override, the binding of the category a use with a record of its own follows (from the
  // page's catalog), as the reset makes it (#7980). Without that, what is in effect, as before.
  const parent = (p && catalog ? parentCategory(p, catalog) : undefined)
    ?? (linkedParent?.id === p?.parent ? linkedParent : undefined);
  const following = !!p && overridden(p.override) && !!parent;
  const runsOn = draft.provider || (following ? parent?.effective?.provider : p?.effective?.provider);
  const chosen = data?.providers.find((v) => v.id === runsOn);
  // a use set apart from its category (#7980): follows it by name, and goes back to it. Its empty draft follows that
  // category's binding and its effort goes by effortOffered.
  const category = p && catalog ? setApartFrom(p, catalog) : undefined;
  const follow = category ? t("settings-modelconfiguration.follow_category", { name: category.name }) : "";
  const writable = p && (["provider", "model", "effort", "permission_mode"] as const).some((field) => supportsField(p, field));
  const effectiveProvider = data?.providers.find((v) => v.id === p?.effective?.provider);
  // by the provider the draft runs on, not only by the fields the hub sent for the one in effect
  const effortAllowed = !!p && effortOffered(p, chosen, effectiveProvider, !!data?.providers.some((provider) => provider.chat_effort === true));
  const listProvider = chosen?.kind === "launcher" && supportsField(p!, "model") ? chosen.id : "";
  const { list: launcherList, reload: reloadList, hasPicker: picker } = useLauncherModels(listProvider, {
    manager,
    machine: p?.machine_id,
    onProviderChange: () => { setPicking(false); setQuery(""); },
  });
  // Left empty, the model is inherited while the provider is too (what runs now when nothing here is set; with an
  // override, the category's); with a provider picked here it is that provider's default (the list's "Default").
  // An own record that names its parent's provider still inherits an empty model or effort from that parent. Another
  // provider starts from its own default. Use the current draft, not the saved override being cleared.
  const sameParentProvider = !draft.provider || draft.provider === parent?.effective?.provider;
  const sameEffectiveProvider = !draft.provider || draft.provider === p?.effective?.provider;
  const inheritedModel = following
    ? sameParentProvider ? parent?.effective?.model : undefined
    : sameEffectiveProvider && !p?.override?.model ? p?.effective?.model : undefined;
  const inherited: ModelBinding = inheritedModel ? { model: inheritedModel } : {};
  const effortModel = draft.model.trim() || inheritedModel || chosen?.model || p?.effective?.model || "";
  const inheritedEffort = following
    ? sameParentProvider ? parent?.effective?.effort : undefined
    : sameEffectiveProvider && !p?.override.effort ? p?.effective?.effort : undefined;
  const chatEffort = chosen?.kind === "api" && chosen.api === "chat" ? chatEffortState(chosen, effortModel) : undefined;
  const chosenAgent = (launcherList.provider === listProvider && launcherList.list?.agent) || providerAgent(chosen, runsOn);
  const permissionModes = p ? permissionModesForProvider(p, chosen) : [];
  const currentPermissionMode = p ? p.effective?.permission_mode : undefined;
  const inheritedPermissionMode = following
    ? sameParentProvider ? parent?.effective?.permission_mode : undefined
    : sameEffectiveProvider && !p?.override?.permission_mode ? p?.effective?.permission_mode : undefined;
  const codexRunLauncher = p?.kind === "api" && isModelRunLauncher(chosen) && chosenAgent === "codex";
  const usualEfforts = codexRunLauncher ? ["off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"]
    : p?.kind === "api" ? ["off", "low", "medium", "high", "xhigh", "max"] : ["low", "medium", "high", "xhigh", "max"];
  const runsList = launcherList.status === "ready" ? launcherList.list : undefined;
  const modelEfforts = runsList && takesEffort(runsList, cliEfforts(runsList.agent)) ? effortChoices(runsList, draft.model, inherited, usualEfforts) : usualEfforts;
  const listedEfforts = codexRunLauncher && !modelEfforts.includes("off") ? ["off", ...modelEfforts] : modelEfforts;
  const previewForm = p ? executionForm({ ...p, effective: { ...p.effective, provider: runsOn } }, data?.providers, machines) : undefined;
  const listMachine = machines.find((m) => m.id === launcherList.machine)?.name ?? launcherList.machine;
  const edited = !!candidateChange || !!p && JSON.stringify(draft) !== JSON.stringify(draftFor(p));
  const canSave = !!(writable || candidateChange) && !conflict && !(candidateChange && candidateError);
  // The binding reset saves immediately. Keep a pending candidate draft until Save or Cancel.
  const canReset = writable && !conflict && !candidateChange;
  const save = async (restore = false) => {
    if (!p || busy || !(restore ? canReset : canSave)) return;
    setBusy(true);
    setError("");
    try {
      // one patch: the reset's (a use with a record of its own clears all three whatever this page grouped it under),
      // else the draft's fields, effort with them where the provider it runs on takes one
      const permissionAllowed = permissionModes.length > 0;
      const patch = restore ? resetPatch(p) : modelPatch(p, draft, effortAllowed, permissionAllowed);
      // Editing only the candidate order must not rewrite an independently inherited binding.
      const bindingUnchanged = !restore && candidateChange && JSON.stringify(patch) === JSON.stringify(modelPatch(p, draftFor(p), effortAllowed, permissionAllowed));
      const changes = !restore && candidateChange ? { ...(bindingUnchanged ? { revision: p.revision } : patch), candidates: candidateChange } : patch;
      const r = await saveModelPurpose(p, changes, manager);
      if (!alive.current) return;
      setData(r);
      setDraft(draftFor(r.purpose));
      toast(restore ? t("settings-modelconfiguration.restored") : t("settings-modelconfiguration.saved"), "ok");
      onSaved();
      onClose();
    } catch (e) {
      const changed = e instanceof ApiError && e.status === 409;
      setConflict(changed);
      setError(changed ? t("settings-modelconfiguration.conflict") : errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const reset = <Button tone="quiet" disabled={busy || !canReset} onClick={() => void save(true)}>{follow || t("settings-modelconfiguration.restore")}</Button>;
  const actions = <>
    <Button tone="quiet" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
    <Button tone="primary" busy={busy} disabled={!canSave} onClick={() => void save()}>{t("common.save")}</Button>
  </>;
  return (
    <Dialog open={id !== null} onClose={() => { if (!busy) onClose(); }} held={edited} width={480} title={p?.name ?? t("settings-modelconfiguration.dialog_title")}
      footer={category
        // "Follow Information processing" (#7980) is longer than "Inherit": where the three do not fit on one line (a
        // phone, Large text) the reset takes a line of its own above Cancel and Save, its words whole (labels never wrap)
        ? <div data-editor-footer className="flex min-w-0 flex-1 flex-wrap items-center gap-2">{reset}<div className="ml-auto flex gap-2">{actions}</div></div>
        : <>{reset}<span className="flex-1" />{actions}</>}
    >
      {!p && !error && <Loading />}
      {p && <div className="flex flex-col gap-4">
        {category && <p className="text-label text-ink-3">{categoryStatus(p.override, category)}</p>}
        {p.candidates && candidateEdits && <ExtensionCandidates setting={p.candidates} draft={candidateEdits} providers={directCandidates}
          busy={busy} problem={candidateError} onChange={setCandidateEdits} />}
        <Group title={t("settings-modelconfiguration.effective")} footer={p.inherited_from ? t("settings-modelconfiguration.inherited_from", { name: sourceName(p.inherited_from) ?? "" }) : t("settings-modelconfiguration.effective_footer")}>
          <Row label={t("settings-modelconfiguration.provider")} mono><span className="max-w-[220px] truncate">{providerName(p.effective?.provider, data?.providers) ?? t("settings-modelconfiguration.not_configured")}</span></Row>
          <Row label={t("settings-modelconfiguration.model")} mono><span className="max-w-[220px] truncate">{p.effective?.model || t("settings-modelconfiguration.provider_default")}</span></Row>
          {p.kind === "launcher" && currentPermissionMode && <Row label={t("settings-modelconfiguration.permission_mode")}><span>{modeTitle(currentPermissionMode)}</span></Row>}
          {p.status && <Row label={t("settings-modelconfiguration.status")}><Pill>{p.status}</Pill></Row>}
        </Group>
        {supportsField(p, "provider") && <div>
          <label className="block">
            <span className="mb-1 block text-[12px] font-medium text-ink-2">{t("settings-modelconfiguration.model_provider")}</span>
            <Select className="w-full" value={draft.provider} disabled={busy} onChange={(provider) => setDraft((d) => chooseProvider(d, provider))}
              options={[
                { value: "", label: follow || t("settings-modelconfiguration.follow_default") },
                ...(draft.provider && !candidates.some((v) => v.id === draft.provider) ? [{
                  value: draft.provider,
                  label: draft.provider.startsWith("legacy.") ? t("settings-modelconfiguration.not_configured")
                    : t("settings-modelconfiguration.provider_unavailable", { id: providerName(draft.provider, data?.providers) ?? draft.provider }),
                }] : []),
                ...candidates.map((v) => ({ value: v.id, label: v.hidden ? t("settings-modelconfiguration.provider_hidden", { name: v.name }) : v.name })),
              ]} />
          </label>
          {/* the In-meeting conversation: why only these providers are offered (#7980) */}
        </div>}
        {previewForm && <div data-execution-preview><Pill wrap>{previewForm.label} · {previewForm.backend}</Pill></div>}
        {supportsField(p, "model") && <div className="block">
          <span className="mb-1 block text-[12px] font-medium text-ink-2">{t("settings-modelconfiguration.specific_model")}</span>
          {picker ? <div inert={busy}><Suspense fallback={<Loading />}><ModelPicker
            models={launcherList}
            model={draft.model}
            followed={inherited}
            open={picking}
            onToggle={() => setPicking((o) => !o)}
            query={query}
            onQuery={setQuery}
            search={search}
            onPick={(id) => {
              setDraft((d) => ({ ...d, model: id }));
              setPicking(false);
              setQuery("");
            }}
            onReload={reloadList}
            custom
            failedNote={t("settings-modelconfiguration.list_failed")}
          /></Suspense></div> : <input aria-label={t("settings-modelconfiguration.specific_model")} className={`${inputClass} font-mono`} value={draft.model} disabled={busy}
            placeholder={(following && inherited.model) || chosen?.model || p.effective?.model || t("settings-modelconfiguration.follow_default")}
            spellCheck={false} autoComplete="off" onChange={(e) => setDraft((d) => ({ ...d, model: e.target.value }))} />}
          <span className="mt-1 block text-[11px] text-ink-3">
            {!picker ? t("settings-modelconfiguration.field_hint")
              : listMachine ? (draft.provider ? t("settings-modelconfiguration.picker_hint_provider_machine", { machine: listMachine }) : t("settings-modelconfiguration.picker_hint_inherit_machine", { machine: listMachine }))
              : draft.provider ? t("settings-modelconfiguration.picker_hint_provider") : t("settings-modelconfiguration.picker_hint_inherit")}
          </span>
          {launcherList.status === "error" && (
            <span role="alert" className="mt-1 flex items-center gap-2 text-[11px] text-ink-3">
              <span className="min-w-0 truncate" title={launcherList.error}>{t("settings-modelconfiguration.list_error", { error: launcherList.error ?? "" })}</span>
              <button type="button" onClick={reloadList} className="shrink-0 font-medium whitespace-nowrap text-accent-ink hover:underline">{t("settings-modelconfiguration.retry")}</button>
            </span>
          )}
        </div>}
        {effortAllowed && (chatEffort ? <ChatEffortSelect state={chatEffort} value={draft.effort} inherited={inheritedEffort} disabled={busy}
          onChange={(effort) => setDraft((d) => ({ ...d, effort }))} /> : <label className="block">
          <span className="mb-1 block text-[12px] font-medium text-ink-2">{t("settings-modelconfiguration.effort")}</span>
          <input className={inputClass} value={draft.effort} disabled={busy} placeholder={(following && !draft.provider ? parent?.effective?.effort : p.effective?.effort) || t("settings-modelconfiguration.follow_default")} list="model-efforts"
            onChange={(e) => setDraft((d) => ({ ...d, effort: e.target.value }))} />
          <datalist id="model-efforts">{listedEfforts.map((v) => <option key={v} value={v} />)}</datalist>
          {runsList && draft.effort && !listedEfforts.includes(draft.effort) && <span role="status" className="mt-1 block text-submeta text-ink-2">{savedEffort(draft.effort, runsList, listedEfforts)}</span>}
        </label>)}
        {permissionModes.length > 0 && <label className="block">
          <span className="mb-1 block text-label font-medium text-ink-2">{t("settings-modelconfiguration.permission_mode")}</span>
          <Select data-permission-mode-select className="w-full" value={draft.permission_mode ?? ""} disabled={busy}
            onChange={(permission_mode) => setDraft((d) => ({ ...d, permission_mode }))}
            options={[
              { value: "", label: inheritedPermissionMode ? t("settings-modelconfiguration.permission_mode_inherit", { mode: modeTitle(inheritedPermissionMode) }) : t("settings-modelconfiguration.follow_default") },
              ...(draft.permission_mode && !permissionModes.some((m) => m.id === draft.permission_mode)
                ? [{ value: draft.permission_mode, label: modeTitle(draft.permission_mode) }] : []),
              ...permissionModes.map((m) => ({ value: m.id, label: m.title })),
            ]} />
          <span className={`mt-1 block text-submeta ${draft.permission_mode === BYPASS_MODE ? "text-red" : "text-ink-3"}`}>
            {draft.permission_mode === BYPASS_MODE
              ? BYPASS_WARNING
              : permissionModes.find((m) => m.id === draft.permission_mode)?.detail ?? t("settings-modelconfiguration.permission_mode_hint")}
          </span>
        </label>}
        <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-modelconfiguration.save_note")}</p>
      </div>}
      {error && <p role="alert" className="mt-3 text-[12px] text-red">{error}</p>}
      {(conflict || (!p && error)) && <Button tone="secondary" disabled={busy} onClick={() => void load()}>{conflict ? t("settings-modelconfiguration.reload_discard") : t("settings-modelconfiguration.retry")}</Button>}
    </Dialog>
  );
}
