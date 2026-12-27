import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { assignByDefault, displayNameProblem, launcherNameProblem } from "../../lib/launcher-presets";
import { providerModels, type AgentModel } from "../../lib/launcher-models";
import { useChosenManager, useKnownDefault } from "../../lib/manager-choice";
import { providerTitle } from "../../lib/provider-names";
import { PASTE_FEATURE, type EditDraft, type FoundAlias } from "../../lib/provider-paste";
import { formScope, scopeProblem, scopeShown, scopeSummary } from "../../lib/provider-scope";
import { AUTH_AUTO_FEATURE, connectProblems, firstConnectProblem, formModel, formProblems, legacyChatClears, type ConnectField, type ProviderForm, type ProviderView } from "../../lib/providers";
import { mainChatWorks, useReadiness } from "../../lib/readiness";
import { hubHas, useStore } from "../../lib/store";
import { Button, cx, Dialog, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Segmented } from "../assistant/parts";
import { Disclosure, Labelled } from "./ProviderFields";
import { ProviderPaste } from "./ProviderPaste";
import { ProviderScope } from "./ProviderScope";
import { ProviderWizardConnect } from "./ProviderWizardConnect";
import { ProviderWizardModels } from "./ProviderWizardModels";
import { DoneStep, KeyStep, PickStep } from "./ProviderWizardPresets";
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

/** What a new launcher provider can run, as the kind field offers it; any other agent reads as Claude Code's. */
const LAUNCHER_KINDS = [
  { v: "launcher", agent: "claude", label: "Claude Code" },
  { v: "codex", agent: "codex", label: "Codex" },
  { v: "agy", agent: "agy", label: "Antigravity" },
] as const;
const launcherKind = (agent: string) => LAUNCHER_KINDS.find((k) => k.agent === agent) ?? LAUNCHER_KINDS[0];

/** The address field's hint: what the base is, and whether its /v1 stays. A Messages base reaches Claude Code as
 *  ANTHROPIC_BASE_URL and the hub drops a trailing /v1 from it; Responses, Chat Completions, Codex and
 *  Antigravity bases are used as typed (docs/integrations/launchers.md "A Messages Base URL is stored without a
 *  trailing /v1"). */
function urlHint(f: ProviderForm): string {
  const api = f.kind === "api";
  if (api && f.api === "chat") return t("settings-providerwizard.url_chat_hint");
  if (api && f.api === "responses") return t("settings-providerwizard.url_responses_hint");
  if (!api && f.agent === "codex") return t("settings-providerwizard.url_codex_hint");
  if (!api && f.agent === "agy") return t("settings-providerwizard.url_agy_hint");
  return t("settings-providerwizard.url_gateway_hint");
}

interface ProviderWizardProps {
  existing: ProviderView | "new" | null;
  onClose: () => void;
  onSaved: () => void;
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
  const { existing, link = null } = props;
  const [opening, setOpening] = useState({ existing, link, id: 0 });
  // The closing editor keeps its Dialog for the exit. Each open or link change gets its own draft and requests.
  if (existing !== opening.existing || (existing !== null && link !== opening.link)) {
    setOpening({ existing, link, id: existing === null ? opening.id : opening.id + 1 });
  }
  return <ProviderWizardEditor key={opening.id} {...props} />;
}

function ProviderWizardEditor({ existing, onClose, onSaved, draft = null, link = null, found: aliases = [], onImportAlias, onEditWith }: ProviderWizardProps) {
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

  const [currentStep, setStep] = useState<Exclude<Step, "done">>(() => old ? draft?.step ?? "connect" : "pick");
  const [stepError, setStepError] = useState("");
  const [more, setMore] = useState(false);
  const [devicesOpen, setDevicesOpen] = useState(false);
  const [modelFolds, setModelFolds] = useState({ advanced: false, tiers: false });
  const [flagged, setFlagged] = useState<{ field: ConnectField } | null>(null);
  const [assignSet, setAssign] = useState<boolean | null>(null);
  // Typed, picked, or brought along from a paste. What the checks fill in by themselves is no edit.
  const [edited, setEdited] = useState(draft !== null);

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

  const form = useProviderWizardForm(old, draft, autoAuth, opening);
  const { f, setF, scope, setScope, clearLegacyChat, setClearLegacyChat } = form;
  const { presets, choice, preset, pf, setPf, pasting, setPasting, paste, setPaste, pasted, pick, continuePaste } =
    useProviderWizardSelection(open, isNew, link, setF, onEditWith);
  const { save: persist, busy, error: saveError, added, clearSaveError } = useProviderWizardSave(opening, onSaved);
  const step: Step = added ? "done" : currentStep;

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
  const problems = formProblems(f, isNew, !!old?.has_key, autoName, !!old?.has_headers, nodeModels, old);
  const probes = useGatewayProbes({ open, active: step === "connect", choice, f, old, blocked: hasLegacyChat || !!problems.reach, setF });
  const foundModels = !!probes.found && !probes.found.error && probes.found.n > 0;
  const fieldProblems = connectProblems(f, isNew, !!old?.has_key, autoName);
  const shownProblem = (field: ConnectField) => flagged ? fieldProblems[field] || undefined : undefined;
  const presetReady = !!preset && (hubNames || !!pf.name.trim()) && !launcherNameProblem(pf.name) && !displayNameProblem(pf.display_name) && !!pf.api_key.trim() && !keyTest?.running;
  const devicesProblem = scopeOn ? scopeProblem(scope) : "";
  const canSave = !devicesProblem && (step === "key" ? presetReady : !problems.connect && !problems.models && !problems.advanced && (!hasLegacyChat || clearLegacyChat));

  async function save() {
    if (!canSave) return;
    setStepError("");
    const scopeDraft = scopeOn ? { form: scope, machines } : null;
    const request = step === "key" && preset
      ? { type: "preset" as const, preset, form: pf, hubNames, assign: assignSet, test: keyResult }
      : { type: "gateway" as const, form: f, old, clearLegacyChat };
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
              <Button tone={isNew || foundModels ? "primary" : "secondary"} onClick={next}>
                {t("settings-providerwizard.next")}
              </Button>
            )}
            {step === "models" && scopeOn && (
              <Button tone="secondary" onClick={next}>
                {t("settings-providerwizard.next")}
              </Button>
            )}
            {(step === "key" || step === "models" || step === "devices" || !isNew) && step !== "pick" && (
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
        onChange={() => setEdited(true)}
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
          <PickStep presets={presets?.list ?? null} error={presets?.error ?? ""} choice={choice} onPick={choose} customChosen={choice === CUSTOM} onCustom={() => choose(CUSTOM)}
            onPaste={canPaste ? () => (clearErrors(), setPasting(true)) : undefined} found={canPaste ? aliases : []} onFound={(a) => onImportAlias?.(a)} />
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

        {step === "connect" && (
          <ProviderWizardConnect f={f} setF={setF} set={form.set} addressHint={urlHint(f)}
            old={old} autoAuth={autoAuth} autoName={autoName} keyRefs={keyRefs} machines={machines}
            more={more} setMore={setMore} flagged={flagged} shownProblem={shownProblem}
            hasLegacyChat={hasLegacyChat} probes={probes} next={next}
            kindField={isNew && (
              <Labelled label={t("settings-providerwizard.kind")} hint={f.kind === "api" ? t("settings-providerwizard.kind_api_hint") : t("settings-providerwizard.kind_launcher_hint", { agent: launcherKind(f.agent).label })}>
                <Segmented<"launcher" | "codex" | "agy" | "api">
                  label={t("settings-providerwizard.kind")}
                  value={f.kind === "api" ? "api" : launcherKind(f.agent).v}
                  onChange={(v) => {
                    if (v === "api") setF((x) => ({ ...x, kind: "api", agent: "claude", api: "messages" }));
                    else if (v === "codex") setF((x) => ({ ...x, kind: "launcher", agent: "codex", api: "messages", models: x.models.length ? x.models : [formModel({ id: "gpt-5.4", name: "GPT-5.4" })], model: x.model || "gpt-5.4" }));
                    else if (v === "agy") setF((x) => ({ ...x, kind: "launcher", agent: "agy", api: "messages", models: x.agent === "agy" ? x.models : [], model: x.agent === "agy" ? x.model : "" }));
                    else setF((x) => ({ ...x, kind: "launcher", agent: "claude", api: "messages" }));
                  }}
                  options={[...LAUNCHER_KINDS.map(({ v, label }) => ({ v, label })), { v: "api", label: t("settings-providerwizard.direct_api") }]}
                />
              </Labelled>
            )} />
        )}

        {step === "devices" && <ProviderScope scope={scope} setScope={setScope} old={old} kind={f.kind} agent={f.agent} />}

        {step === "models" && (
          <ProviderWizardModels f={f} setF={setF} set={form.set} old={old} nodeModels={nodeModels} folds={modelFolds} setFolds={setModelFolds}
            updateModel={form.updateModel} makeDefault={form.makeDefault} addModel={form.addModel} />
        )}

        {(error || (step === "models" && !canSave && (problems.models || problems.advanced))) && <p role="alert" className="text-[12px] text-red">{error || problems.models || problems.advanced}</p>}
        <button type="submit" hidden />
      </form>
    </Dialog>
  );
}
