import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  defaultProtocolFor,
  harnessDisplayName,
  harnessExtraOptionFields,
  harnessURLHint,
  legacyApiFromProtocol,
  resolveDescriptor,
  type EndpointSpec,
  type HarnessDescriptor,
  type ProtocolSummary,
  type ValidationIssue,
} from "../../lib/harness-descriptors";
import { assignByDefault, displayNameProblem, launcherNameProblem } from "../../lib/launcher-presets";
import { providerModels, type AgentModel } from "../../lib/launcher-models";
import { useChosenManager, useKnownDefault } from "../../lib/manager-choice";
import { providerTitle } from "../../lib/provider-names";
import { PASTE_FEATURE, type EditDraft, type FoundAlias } from "../../lib/provider-paste";
import { formScope, scopeProblem, scopeShown, scopeSummary } from "../../lib/provider-scope";
import { hasTiers } from "../../lib/provider-tiers";
import { AUTH_AUTO_FEATURE, connectProblems, firstConnectProblem, formProblems, legacyChatClears, sanitizeFormEfforts, type ConnectField, type ProviderView } from "../../lib/providers";
import { mainChatWorks, useReadiness } from "../../lib/readiness";
import { hubHas, useStore } from "../../lib/store";
import { Button, cx, Dialog, Loading, toast } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { Select } from "../../ui/Select";
import { Segmented } from "../assistant/parts";
import { Disclosure, Labelled } from "./ProviderFields";
import { ProviderPaste } from "./ProviderPaste";
import { ProviderScope } from "./ProviderScope";
import { ProviderWizardConnect } from "./ProviderWizardConnect";
import { ProviderWizardModels } from "./ProviderWizardModels";
import { DoneStep, KeyStep, PickStep } from "./ProviderWizardPresets";
import { useHarnessDescriptors } from "./use-harness-descriptors";
import { useProviderPasteRead } from "./use-provider-paste-read";
import { useProviderWizardForm } from "./use-provider-wizard-form";
import { useGatewayProbes, usePresetKeyTest } from "./use-provider-wizard-probes";
import { useProviderWizardSave } from "./use-provider-wizard-save";
import { CUSTOM, useProviderWizardSelection } from "./use-provider-wizard-selection";
import { t } from "../../i18n";

type Step = "pick" | "key" | "done" | "connect" | "models" | "devices";
const EMPTY_MODELS: readonly AgentModel[] = [];
const stepTitle = (s: Step) =>
  ({
    pick: t("settings-providerwizard.step_pick"),
    key: t("settings-providerwizard.step_key"),
    done: t("settings-providerwizard.step_done"),
    connect: t("settings-providerwizard.step_connect"),
    models: t("settings-providerwizard.step_models"),
    devices: t("settings-providerwizard.step_devices"),
  })[s];

interface ProviderWizardProps {
  existing: ProviderView | "new" | null;
  onClose: () => void;
  onSaved: () => void;
  /** Pre-bind a new launcher to an existing reusable ProviderEndpoint by ID. */
  initialEndpointId?: string | null;
  /** Already-loaded descriptors/protocols/endpoints from parent (prevents flash when opening Bind CLI). */
  descriptors?: readonly HarnessDescriptor[];
  protocols?: readonly ProtocolSummary[];
  endpoints?: readonly EndpointSpec[];
  /** What a stored provider opens with, from a paste (#5193): applied once, as it opens. */
  draft?: EditDraft | null;
  /** An import link the page was opened with (#5420): Add opens on the paste view reading it. */
  link?: string | null;
  /** The rc-file aliases ① lists under "Found on your computers". */
  found?: FoundAlias[];
  /** One of `found` picked: the wizard closes and the import opens for it. */
  onImportAlias?: (alias: FoundAlias) => void;
  /** A paste goes on with a stored provider: the wizard opens it with `draft`. */
  onEditWith?: (provider: string, draft: EditDraft) => void;
}

export function ProviderWizard(props: ProviderWizardProps) {
  const { existing, link = null, initialEndpointId = null } = props;
  const [opening, setOpening] = useState({ existing, link, initialEndpointId, id: 0 });
  // The closing editor keeps its Dialog for the exit. Each open or link/endpoint change gets its own draft and requests.
  if (existing !== opening.existing || (existing !== null && (link !== opening.link || initialEndpointId !== opening.initialEndpointId))) {
    setOpening({ existing, link, initialEndpointId, id: existing === null ? opening.id : opening.id + 1 });
  }
  return <ProviderWizardEditor key={opening.id} {...props} />;
}

function ProviderWizardEditor({
  existing, onClose, onSaved, initialEndpointId = null, descriptors: initialDescriptors, protocols: initialProtocols, endpoints: initialEndpoints, draft = null, link = null, found: aliases = [], onImportAlias, onEditWith,
}: ProviderWizardProps) {
  const open = existing !== null;
  const isNew = existing === "new";
  const old = existing === "new" ? null : existing;
  const opening = useRef<AbortSignal>(null);
  useLayoutEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    opening.current = controller.signal;
    return () => {
      opening.current = null;
      controller.abort();
    };
  }, [open]);

  const { descriptors, protocols, endpoints, endpointsLoaded } = useHarnessDescriptors(open, {
    descriptors: initialDescriptors,
    protocols: initialProtocols,
    endpoints: initialEndpoints,
  });
  const harnessSelectId = useId();
  const [currentStep, setStep] = useState<Exclude<Step, "done">>(() => (old ? draft?.step ?? "connect" : initialEndpointId ? "connect" : "pick"));
  const [stepError, setStepError] = useState("");
  const [more, setMore] = useState(false);
  const [devicesOpen, setDevicesOpen] = useState(false);
  const [modelFolds, setModelFolds] = useState({ advanced: false, tiers: false });
  const [flagged, setFlagged] = useState<{ field: ConnectField } | null>(null);
  const [assignSet, setAssign] = useState<boolean | null>(null);
  // Typed, picked, or brought along from a paste. What the checks fill in by themselves is no edit.
  const [edited, setEdited] = useState(draft !== null);
  const initialBound = useMemo(() => {
    if (!isNew || !initialEndpointId) return null;
    const ep = endpoints.find((x) => x.id === initialEndpointId);
    if (!ep) return null;
    const preferred = descriptors.find((d) => d.kind === "cli") ?? descriptors[0];
    return preferred ? { ep, harness: preferred } : null;
  }, [isNew, initialEndpointId, endpoints, descriptors]);
  const appliedInitialEndpoint = useRef(initialBound !== null);

  const hubNames = useStore((s) => hubHas(s.features, "builtin_presets", true));
  const autoName = useStore((s) => hubHas(s.features, "launcher_auto_name"));
  const canPaste = useStore((s) => hubHas(s.features, PASTE_FEATURE));
  const scopeOn = scopeShown(old);
  const machines = useStore((s) => s.machines);
  const keyRefs = useStore((s) => hubHas(s.features, "launcher_secret_references"));
  const autoAuth = useStore((s) => hubHas(s.features, AUTH_AUTO_FEATURE));
  const pickedManager = useChosenManager();
  const knownDefault = useKnownDefault();
  const manager = pickedManager ?? knownDefault ?? "";
  const [nodeCatalog, setNodeCatalog] = useState<{ key: string; models: readonly AgentModel[] } | null>(null);

  const form = useProviderWizardForm(old, draft, autoAuth, opening, descriptors, initialBound);
  const { f, setF, scope, setScope, clearLegacyChat, setClearLegacyChat } = form;
  const { presets, choice, preset, pf, setPf, pasting, setPasting, paste, setPaste, pasted, pick, pickEndpoint, continuePaste } =
    useProviderWizardSelection(open, isNew, link, setF, onEditWith, initialEndpointId ? CUSTOM : "");
  const { save: persist, busy, error: saveError, issues: saveIssues, added, clearSaveError } = useProviderWizardSave(opening, onSaved);
  const step: Step = added ? "done" : currentStep;

  const activeDescriptor = resolveDescriptor(descriptors, f);
  const boundEndpoint: EndpointSpec | null = f.endpoint_id ? endpoints.find((ep) => ep.id === f.endpoint_id) ?? null : null;
  const waitingForInitialEndpoint = open && isNew && Boolean(initialEndpointId) && !boundEndpoint && !endpointsLoaded;

  // Apply initialEndpointId once endpoints finish loading if it wasn't passed preloaded (never clobbers user edits).
  useEffect(() => {
    if (!open || !isNew || !initialEndpointId || appliedInitialEndpoint.current || edited) return;
    const foundEp = endpoints.find((ep) => ep.id === initialEndpointId);
    if (!foundEp) return;
    appliedInitialEndpoint.current = true;
    const preferred = descriptors.find((d) => d.kind === "cli") ?? activeDescriptor;
    pickEndpoint(foundEp, preferred);
  }, [open, isNew, initialEndpointId, edited, endpoints, descriptors, activeDescriptor, pickEndpoint]);

  const launcherName = open && old?.name && f.kind === "launcher" ? old.name : "";
  const catalogKey = launcherName ? `${manager}\0${launcherName}` : "";
  useEffect(() => {
    if (!catalogKey || step !== "models" || nodeCatalog?.key === catalogKey) return;
    const controller = new AbortController();
    void providerModels(`launcher.${launcherName}`, { manager: manager || undefined, signal: controller.signal }).then(
      (res) => { if (!controller.signal.aborted && res) setNodeCatalog({ key: catalogKey, models: res.models }); },
      () => {},
    );
    return () => controller.abort();
  }, [catalogKey, launcherName, manager, step, nodeCatalog?.key]);
  const nodeModels = catalogKey && nodeCatalog?.key === catalogKey ? nodeCatalog.models : EMPTY_MODELS;

  const pasteRead = useProviderPasteRead(open && step === "pick" && pasting, paste, setPaste);
  const { keyTest, retest } = usePresetKeyTest(open && step === "key" ? preset : undefined, pf);
  const { readiness, pending } = useReadiness(isNew);
  const works = mainChatWorks(readiness);
  const keyResult = keyTest && !keyTest.running ? keyTest.result : null;
  const assign = assignSet ?? assignByDefault(works, keyResult);

  const hasLegacyChat = Object.keys(legacyChatClears(old)).length > 0;
  const problems = formProblems(f, isNew, !!old?.has_key, autoName, !!old?.has_headers, nodeModels, old, activeDescriptor);
  const probes = useGatewayProbes({ open, active: step === "connect" && !waitingForInitialEndpoint, choice, f, old, blocked: hasLegacyChat || !!problems.reach, setF, descriptor: activeDescriptor });
  const foundModels = !!probes.found && !probes.found.error && probes.found.n > 0;
  const fieldProblems = connectProblems(f, isNew, !!old?.has_key, autoName, activeDescriptor);

  const serverFieldError = (field: string): string | undefined => {
    const hit = saveIssues.find((iss) => iss.field === field || iss.field === `value.${field}`);
    if (!hit) return undefined;
    return hit.hint ? `${hit.message} ${hit.hint}` : hit.message;
  };
  const shownProblem = (field: ConnectField) => serverFieldError(field) ?? (flagged ? fieldProblems[field] || undefined : undefined);

  // Only suppress an issue from the top-level Notice when its matching inline field is currently mounted AND visible!
  const visibleInlineFields = useMemo(() => {
    const visible = new Set<string>();
    if (step === "connect" && !waitingForInitialEndpoint) {
      const idInMore = autoName || !isNew;
      const reusing = boundEndpoint !== null;
      const showProtocolPicker = activeDescriptor.supported_protocols.length > 1 && (isNew || activeDescriptor.kind === "cli");
      visible.add("display_name");
      if (!idInMore || more) visible.add("name");
      if (isNew) visible.add("harness");
      if (showProtocolPicker) visible.add("protocol");
      if (reusing) {
        if (f.models.some((m) => m.id.trim())) visible.add("model");
      } else {
        visible.add("base_url");
        visible.add("api_key");
        visible.add("headers");
        if (f.kind === "api") visible.add("via_machine");
      }
    } else if (step === "models") {
      const extra = harnessExtraOptionFields(activeDescriptor);
      for (const opt of extra) {
        const shown = opt.section === "models" || (!hasTiers(f) && opt.section === "tiers") || modelFolds.advanced;
        if (shown) {
          visible.add(opt.key);
          visible.add(`harness_options.${opt.key}`);
        }
      }
      if (modelFolds.advanced) {
        const chat = f.kind === "api" && f.api === "chat";
        if (!chat) {
          if (!f.endpoint_id.trim()) {
            visible.add("env");
            if (activeDescriptor.supports_proxy || (f.kind === "api" && f.api === "messages")) visible.add("proxy");
            visible.add("timeout_ms");
          }
          visible.add("effort");
          if (activeDescriptor.supports_cli_args) visible.add("args");
        }
      }
    }
    return visible;
  }, [step, waitingForInitialEndpoint, autoName, isNew, more, boundEndpoint, activeDescriptor, f, modelFolds.advanced]);

  const generalIssues: readonly ValidationIssue[] = saveIssues.filter((iss) => {
    const field = iss.field.replace(/^value\./, "");
    return !field || !visibleInlineFields.has(field);
  });

  const presetReady = !!preset && (hubNames || !!pf.name.trim()) && !launcherNameProblem(pf.name) && !displayNameProblem(pf.display_name) && !!pf.api_key.trim() && !keyTest?.running;
  const devicesProblem = scopeOn ? scopeProblem(scope) : "";
  const canSave = !devicesProblem && (step === "key" ? presetReady : !problems.connect && !problems.models && !problems.advanced && (!hasLegacyChat || clearLegacyChat));

  async function save() {
    if (!canSave) return;
    setStepError("");
    const scopeDraft = scopeOn ? { form: scope, machines } : null;
    const request = step === "key" && preset
      ? { type: "preset" as const, preset, form: pf, hubNames, assign: assignSet, test: keyResult }
      : { type: "gateway" as const, form: f, old, clearLegacyChat, descriptor: activeDescriptor };
    await persist(request, scopeDraft, (name) => {
      toast(t(isNew ? "settings-providerwizard.added" : "settings-providerwizard.saved", { name }), "ok");
      onClose();
    });
  }

  const devices: Step[] = scopeOn ? ["devices"] : [];
  const presetFlow = isNew && choice !== CUSTOM && !pasting;
  const steps: Step[] = !isNew ? ["connect", "models", ...devices] : presetFlow ? ["pick", "key", "done"] : ["pick", "connect", "models", ...devices];
  const at = steps.indexOf(step);
  const stepProblem = step === "connect" ? problems.connect : step === "models" ? problems.models || problems.advanced : step === "devices" ? devicesProblem : "";
  const error = stepError || saveError;
  const done = step === "done";

  function clearErrors() {
    setStepError("");
    clearSaveError();
  }

  function go(to: Step) {
    clearErrors();
    if (to === "done" || to === step) return;
    setFlagged(null);
    setStep(to);
  }

  function choose(id: string) {
    if (pick(id)) setMore(false);
    go(id === CUSTOM ? "connect" : id ? "key" : "pick");
  }

  function chooseEndpoint(ep: EndpointSpec) {
    clearErrors();
    setMore(false);
    const preferred = descriptors.find((d) => d.kind === "cli") ?? activeDescriptor;
    pickEndpoint(ep, preferred);
    go("connect");
  }

  function selectHarness(next: HarnessDescriptor) {
    clearErrors();
    setF((x) => {
      const nextProto = defaultProtocolFor(next, boundEndpoint?.base_url ?? x.base_url);
      const nextApi = legacyApiFromProtocol(nextProto);
      const isDirect = next.kind === "direct_api";
      const allowedOptKeys = new Set((next.option_fields ?? []).map((o) => o.key));
      const keptOpts: Record<string, unknown> = {};
      for (const [k, v] of Object.entries(x.harness_options)) {
        if (allowedOptKeys.has(k)) keptOpts[k] = v;
      }
      return sanitizeFormEfforts({
        ...x,
        kind: isDirect ? "api" : "launcher",
        agent: isDirect ? "" : next.id,
        api: nextApi,
        harness_options: keptOpts,
        catalog_only: next.supports_catalog_only ? x.catalog_only : false,
      }, next);
    });
  }

  function next() {
    const field = step === "connect" ? firstConnectProblem(fieldProblems) : null;
    if (field) {
      if (field === "name") setMore(true);
      clearErrors();
      setFlagged({ field });
      return;
    }
    if (stepProblem) {
      clearSaveError();
      setStepError(stepProblem);
      return;
    }
    go(steps[at + 1]);
  }

  const back = () => go(steps[at - 1]);
  const reachable = (s: Step) => {
    if (done) return s === "done";
    if (s === "done") return false;
    const i = steps.indexOf(s);
    return i <= at || !isNew || (s === "models" && !problems.connect) || (s === "devices" && !problems.connect && !problems.models && !problems.advanced);
  };

  const canQuickSaveOnConnect = step === "connect" && boundEndpoint !== null && canSave;
  const harnessOptions = descriptors.map((d) => ({ v: d.id, label: harnessDisplayName(d) }));

  return (
    <Dialog
      open={existing !== null}
      onClose={onClose}
      held={edited && !done}
      width={580}
      title={isNew ? t("settings-providerwizard.title_new") : t("settings-providerwizard.title_edit", { name: old ? providerTitle(old) : "" })}
      footer={
        done ? (
          <>
            <span className="flex-1" />
            <Button tone="primary" onClick={onClose}>
              {t("settings-providerwizard.finish")}
            </Button>
          </>
        ) : (
          <>
            <Button tone="quiet" onClick={onClose}>
              {t("common.cancel")}
            </Button>
            <span className="flex-1" />
            {at > 0 && (
              <Button tone="secondary" onClick={back}>
                {t("settings-providerwizard.back")}
              </Button>
            )}
            {step === "pick" && pasting && (
              <>
                <Button tone="secondary" onClick={() => (clearErrors(), setPasting(false))}>
                  {t("settings-providerwizard.back")}
                </Button>
                <Button tone="primary" disabled={!pasted} onClick={() => { if (continuePaste()) go("connect"); }}>
                  {t("settings-providerwizard.paste_continue")}
                </Button>
              </>
            )}
            {step === "connect" && (
              <Button tone={(isNew && !canQuickSaveOnConnect) || foundModels ? "primary" : "secondary"} onClick={next}>
                {t("settings-providerwizard.next")}
              </Button>
            )}
            {step === "models" && scopeOn && (
              <Button tone="secondary" onClick={next}>
                {t("settings-providerwizard.next")}
              </Button>
            )}
            {(step === "key" || step === "models" || step === "devices" || !isNew || canQuickSaveOnConnect) && step !== "pick" && (
              // one primary per step: once models were found, choosing them (Next) comes before saving
              <Button tone={step === "connect" && foundModels ? "secondary" : "primary"} busy={busy} disabled={!canSave} onClick={() => void save()}>
                {t("common.save")}
              </Button>
            )}
          </>
        )
      }
    >
      <form
        className="flex flex-col gap-4"
        onChange={() => { setEdited(true); clearSaveError(); }}
        onClick={(e) => { if ((e.target as Element).closest('[role="checkbox"], [role="radio"], [role="switch"], [aria-pressed]')) setEdited(true); }}
        onSubmit={(e) => {
          e.preventDefault();
          if (step === "key" || step === "models" || step === "devices") void save();
          else if (step === "connect") next();
        }}
      >
        <ol aria-label={t("settings-providerwizard.steps")} className="flex items-center gap-2">
          {steps.map((s, i) => (
            <li key={s} className="flex min-w-0 items-center gap-2">
              {i > 0 && <span aria-hidden className="h-px w-4 shrink-0 bg-line-strong sm:w-8" />}
              <button
                type="button"
                disabled={!reachable(s)}
                aria-current={s === step ? "step" : undefined}
                onClick={() => go(s)}
                className="touch-hit flex min-w-0 items-center gap-1.5 rounded-control text-[12px] disabled:opacity-50"
              >
                <span className={cx("flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tabular-nums", s === step ? "bg-ink text-page" : i < at ? "bg-inset text-ink shadow-hairline" : "bg-inset text-ink-3 shadow-hairline")}>
                  {i < at || (done && s === step) ? <Icon name="check" size={10} /> : i + 1}
                </span>
                <span className={cx("truncate whitespace-nowrap", s === step ? "font-medium text-ink" : "text-ink-3")}>{stepTitle(s)}</span>
              </button>
            </li>
          ))}
        </ol>

        {hasLegacyChat && <label className="flex items-start gap-2 rounded-card bg-inset p-3 text-[12px] leading-relaxed text-ink-2">
          <input type="checkbox" className="mt-0.5 shrink-0" checked={clearLegacyChat} onChange={(e) => setClearLegacyChat(e.target.checked)} />
          <span>{t("settings-providerwizard.chat_clear_legacy")}</span>
        </label>}

        {step === "pick" && (pasting ? <ProviderPaste paste={paste} setPaste={setPaste} {...pasteRead} /> : (
          <PickStep
            presets={presets?.list ?? null}
            error={presets?.error ?? ""}
            choice={choice}
            onPick={choose}
            customChosen={choice === CUSTOM}
            onCustom={() => choose(CUSTOM)}
            endpoints={endpoints}
            protocols={protocols}
            onPickEndpoint={chooseEndpoint}
            onPaste={canPaste ? () => (clearErrors(), setPasting(true)) : undefined}
            found={canPaste ? aliases : []}
            onFound={(a) => onImportAlias?.(a)}
          />
        ))}

        {step === "key" && preset && (
          <KeyStep keyRefs={keyRefs} preset={preset} pf={pf} setPf={setPf} keyTest={keyTest} onRetest={() => void retest()} onOther={() => choose("")} assign={hubNames ? assign : null} setAssign={setAssign} checking={pending && assignSet === null} works={works ? readiness?.machine?.name ?? "" : null} more={more} setMore={setMore}
            devices={scopeOn && (
              <Disclosure title={t("settings-providerwizard.step_devices")} open={devicesOpen} onToggle={() => setDevicesOpen((o) => !o)}
                badge={devicesOpen ? undefined : scopeSummary(formScope(scope, hubNames && assign), (id) => machines.find((m) => m.id === id)?.name || id)}>
                <ProviderScope scope={scope} setScope={setScope} old={null} kind={preset.kind} assign={hubNames && assign} />
              </Disclosure>
            )} />
        )}

        {step === "done" && added && <DoneStep added={added} />}

        {step === "connect" && (waitingForInitialEndpoint ? <Loading /> : (
          <ProviderWizardConnect
            f={f}
            setF={setF}
            set={form.set}
            descriptor={activeDescriptor}
            protocols={protocols}
            boundEndpoint={boundEndpoint}
            onDetachEndpoint={() => {
              clearErrors();
              setF((x) => ({ ...x, endpoint_id: "", base_url: boundEndpoint?.base_url ?? "" }));
            }}
            addressHint={harnessURLHint(activeDescriptor, f.api)}
            old={old}
            autoAuth={autoAuth}
            autoName={autoName}
            keyRefs={keyRefs}
            machines={machines}
            more={more}
            setMore={setMore}
            flagged={flagged}
            shownProblem={shownProblem}
            serverFieldError={serverFieldError}
            hasLegacyChat={hasLegacyChat}
            probes={probes}
            next={next}
            kindField={isNew && (
              <Labelled
                htmlFor={descriptors.length > 5 ? harnessSelectId : undefined}
                label={t("settings-providerwizard.kind")}
                error={serverFieldError("harness")}
                hint={activeDescriptor.kind === "direct_api"
                  ? t("settings-providerwizard.kind_api_hint")
                  : t("settings-providerwizard.kind_launcher_hint", { agent: harnessDisplayName(activeDescriptor) })}
              >
                {descriptors.length <= 5 ? (
                  <Segmented<string>
                    wrap
                    label={t("settings-providerwizard.kind")}
                    value={activeDescriptor.id}
                    onChange={(id) => {
                      const nextDesc = descriptors.find((d) => d.id === id);
                      if (nextDesc) selectHarness(nextDesc);
                    }}
                    options={harnessOptions}
                  />
                ) : (
                  <Select
                    id={harnessSelectId}
                    aria-label={t("settings-providerwizard.kind")}
                    className="w-full"
                    value={activeDescriptor.id}
                    onChange={(id) => {
                      const nextDesc = descriptors.find((d) => d.id === id);
                      if (nextDesc) selectHarness(nextDesc);
                    }}
                    options={harnessOptions.map((o) => ({ value: o.v, label: o.label }))}
                  />
                )}
              </Labelled>
            )}
          />
        ))}

        {step === "devices" && <ProviderScope scope={scope} setScope={setScope} old={old} kind={f.kind} agent={f.agent} descriptor={activeDescriptor} />}

        {step === "models" && (
          <ProviderWizardModels
            f={f}
            setF={setF}
            set={form.set}
            descriptor={activeDescriptor}
            old={old}
            nodeModels={nodeModels}
            folds={modelFolds}
            setFolds={setModelFolds}
            serverFieldError={serverFieldError}
            updateModel={form.updateModel}
            makeDefault={form.makeDefault}
            addModel={form.addModel}
          />
        )}

        {generalIssues.length > 0 && (
          <Notice
            role="alert"
            compact
            tone="danger"
            message={
              <ul className="flex flex-col gap-1">
                {generalIssues.map((iss, idx) => (
                  <li key={`${iss.field}-${iss.code}-${idx}`} className="text-label">
                    {iss.field ? <span className="font-mono text-ink">{iss.field}: </span> : null}
                    <span>{iss.message}</span>
                    {iss.hint ? <span className="block text-ink-3">{iss.hint}</span> : null}
                  </li>
                ))}
              </ul>
            }
          />
        )}
        {(error || (step === "models" && !canSave && (problems.models || problems.advanced))) && (
          <p role="alert" className="text-label text-red">{error || problems.models || problems.advanced}</p>
        )}
        <button type="submit" hidden />
      </form>
    </Dialog>
  );
}
