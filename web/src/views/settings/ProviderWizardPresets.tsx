import { Select } from "../../ui/Select";
import { useId } from "react";
import { protocolLabel, type EndpointSpec, type ProtocolSummary } from "../../lib/harness-descriptors";
import { assignSummary, regionBlocked, BUILTIN_PLUGIN, displayNameProblem, launcherNameProblem, presetChoices, presetHost, presetModelLabel, presetRunsClaude, presetSubtitle, presetTestable, presetTitle, signupHref, type LauncherPreset, type PresetForm } from "../../lib/launcher-presets";
import { providerTitle } from "../../lib/provider-names";
import type { FoundAlias } from "../../lib/provider-paste";
import { hostOf, names } from "../../lib/providers";
import { Button, cx, Loading, Spinner } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon, type IconName } from "../../ui/icons";
import { Pill, Switch } from "./SettingsParts";
import { BusyLine, Disclosure, INPUT, KeyField, Labelled, TextField } from "./ProviderFields";
import type { KeyTest } from "./use-provider-wizard-probes";
import type { AddedProvider } from "./use-provider-wizard-save";
import { t } from "../../i18n";

/** A provider's tile in the list: the built-in ones a spark, an extension's its piece, the gateway a link. */
function Tile({ icon }: { icon: IconName }) {
  return (
    <span aria-hidden className="flex size-8 shrink-0 items-center justify-center rounded-control bg-inset text-ink-2 shadow-hairline">
      <Icon name={icon} size={15} />
    </span>
  );
}

const presetIcon = (p: LauncherPreset): IconName => (p.plugin === BUILTIN_PLUGIN ? "spark" : "extension");

/** A row of ①: its tile, title (an alias's in monospace), a line on what it is and a quieter one under it. */
function PickRow({ icon, title, mono, detail, meta, badge, current, onClick }: {
  icon: IconName;
  title: string;
  mono?: boolean;
  detail?: string;
  meta?: string;
  badge?: string;
  current?: boolean;
  onClick: () => void;
}) {
  return (
    <li className="border-b border-line last:border-b-0">
      <button type="button" onClick={onClick} aria-current={current ? "true" : undefined}
        className={cx("flex w-full items-center gap-3 px-3 py-2.5 text-left transition-colors pointer-coarse:min-h-14", current ? "bg-accent-tint" : "hover:bg-hover")}>
        <Tile icon={icon} />
        <span className="min-w-0 flex-1">
          <span className="flex min-w-0 items-center gap-2">
            <span className={cx("truncate text-[13px] font-medium text-ink", mono && "font-mono")}>{title}</span>
            {badge && <Pill>{badge}</Pill>}
          </span>
          {detail && <span className="mt-0.5 line-clamp-2 block text-[11.5px] leading-relaxed text-ink-2">{detail}</span>}
          {meta && <span className="mt-0.5 block truncate text-[11px] text-ink-3">{meta}</span>}
        </span>
        <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
      </button>
    </li>
  );
}

/** ①: the hub's providers in its order, the gateway typed by hand last. Picking one goes on. A built-in one says who
 *  it is for, not its address (that is on ②); an extension's says its kind and host. On a hub that reads pasted
 *  settings (`onPaste`), "Paste a configuration" after them, then the aliases found on the computers, when there are any. */
export function PickStep({ presets, error, choice, onPick, customChosen, onCustom, endpoints = [], protocols = [], onPickEndpoint, onPaste, found, onFound }: {
  presets: LauncherPreset[] | null;
  error: string;
  choice: string;
  onPick: (id: string) => void;
  customChosen: boolean;
  onCustom: () => void;
  endpoints?: readonly EndpointSpec[];
  protocols?: readonly ProtocolSummary[];
  onPickEndpoint?: (ep: EndpointSpec) => void;
  onPaste?: () => void;
  found: FoundAlias[];
  onFound: (alias: FoundAlias) => void;
}) {
  const foundId = useId();
  const endpointsId = useId();
  if (!presets) return <Loading />;
  return (
    <div className="flex flex-col gap-3">
      <p className="text-[12.5px] leading-relaxed text-ink-2">{t("settings-providerwizard.pick_intro")}</p>
      <ul aria-label={t("settings-providerwizard.provider_type")} className="overflow-hidden rounded-card bg-surface shadow-btn">
        {presets.map((p) => (
          <PickRow key={p.id} icon={presetIcon(p)} title={presetTitle(p)} detail={p.description} meta={p.plugin === BUILTIN_PLUGIN ? "" : presetSubtitle(p)}
            badge={p.plugin === BUILTIN_PLUGIN ? undefined : t("settings-providerwizard.extension_badge")} current={choice === p.id} onClick={() => onPick(p.id)} />
        ))}
        <PickRow icon="link" title={t("settings-providerwizard.custom")} detail={t("settings-providerwizard.custom_detail")} current={customChosen} onClick={onCustom} />
      </ul>
      {error && <p className="text-[12px] text-orange">{t("settings-providerwizard.presets_failed", { error })}</p>}
      {endpoints.length > 0 && onPickEndpoint && (
        <section aria-labelledby={endpointsId} className="flex flex-col gap-1.5">
          <div className="px-1">
            <h3 id={endpointsId} className="text-label font-medium text-ink-2">{t("settings-providerwizard.saved_endpoints_title")}</h3>
            <p className="mt-0.5 text-label leading-relaxed text-ink-3">{t("settings-providerwizard.saved_endpoints_hint")}</p>
          </div>
          <ul aria-labelledby={endpointsId} className="overflow-hidden rounded-card bg-surface shadow-btn">
            {endpoints.map((ep) => {
              const title = ep.display_name || hostOf(ep.base_url) || ep.id;
              const detailParts = [
                hostOf(ep.base_url),
                ep.protocol ? protocolLabel(ep.protocol, protocols) : "",
                ep.models?.length ? t("lib-providers.model_count", { count: ep.models.length }) : "",
              ].filter(Boolean);
              const meta = ep.bindings?.length
                ? t("settings-providerwizard.endpoint_used_by", { names: names(ep.bindings) })
                : t("settings-providerwizard.endpoint_unused");
              return (
                <PickRow
                  key={ep.id}
                  icon="link"
                  title={title}
                  detail={detailParts.join(" · ")}
                  meta={meta}
                  onClick={() => onPickEndpoint(ep)}
                />
              );
            })}
          </ul>
        </section>
      )}
      {onPaste && (
        <ul aria-label={t("settings-providerwizard.paste_title")} className="overflow-hidden rounded-card bg-surface shadow-btn">
          <PickRow icon="paste" title={t("settings-providerwizard.paste_title")} detail={t("settings-providerwizard.paste_detail")} onClick={onPaste} />
        </ul>
      )}
      {found.length > 0 && (
        <section aria-labelledby={foundId} className="flex flex-col gap-1.5">
          <div className="px-1">
            <h3 id={foundId} className="text-[12px] font-medium text-ink-2">{t("settings-providerwizard.found_title")}</h3>
            <p className="mt-0.5 text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerwizard.found_hint")}</p>
          </div>
          <ul aria-labelledby={foundId} className="overflow-hidden rounded-card bg-surface shadow-btn">
            {found.map((a) => (
              <PickRow key={a.name} icon="terminal" title={a.name} mono detail={hostOf(a.base_url)}
                meta={a.online ? t("settings-providerwizard.found_on", { computer: a.computer }) : t("settings-providerwizard.found_on_offline", { computer: a.computer })} onClick={() => onFound(a)} />
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

/** (2) for a preset: only the key; it is tested by itself. The names and another model wait under "More options". */
export function KeyStep({ preset, pf, setPf, keyTest, onRetest, onOther, assign, setAssign, checking, works, more, setMore, devices, keyRefs }: {
  preset: LauncherPreset;
  pf: PresetForm;
  setPf: React.Dispatch<React.SetStateAction<PresetForm>>;
  keyTest: KeyTest | null;
  onRetest: () => void;
  /** Back to the providers (a region block: another key will not help, #4526). */
  onOther: () => void;
  /** null: the hub takes no assign and wants the name (an older hub). */
  assign: boolean | null;
  setAssign: (on: boolean) => void;
  /** Still asking whether the main conversation already runs: the switch waits (it follows the answer). */
  checking: boolean;
  /** The computer whose Claude Code already answers the main conversation (its name, maybe ""); null: none does. */
  works: string | null;
  more: boolean;
  setMore: (fn: (o: boolean) => boolean) => void;
  /** The "Devices" disclosure, when the hub takes a scope. */
  devices?: React.ReactNode;
  /** The hub takes a secret provider's reference for the key (`launcher_secret_references`). */
  keyRefs?: boolean;
}) {
  const signup = signupHref(preset);
  const modelId = useId();
  const choices = presetChoices(preset);
  const nameProblem = launcherNameProblem(pf.name);
  const hiddenProblem = displayNameProblem(pf.display_name) || (assign !== null ? nameProblem : "");
  const builtin = preset.plugin === BUILTIN_PLUGIN;
  const nameField = (
    <TextField label={t("settings-providerwizard.startup_id")} value={pf.name} onChange={(v) => setPf((x) => ({ ...x, name: v }))} mono
      placeholder={assign === null ? t("settings-providerwizard.name_placeholder", { example: "jv_team" }) : t("settings-providerwizard.startup_id_auto")} error={nameProblem} hint={t("settings-providerwizard.startup_id_hint")} />
  );
  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-3 rounded-card bg-inset p-3 shadow-hairline">
        <Tile icon={presetIcon(preset)} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[13px] font-medium text-ink">{presetTitle(preset)}</span>
          <span className="block truncate text-[11.5px] text-ink-3">{builtin ? presetHost(preset) : t("settings-providerwizard.extension_note", { plugin: preset.plugin })}</span>
        </span>
      </div>
      {assign === null && nameField}
      <KeyField label="API Key" value={pf.api_key} onChange={(v) => setPf((x) => ({ ...x, api_key: v }))} placeholder={t("settings-providerwizard.key_paste")}
        hint={pf.key_by_reference ? undefined : preset.key_hint ? t("settings-providerwizard.key_hint_with", { hint: preset.key_hint }) : t("settings-providerwizard.key_hint")}
        byReference={!!pf.key_by_reference} onByReference={keyRefs ? (on) => setPf((x) => ({ ...x, key_by_reference: on, api_key: "" })) : undefined} />
      {signup && (
        <a href={signup} target="_blank" rel="noopener noreferrer" className="touch-hit inline-flex items-center gap-1 self-start whitespace-nowrap text-[12px] font-medium text-accent-ink hover:underline">
          {t("settings-providerwizard.where_key")}
          <Icon name="external" size={11} />
        </a>
      )}
      {pf.key_by_reference ? (
        <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerfields.reference_saved")}</p>
      ) : presetTestable(preset) ? (
        <KeyTestStatus keyTest={keyTest} hasKey={!!pf.api_key.trim()} onRetest={onRetest} onOther={onOther} />
      ) : (
        <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerwizard.key_test_responses")}</p>
      )}
      {!presetRunsClaude(preset) && <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerwizard.direct_note")}</p>}
      {assign !== null && presetRunsClaude(preset) && (
        <div className="flex items-center gap-3 rounded-card bg-surface p-3 shadow-btn">
          <span className="min-w-0 flex-1">
            <span className="block text-[13px] text-ink">{t("settings-providerwizard.assign_label")}</span>
            <span className="mt-0.5 block text-[11.5px] leading-relaxed text-ink-3">
              {checking
                ? t("settings-providerwizard.assign_checking")
                : works === null
                ? t("settings-providerwizard.assign_hint")
                : works
                  ? t("settings-providerwizard.assign_hint_works", { machine: works })
                  : t("settings-providerwizard.assign_hint_works_here")}
            </span>
          </span>
          {checking ? <Spinner /> : <Switch on={assign} onChange={setAssign} label={t("settings-providerwizard.assign_label")} />}
        </div>
      )}
      <Disclosure title={t("settings-providerwizard.more_options")} open={more} onToggle={() => setMore((o) => !o)}
        badge={more ? undefined : assign === null ? t("settings-providerwizard.more_options_badge_no_id") : t("settings-providerwizard.more_options_badge")}>
        {/* left empty, it shows the preset's name, or the startup ID when one is typed */}
        <TextField label={t("settings-providerwizard.display_name")} value={pf.display_name} onChange={(v) => setPf((x) => ({ ...x, display_name: v }))}
          placeholder={pf.name.trim() || presetTitle(preset)} error={displayNameProblem(pf.display_name)} hint={t("settings-providerwizard.display_name_hint")} />
        {assign !== null && nameField}
        <Labelled htmlFor={modelId} label={t("settings-providerwizard.default_model")} hint={preset.models_error ? t("settings-providerwizard.preset_models_error", { error: preset.models_error }) : t("settings-providerwizard.default_model_hint")}>
          {choices.length ? (
            <Select id={modelId} value={pf.model} onChange={(model) => setPf((x) => ({ ...x, model }))} aria-label={t("settings-providerwizard.default_model")}
              className="w-full font-mono" options={choices.map((m) => ({ value: m.id, label: presetModelLabel(m) }))} />
          ) : (
            <input id={modelId} value={pf.model} onChange={(e) => setPf((x) => ({ ...x, model: e.target.value }))} placeholder={t("settings-providerwizard.main_model")} aria-label={t("settings-providerwizard.default_model")} autoComplete="off" spellCheck={false} className={cx(INPUT, "font-mono")} />
          )}
        </Labelled>
      </Disclosure>
      {/* folded with a mistake in it: Save is off, so say why here (#5029) */}
      {!more && hiddenProblem && <p role="alert" className="text-[12px] text-red">{hiddenProblem}</p>}
      {devices}
    </div>
  );
}

function KeyTestStatus({ keyTest, hasKey, onRetest, onOther }: { keyTest: KeyTest | null; hasKey: boolean; onRetest: () => void; onOther: () => void }) {
  if (!keyTest) return <p className="text-[11.5px] leading-relaxed text-ink-3">{hasKey ? t("settings-providerwizard.key_test_wait") : t("settings-providerwizard.key_test_cost")}</p>;
  if (keyTest.running) return <BusyLine>{t("settings-providerwizard.key_testing")}</BusyLine>;
  const r = keyTest.result;
  return (
    <Notice
      role="status"
      compact
      tone={r.ok ? "info" : "danger"}
      icon={r.ok ? <Icon name="check" size={14} className="text-green" /> : undefined}
      message={r.ok ? t("settings-providerwizard.key_test_ok", { model: r.model ?? "", ms: r.ms }) : r.error || t("settings-providerwizard.key_test_failed")}
      actions={!r.ok && (
        // the region, not the key: testing again or another key will not help, another provider will (#4526)
        <Button size="sm" onClick={regionBlocked(r) ? onOther : onRetest}>
          {regionBlocked(r) ? t("settings-providerwizard.other_provider") : t("settings-providerwizard.retest")}
        </Button>
      )}
    />
  );
}

/** ③ for a preset: it is saved; what runs on it now and what was left as it was. */
export function DoneStep({ added }: { added: AddedProvider }) {
  const name = added.result.launcher ? providerTitle(added.result.launcher) : added.fallback;
  const s = assignSummary(added.result, added.asked);
  return (
    <div role="status" className="flex flex-col items-center gap-2 py-4 text-center">
      <span className="flex size-10 items-center justify-center rounded-full bg-green-tint text-green">
        <Icon name="check" size={18} />
      </span>
      <p className="text-[15px] font-semibold text-ink">{t("settings-providerwizard.done_title", { name })}</p>
      {s.assigned && <p className="text-[13px] text-ink-2">{s.assigned}</p>}
      {s.kept.map((k) => (
        <p key={k} className="max-w-[420px] text-[12.5px] leading-relaxed text-ink-3">
          {k}
        </p>
      ))}
      {!s.assigned && (
        <p className="max-w-[420px] text-[12.5px] leading-relaxed text-ink-3">
          {added.direct ? t("settings-providerwizard.direct_note") : t("settings-providerwizard.done_pick_later")}
        </p>
      )}
    </div>
  );
}
