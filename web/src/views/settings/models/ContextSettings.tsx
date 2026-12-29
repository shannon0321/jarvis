import { Select } from "../../../ui/Select";
import { useState } from "react";
import { t } from "../../../i18n";
import { ApiError } from "../../../lib/api";
import { contextError } from "../../../lib/context-errors";
import { contextDraft, contextOptions, contextPolicy, contextProblem, samePolicy, type ContextOptions } from "../../../lib/context-policy";
import type { ModelConfigurationBody } from "../../../lib/model-config";
import { saveModelPurpose, saveTierContext, saveTierSpeed } from "../../../lib/model-config-execution";
import { bindingSpeed, currentModelRow } from "../../../lib/session-models";
import { SpeedSetting } from "./SpeedSetting";
import { effortTitle } from "../../../lib/session-actions";
import { kindTitle, launcherOf } from "../../../lib/model-uses";
import type { ContextPolicy } from "../../../lib/types";
import { Button, Collapse, toast } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { ContextFields } from "../../ContextFields";
import type { LauncherView } from "./launchers";
import type { ModelNames } from "./names";

interface Target {
  id: string;
  profile?: string;
  title: string;
  launcher: string;
  model?: string;
  effort?: string;
  speed?: string;
  inheritedSpeed?: string;
  saveSpeed?: (speed: string) => Promise<string | undefined>;
  saved?: ContextPolicy;
  inherited?: ContextPolicy;
  context: boolean;
  save: (policy: ContextPolicy) => Promise<ContextPolicy | undefined>;
}

/** Grouping in the model summary never merges two independently editable tiers. */
export function ContextSettings({ manager, config, names, launchers, onChanged }: {
  manager: string;
  config: ModelConfigurationBody;
  names: ModelNames;
  launchers: LauncherView[];
  onChanged: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [id, setId] = useState("");
  const { tiers_profile: profile, tier_context_version: version } = config;
  const targets: Target[] = [];
  const agents = config.purposes.find((p) => p.id === "agent.new")?.effective;
  if (profile && version) {
    for (const tier of config.tiers ?? []) {
      targets.push({
        ...tier, id: `tier/${tier.name}`, profile: profile.name, title: kindTitle(tier), saved: tier.context_policy, context: true,
        inheritedSpeed: agents && launcherOf(agents.provider) === tier.launcher
          ? bindingSpeed(names.listOf(tier.launcher).list?.models ?? [], tier.model || agents.model, agents.model, agents.speed) : undefined,
        model: tier.model || (launcherOf(agents?.provider) === tier.launcher ? agents?.model : undefined),
        saveSpeed: async (speed) => {
          const saved = await saveTierSpeed(manager, profile.id, version, tier.name, speed);
          if (saved.profile !== profile.id || saved.tier !== tier.name) throw new Error(t("context-policy.stale"));
          return saved.speed;
        },
        save: async (policy) => {
          const saved = await saveTierContext(manager, profile.id, version, tier.name, policy);
          if (saved.profile !== profile.id || saved.tier !== tier.name) throw new Error(t("context-policy.stale"));
          return saved.context_policy;
        },
      });
    }
  }
  for (const purpose of config.purposes) {
    const context = purpose.fields?.includes("context_policy");
    const speed = purpose.fields?.includes("speed");
    if (!context && !speed) continue;
    const { provider, model, effort } = purpose.effective;
    if (!context && !currentModelRow(names.listOf(launcherOf(provider)).list?.models ?? [], model)?.speeds?.length) continue;
    const parent = config.purposes.find((p) => p.id === purpose.parent)?.effective;
    targets.push({
      inherited: parent?.provider === provider && (!parent?.model || parent.model === model) ? parent?.context_policy : undefined,
      id: purpose.id, title: purpose.name, launcher: launcherOf(provider), model, effort,
      speed: purpose.override.speed,
      inheritedSpeed: parent && parent.provider === provider ? bindingSpeed(names.listOf(launcherOf(provider)).list?.models ?? [], model, parent.model, parent.speed) : undefined,
      saveSpeed: speed ? async (value) => (await saveModelPurpose(purpose, { revision: purpose.revision, speed: value || null }, manager)).purpose.override.speed : undefined,
      saved: purpose.override.context_policy, context: Boolean(context),
      save: async (policy) => (await saveModelPurpose(purpose, { revision: purpose.revision, context_policy: policy }, manager)).purpose.override.context_policy,
    });
  }
  const target = targets.find((item) => item.id === id) ?? targets[0];
  if (!target) return null;
  const launcher = launchers.find((l) => l.name === target.launcher);
  const model = target.model || launcher?.model || "";
  const speedsOf = (item: Target) => currentModelRow(names.listOf(item.launcher).list?.models ?? [], item.model || launchers.find((l) => l.name === item.launcher)?.model)?.speeds;
  const options = contextOptions(names.listOf(target.launcher).list?.models ?? [], model, target.effort, launcher);
  options.purpose = target.inherited;
  options.capability ??= launcher?.context_models?.[model];
  const name = names.read(target.launcher, model, target.effort);
  return (
    <section className="mt-2 rounded-card bg-surface shadow-card" data-context-settings>
      <button type="button" className="flex h-8 w-full items-center justify-between gap-2 rounded-card pointer-coarse:min-h-11 px-4 text-meta font-medium text-ink hover:bg-hover"
        aria-expanded={open} onClick={() => setOpen(!open)}>
        {targets.some((item) => item.saveSpeed && speedsOf(item)?.length) ? t("context-policy.speed_settings") : t("context-policy.settings")}
        <Chevron open={open} size={12} />
      </button>
      <Collapse open={open} lazy>
        <div className="flex flex-col gap-3 px-4 pt-1 pb-4">
          <Select aria-label={t("context-policy.scope")} className="w-full" value={target.id} onChange={setId}
            options={targets.map((item) => ({ value: item.id, label: item.title }))} />
          <p className="text-label text-ink-2 [overflow-wrap:anywhere]">{[name.model, name.effort && effortTitle(name.effort), launcher?.display_name || names.accountName(name.account), target.profile].filter(Boolean).join(" · ")}</p>
          {target.saveSpeed && <SpeedSetting speeds={speedsOf(target)} value={target.speed} inherited={target.inheritedSpeed || launcher?.speed}
            save={target.saveSpeed} onChanged={onChanged} />}
          {target.context && <EditContext key={JSON.stringify([manager, profile?.id, target.id, target.launcher, target.model, target.saved])} target={target} options={options} onChanged={onChanged} />}
        </div>
      </Collapse>
    </section>
  );
}

function EditContext({ target, options, onChanged }: { target: Target; options: ContextOptions; onChanged: () => void }) {
  const [draft, setDraft] = useState(() => contextDraft(target.saved));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const policy = contextPolicy(draft);
  const problem = contextProblem(draft, options);
  const save = async () => {
    setBusy(true);
    try {
      const saved = await target.save(policy);
      if (!samePolicy(saved, policy)) {
        setError(t("context-policy.stale"));
        return;
      }
      toast(t("settings-modelconfiguration.saved"), "ok");
      onChanged();
    } catch (e) {
      setError(e instanceof ApiError && e.status === 409 ? t("settings-models.changed_elsewhere") : contextError(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <fieldset disabled={busy} className="min-w-0">
      <ContextFields options={options} draft={draft} onChange={(next) => { setDraft(next); setError(""); }} />
      {(problem || error) && <p role="alert" className="mt-2 text-label text-red">{problem || error}</p>}
      <div className="mt-3 flex items-center justify-between gap-3">
        <p className="text-submeta text-ink-2">{t("context-policy.future")}</p>
        <Button tone="primary" className="shrink-0 pointer-coarse:min-h-11" disabled={Boolean(problem) || samePolicy(policy, target.saved)} busy={busy} onClick={() => void save()}>{t("common.save")}</Button>
      </div>
    </fieldset>
  );
}
