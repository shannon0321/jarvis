import { useId, useMemo, useState } from "react";
import { contextDraft, hasEditableContextCapability, matchedContextModel } from "../../lib/context-policy";
import type { AgentModel } from "../../lib/launcher-models";
import { ContextFields } from "../ContextFields";
import { AUTO_CHECK, EFFORT_LEVELS, providerContextModelIds, providerContextOptions, type ProviderView, type FormModel, type ProviderForm } from "../../lib/providers";
import { applyTiers, checkedIds, hasTiers, setTier, tierAdvice, tierLines, tiersSplit, type TierAdvice, type TierRow, type Tiers, type TierSlot } from "../../lib/provider-tiers";
import { effortLabel } from "../../lib/routines";
import { composing } from "../../lib/send-history";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { SearchField } from "../../ui/SearchField";
import { Pill, Switch } from "./SettingsParts";
import { CheckMark, Disclosure, INPUT, Labelled, LineAction, SecretField, SMALL, TextField } from "./ProviderFields";
import type { useProviderWizardForm } from "./use-provider-wizard-form";
import { t } from "../../i18n";

type ModelActions = Pick<ReturnType<typeof useProviderWizardForm>, "updateModel" | "makeDefault" | "addModel">;

export function ProviderWizardModels({ f, setF, set, old, nodeModels = [], folds, setFolds, ...actions }: ModelActions &
  Pick<ReturnType<typeof useProviderWizardForm>, "f" | "setF" | "set"> & {
    old: ProviderView | null;
    nodeModels?: readonly AgentModel[];
    folds: { advanced: boolean; tiers: boolean };
    setFolds: React.Dispatch<React.SetStateAction<{ advanced: boolean; tiers: boolean }>>;
  }) {
  const contextIds = f.kind === "launcher" ? providerContextModelIds(f, old, nodeModels) : [];
  const showContext = f.kind === "launcher" && (
    contextIds.length > 0
    || Boolean(old?.context_policy && Object.keys(old.context_policy).length)
    || Boolean(f.contextEdits && Object.keys(f.contextEdits).length)
    || hasEditableContextCapability(providerContextOptions(f, "", old, nodeModels).capability)
  );
  return (
    <div className="flex flex-col gap-3">
      <ModelList f={f} {...actions} />
      {showContext && <LauncherContext f={f} old={old} ids={contextIds} nodeModels={nodeModels} setF={setF} />}
      {hasTiers(f) && <ClaudeTiers f={f} setF={setF} saved={!!old} open={folds.tiers} onToggle={() => setFolds((current) => ({ ...current, tiers: !current.tiers }))} />}
      <Disclosure title={t("settings-providerwizard.advanced")} open={folds.advanced} onToggle={() => setFolds((current) => ({ ...current, advanced: !current.advanced }))}
        badge={folds.advanced ? undefined : hasTiers(f) ? t("settings-providerwizard.advanced_badge_claude") : t("settings-providerwizard.advanced_badge")}>
        <Advanced f={f} setF={setF} set={set} hadEnv={!!old?.has_env} />
      </Disclosure>
    </div>
  );
}

function LauncherContext({ f, old, ids, nodeModels, setF }: Pick<ReturnType<typeof useProviderWizardForm>, "f" | "setF"> & {
  old: ProviderView | null;
  ids: readonly string[];
  nodeModels: readonly AgentModel[];
}) {
  const [model, setModel] = useState("");
  const selected = model && ids.includes(model) ? model : "";
  const saved = selected ? old?.model_context_policies?.[selected] : old?.context_policy;
  const labelOf = (id: string) => f.models.find((m) => m.id === id)?.name || matchedContextModel(nodeModels, id)?.name || id;
  return (
    <section className="flex min-w-0 flex-col gap-3 rounded-card bg-surface p-3 shadow-hairline" data-launcher-context>
      <h3 className="text-meta font-medium text-ink">{t("context-policy.title")}</h3>
      <select className="focus-ring min-h-11 w-full rounded-control bg-inset px-2 text-reading text-ink" aria-label={t("context-policy.scope")}
        value={selected} onChange={(e) => setModel(e.target.value)}>
        <option value="">{t("context-policy.general")}</option>
        {ids.map((id) => <option key={id} value={id}>{labelOf(id)}</option>)}
      </select>
      <ContextFields options={providerContextOptions(f, selected, old, nodeModels)} draft={f.contextEdits?.[selected] ?? contextDraft(saved)}
        onChange={(draft) => setF((form) => ({ ...form, contextEdits: { ...form.contextEdits, [selected]: draft } }))} />
      <p className="text-submeta text-ink-2">{t("context-policy.future")}</p>
    </section>
  );
}

/** ③: the models this provider offers. Checked ones are saved; the default is one of them. */
function ModelList({ f, updateModel, makeDefault, addModel }: ModelActions & { f: ProviderForm }) {
  const [adding, setAdding] = useState("");
  const add = () => {
    const id = adding.trim();
    if (!id) return;
    void addModel(id);
    setAdding("");
  };
  const checked = f.models.filter((m) => m.checked).length;
  const chat = f.kind === "api" && f.api === "chat";
  // A gateway that lists more than the wizard checks by itself gets a filter over ID and name: its rows are hard to scan.
  const [query, setQuery] = useState("");
  const long = f.models.length > AUTO_CHECK;
  const q = long ? query.trim().toLowerCase() : "";
  const shown = f.models.map((m, i) => ({ m, i })).filter(({ m }) => !q || m.id.toLowerCase().includes(q) || m.name.toLowerCase().includes(q));
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-baseline justify-between gap-2">
        <span className="text-[12px] font-medium text-ink-2">{t("settings-providerwizard.models")}</span>
        <span className="text-[11px] text-ink-3 tabular-nums">{t("settings-providerwizard.checked_count", { checked, total: f.models.length })}</span>
      </div>
      {long && <SearchField value={query} onChange={setQuery} placeholder={t("settings-providerwizard.filter_models")} tone="inset" />}
      {f.models.length === 0 ? (
        <p className="rounded-card bg-inset px-3 py-4 text-center text-[12px] text-ink-3 shadow-hairline">{t("settings-providerwizard.no_models")}</p>
      ) : shown.length === 0 ? (
        <p className="rounded-card bg-inset px-3 py-4 text-center text-[12px] text-ink-3 shadow-hairline">{t("settings-providerwizard.filter_none")}</p>
      ) : (
        <ul aria-label={t("settings-providerwizard.models")} className="overflow-hidden rounded-card bg-surface shadow-btn">
          {shown.map(({ m, i }) => (
            <ModelRow key={m.id + i} m={m} showEffort={!chat} isDefault={m.checked && f.model === m.id} onChange={(p) => updateModel(i, p)} onDefault={() => makeDefault(i)} />
          ))}
        </ul>
      )}
      {chat && <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerwizard.chat_effort_hint")}</p>}
      <div className="flex gap-2">
        <input value={adding} onChange={(e) => setAdding(e.target.value)} onKeyDown={(e) => e.key === "Enter" && !composing(e.nativeEvent) && (e.preventDefault(), add())} placeholder={t("settings-providerwizard.add_model_id")} aria-label={t("settings-providerwizard.add_model_id")} autoComplete="off" spellCheck={false} className={cx(INPUT, "font-mono")} />
        <Button tone="secondary" icon="plus" disabled={!adding.trim()} onClick={add}>
          {t("settings-providerwizard.add")}
        </Button>
      </div>
    </div>
  );
}

const MODEL_DEFAULT = "touch-hit shrink-0 whitespace-nowrap rounded-chip px-2 py-0.5 text-[11px]";

function ModelRow({ m, showEffort, isDefault, onChange, onDefault }: { m: FormModel; showEffort: boolean; isDefault: boolean; onChange: (p: Partial<FormModel>) => void; onDefault: () => void }) {
  const toggleEffort = (e: string) => {
    const efforts = m.efforts.includes(e) ? m.efforts.filter((x) => x !== e) : EFFORT_LEVELS.filter((x) => x === e || m.efforts.includes(x));
    onChange({ efforts, default_effort: efforts.length && !efforts.includes(m.default_effort) ? "" : m.default_effort });
  };
  const levels = m.efforts.length ? m.efforts : [...EFFORT_LEVELS];
  return (
    <li data-model={m.id} className="group border-b border-line px-3 py-2.5 last:border-b-0">
      <div className="flex items-center gap-2.5">
        <button type="button" role="checkbox" aria-checked={m.checked} aria-label={t("settings-providerwizard.use_model", { id: m.id })} onClick={() => onChange({ checked: !m.checked })}
          className="touch-hit shrink-0">
          <CheckMark on={m.checked} />
        </button>
        <span className="min-w-0 flex-1">
          <span className="block truncate font-mono text-[12.5px] text-ink">{m.id}</span>
          {m.name && <span className="block truncate text-[11px] text-ink-3">{m.name}</span>}
        </span>
        {isDefault ? (
          <span className={cx(MODEL_DEFAULT, "bg-accent-tint font-medium text-ink")}>{t("settings-providerwizard.default")}</span>
        ) : (
          // on an unchecked row it also checks it; there it shows on hover and focus (always on touch), so a long list
          // stays quiet, like the row actions of the other lists
          <button type="button" onClick={onDefault}
            className={cx(MODEL_DEFAULT, "text-ink-3 hover:bg-hover hover:text-ink",
              !m.checked && "opacity-0 focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100")}>
            {t("settings-providerwizard.set_default")}
          </button>
        )}
      </div>
      {m.checked && (
        <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2 pl-6.5">
          <label className="flex items-center gap-1.5 text-[11.5px] text-ink-3">
            <span className="whitespace-nowrap">{t("settings-providerwizard.context")}</span>
            <input value={m.context_window} onChange={(e) => onChange({ context_window: e.target.value })} inputMode="numeric" placeholder="200000" aria-label={t("settings-providerwizard.context_window", { id: m.id })}
              className={cx(SMALL, "w-[104px] font-mono tabular-nums")} />
          </label>
          {showEffort && <><div role="group" aria-label={t("settings-providerwizard.efforts_supported", { id: m.id })} className="flex flex-wrap gap-1">
            {EFFORT_LEVELS.map((e) => (
              <button key={e} type="button" aria-pressed={m.efforts.includes(e)} onClick={() => toggleEffort(e)}
                className={cx("touch-hit h-6 whitespace-nowrap rounded-chip px-2 text-[11px] transition-colors duration-150", m.efforts.includes(e) ? "bg-accent-tint font-medium text-ink" : "bg-inset text-ink-3 shadow-hairline hover:text-ink-2")}>
                {effortLabel(e)}
              </button>
            ))}
          </div>
          <label className="flex items-center gap-1.5 text-[11.5px] text-ink-3">
            <span className="whitespace-nowrap">{t("settings-providerwizard.default_effort_short")}</span>
            <select value={m.default_effort} onChange={(e) => onChange({ default_effort: e.target.value })} aria-label={t("settings-providerwizard.model_default_effort", { id: m.id })} className={SMALL}>
              <option value="">{t("settings-providerwizard.unspecified")}</option>
              {levels.map((e) => (
                <option key={e} value={e}>
                  {effortLabel(e)}
                </option>
              ))}
            </select>
          </label></>}
        </div>
      )}
    </li>
  );
}

function Advanced({ f, setF, set, hadEnv }: {
  f: ProviderForm;
  setF: React.Dispatch<React.SetStateAction<ProviderForm>>;
  set: <K extends keyof ProviderForm>(k: K) => (v: ProviderForm[K]) => void;
  hadEnv: boolean;
}) {
  const list = useId();
  const ids = useMemo(() => checkedIds(f), [f.models]);
  const launcher = f.kind !== "api";
  const chat = !launcher && f.api === "chat";
  if (chat) return <p className="text-[11.5px] leading-relaxed text-ink-3">{t("settings-providerwizard.chat_advanced_hint")}</p>;
  const tier = (k: "opus_model" | "sonnet_model" | "haiku_model" | "fable_model" | "small_model", label: string, hint?: string) => (
    <Labelled label={label} hint={hint}>
      <input value={f[k]} onChange={(e) => set(k)(e.target.value)} list={list} placeholder={t("settings-providerwizard.same_as_default")} aria-label={label} autoComplete="off" spellCheck={false} className={cx(INPUT, "font-mono")} />
    </Labelled>
  );
  return (
    <>
      <datalist id={list}>
        {ids.map((id) => (
          <option key={id} value={id} />
        ))}
      </datalist>
      {launcher && hasTiers(f) && (
        // the tiers people change most are in "Claude Code tiers" above (#4975); Fable and forcing stay here
        <div className="grid items-start gap-3 sm:grid-cols-2">
          <TierSelect label={t("settings-providerwizard.tier_model", { tier: "Fable" })} value={f.fable_model} ids={ids} def={f.model.trim()} auto={f.tier_source.fable === "auto"} onChange={(v) => setF((x) => setTier(x, "fable", v))} />
          <div className="flex items-center gap-3 sm:pt-5">
            <span className="min-w-0 flex-1">
              <span className="block text-[12px] font-medium text-ink-2">{t("settings-providerwizard.force_subagent")}</span>
              <span className="mt-0.5 block text-[11px] leading-relaxed text-ink-3">{t("settings-providerwizard.force_subagent_hint")}</span>
            </span>
            <Switch on={f.subagent_force} onChange={set("subagent_force")} label={t("settings-providerwizard.force_subagent")} />
          </div>
        </div>
      )}
      {launcher && !hasTiers(f) && (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            {tier("opus_model", t("settings-providerwizard.tier_model", { tier: "Opus" }))}
            {tier("sonnet_model", t("settings-providerwizard.tier_model", { tier: "Sonnet" }))}
            {tier("haiku_model", t("settings-providerwizard.tier_model", { tier: "Haiku" }))}
            {tier("fable_model", t("settings-providerwizard.tier_model", { tier: "Fable" }))}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            {tier("small_model", t("settings-providerwizard.small_model"), t("settings-providerwizard.small_model_hint"))}
            <Labelled label={t("settings-providerwizard.subagent_model")} hint={t("settings-providerwizard.subagent_hint")}>
              <div className="flex items-center gap-2">
                <input value={f.subagent_model} onChange={(e) => set("subagent_model")(e.target.value)} list={list} placeholder={t("settings-providerwizard.same_as_default")} aria-label={t("settings-providerwizard.subagent_model")} autoComplete="off" spellCheck={false} className={cx(INPUT, "font-mono")} />
                <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-[12px] text-ink-2">
                  {t("settings-providerwizard.force")}
                  <Switch on={f.subagent_force} onChange={set("subagent_force")} label={t("settings-providerwizard.force_label")} />
                </span>
              </div>
            </Labelled>
          </div>
        </>
      )}
      <SecretField
        label={t("settings-providerwizard.env")}
        multiline
        value={f.env}
        onChange={(v) => setF((x) => ({ ...x, env: v, env_touched: true }))}
        placeholder={hadEnv && !f.env_touched ? t("settings-providerwizard.env_set") : t("settings-providerwizard.env_placeholder")}
        hint={
          hadEnv && !f.env_touched ? (
            <button type="button" onClick={() => setF((x) => ({ ...x, env: "", env_touched: true }))} className="touch-hit text-red hover:underline">
              {t("settings-providerwizard.env_clear")}
            </button>
          ) : f.env_touched && hadEnv && !f.env.trim() ? (
            t("settings-providerwizard.env_cleared")
          ) : (
            t("settings-providerwizard.env_hint")
          )
        }
      />
      <div className="grid gap-3 sm:grid-cols-2">
        <TextField label={t("settings-providerwizard.proxy")} value={f.proxy} onChange={set("proxy")} mono placeholder="http://127.0.0.1:7890" hint="HTTP_PROXY / HTTPS_PROXY" />
        <TextField label="NO_PROXY" value={f.no_proxy} onChange={set("no_proxy")} mono placeholder="localhost,127.0.0.1" />
        <TextField label={t("settings-providerwizard.timeout")} value={f.timeout_ms} onChange={set("timeout_ms")} mono inputMode="numeric" placeholder="3000000" />
        <TextField label={t("settings-providerwizard.compact_window")} value={f.compact_window} onChange={set("compact_window")} mono inputMode="numeric" placeholder={t("settings-providerwizard.same_as_model_context")} />
        <TextField label={t("settings-providerwizard.max_context")} value={f.max_context} onChange={set("max_context")} mono inputMode="numeric" placeholder={t("settings-providerwizard.same_as_model_context")} />
        <Labelled label={t("settings-providerwizard.default_effort")}>
          <select value={f.effort} onChange={(e) => set("effort")(e.target.value)} aria-label={t("settings-providerwizard.default_effort")} className={INPUT}>
            <option value="">{t("settings-providerwizard.follow_model")}</option>
            {EFFORT_LEVELS.map((e) => (
              <option key={e} value={e}>
                {effortLabel(e)}
              </option>
            ))}
          </select>
        </Labelled>
      </div>
      {launcher && (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            <TextField label={t("settings-providerwizard.custom_model")} value={f.custom_model} onChange={set("custom_model")} mono placeholder={t("settings-providerwizard.custom_model_placeholder")} />
            <TextField label={t("settings-providerwizard.custom_model_name")} value={f.custom_model_name} onChange={set("custom_model_name")} />
          </div>
          <TextField label={t("settings-providerwizard.custom_model_description")} value={f.custom_model_description} onChange={set("custom_model_description")} hint={t("settings-providerwizard.custom_model_hint")} />
          <TextField label={t("settings-providerwizard.args")} value={f.args} onChange={set("args")} mono placeholder="--dangerously-skip-permissions" hint={t("settings-providerwizard.args_hint")} />
        </>
      )}
    </>
  );
}

/** A tier's model: empty (the session's model, `def` unless the session picks another; `empty` names what else it
 *  follows) or one of the checked models; a stored one that is not checked stays on the list. The default model is not
 *  offered again by name: empty already runs it, and follows the session when it picks another. "Auto" when it filled
 *  itself in (#4975). */
function TierSelect({ label, hint, value, ids, def, auto, empty, onChange }: { label: string; hint?: string; value: string; ids: string[]; def: string; auto: boolean; empty?: string; onChange: (v: string) => void }) {
  const id = useId();
  const options = [...ids.filter((m) => m !== def || m === value), ...(value && !ids.includes(value) ? [value] : [])];
  return (
    <Labelled htmlFor={id} hint={hint} label={
      // one height with or without the pill, so fields side by side line up
      <span className="inline-flex min-h-5 items-center gap-1.5">
        {label}
        {auto && <Pill>{t("settings-providerwizard.tier_auto")}</Pill>}
      </span>
    }>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)} aria-label={label} className={cx(INPUT, "font-mono")}>
        <option value="">{empty ?? (def ? t("settings-providerwizard.same_as_default_named", { model: def }) : t("settings-providerwizard.same_as_default"))}</option>
        {options.map((m) => (
          <option key={m} value={m}>
            {m}
          </option>
        ))}
      </select>
    </Labelled>
  );
}

const TIER_NAME: Record<TierSlot, () => string> = {
  opus: () => "Opus",
  sonnet: () => "Sonnet",
  light: () => t("settings-providerwizard.tier_light"),
  fable: () => "Fable",
};
const ROW_NAME: Record<TierRow, () => string> = {
  opus: TIER_NAME.opus,
  sonnet: TIER_NAME.sonnet,
  light: TIER_NAME.light,
  haiku: () => "Haiku",
  small: () => t("settings-providerwizard.small_model"),
  subagent: () => t("settings-providerwizard.tier_subagents"),
};
const ROW_HINT: Partial<Record<TierRow, () => string>> = {
  light: () => t("settings-providerwizard.tier_light_hint"),
  small: () => t("settings-providerwizard.small_model_hint"),
  subagent: () => t("settings-providerwizard.subagent_hint"),
};

/** "Sonnet → x, Haiku / small model → y": what taking a suggestion sets. */
const tierList = (tiers: Tiers) =>
  (Object.keys(TIER_NAME) as TierSlot[])
    .filter((s) => tiers[s])
    .map((s) => t("settings-providerwizard.tier_pair", { tier: TIER_NAME[s](), model: tiers[s]! }))
    .join(t("settings-providerwizard.tier_separator"));

/** The suggestion line's words: which of the Haiku tier and the background requests sit on the Opus model, if any. */
function adviceText(a: TierAdvice): string {
  const list = tierList(a.tiers);
  if (!a.sameAsOpus) return t("settings-providerwizard.tiers_suggested", { list });
  const v = { model: a.sameAsOpus, list };
  if (a.haiku && a.small) return t("settings-providerwizard.tiers_same_as_opus", v);
  return a.haiku ? t("settings-providerwizard.tiers_haiku_as_opus", v) : t("settings-providerwizard.tiers_small_as_opus", v);
}

/** ③ for a Claude Code provider (#4975): the model each tier, the background requests and subagents run, under the
 *  models, with "Auto" on what filled itself in; Adjust opens the editor in place. Below it, when the Haiku tier lands
 *  on the Opus model while a lighter one is checked, or a saved provider's empty tiers could use a checked model, one
 *  line says so and Apply takes it. Fable and forcing the subagent model stay under Advanced. */
function ClaudeTiers({ f, setF, saved, open, onToggle }: { f: ProviderForm; setF: React.Dispatch<React.SetStateAction<ProviderForm>>; saved: boolean; open: boolean; onToggle: () => void }) {
  const titleId = useId();
  const bodyId = useId();
  const ids = useMemo(() => checkedIds(f), [f.models]);
  const def = f.model.trim();
  // apart or together as the step opened: a row never disappears under the user while they edit it
  const [split] = useState(() => tiersSplit(f));
  const lines = tierLines(f, split);
  const advice = tierAdvice(f, saved);
  const value = (row: TierRow) => ({ opus: f.opus_model, sonnet: f.sonnet_model, light: f.small_model, haiku: f.haiku_model, small: f.small_model, subagent: f.subagent_model })[row];
  const change = (row: TierRow) => (v: string) =>
    setF((x) => (row === "haiku" ? { ...x, haiku_model: v } : row === "subagent" ? { ...x, subagent_model: v } : setTier(x, row === "small" ? "light" : row, v)));
  return (
    <section aria-labelledby={titleId} className="flex flex-col gap-2.5 rounded-card bg-inset p-3 shadow-hairline">
      <div className="flex items-start gap-3">
        <span className="min-w-0 flex-1">
          <span id={titleId} className="block text-[12.5px] font-medium text-ink-2">{t("settings-providerwizard.tiers_title")}</span>
          <span className="mt-0.5 block text-[11px] leading-relaxed text-ink-3">{t("settings-providerwizard.tiers_intro")}</span>
        </span>
        <button type="button" onClick={onToggle} aria-expanded={open} aria-controls={bodyId}
          className="touch-hit inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[12px] font-medium text-accent-ink hover:underline">
          {open ? t("settings-providerwizard.tiers_close") : t("settings-providerwizard.tiers_adjust")}
          <Chevron open={open} from="down" size={10} />
        </button>
      </div>
      <div id={bodyId}>
        {open ? (
          <div className="grid gap-3 sm:grid-cols-2">
            {lines.map((l) => (
              <TierSelect key={l.row} label={ROW_NAME[l.row]()} hint={ROW_HINT[l.row]?.()} value={value(l.row)} ids={ids} def={def} auto={l.auto} onChange={change(l.row)}
                // left empty, the Haiku tier runs the small model
                empty={l.row === "haiku" && f.small_model.trim() ? t("settings-providerwizard.same_as_small", { model: f.small_model.trim() }) : undefined} />
            ))}
          </div>
        ) : (
          <dl className="grid grid-cols-[max-content_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1.5">
            {lines.map((l) => (
              <div key={l.row} className="contents">
                <dt className="text-[11.5px] text-ink-3">{ROW_NAME[l.row]()}</dt>
                <dd className="flex min-w-0 items-center gap-1.5">
                  <span className={cx("truncate font-mono text-[12px]", l.model ? "text-ink" : "text-ink-3")}>{l.model || t("settings-providerwizard.same_as_default")}</span>
                  {l.auto ? <Pill>{t("settings-providerwizard.tier_auto")}</Pill> : l.follows && l.model ? (
                    <span className="shrink-0 whitespace-nowrap text-[11px] text-ink-3">{l.follows === "small" ? t("settings-providerwizard.tier_follows_small") : t("settings-providerwizard.tier_is_default")}</span>
                  ) : null}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
      {lines.some((l) => l.auto) && <p className="text-[11px] leading-relaxed text-ink-3">{t("settings-providerwizard.tiers_auto_note")}</p>}
      {advice && (
        <div role="status" className={cx("flex items-start gap-1.5 text-[12px] leading-relaxed", advice.sameAsOpus ? "text-orange" : "text-ink-2")}>
          <Icon name={advice.sameAsOpus ? "warning" : "sparkles"} size={12} className="mt-1 shrink-0" />
          <span className="min-w-0 flex-1 break-words">
            {adviceText(advice)}
          </span>
          <LineAction onClick={() => setF((x) => applyTiers(x, advice.tiers))}>{t("settings-providerwizard.tiers_apply")}</LineAction>
        </div>
      )}
    </section>
  );
}
