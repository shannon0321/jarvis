import { useState } from "react";
import { t } from "../../../i18n";
import { ApiError } from "../../../lib/api";
import { contextError } from "../../../lib/context-errors";
import { contextDraft, contextOptions, contextPolicy, contextProblem, samePolicy, type ContextOptions } from "../../../lib/context-policy";
import type { ModelConfigurationBody } from "../../../lib/model-config";
import { saveModelPurpose, saveTierContext } from "../../../lib/model-config-execution";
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
  saved?: ContextPolicy;
  inherited?: ContextPolicy;
  version: string | number;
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
  if (profile && version) {
    for (const tier of config.tiers ?? []) {
      targets.push({
        ...tier, id: `tier/${tier.name}`, profile: profile.name, title: kindTitle(tier), saved: tier.context_policy, version,
        save: async (policy) => {
          const saved = await saveTierContext(manager, profile.id, version, tier.name, policy);
          if (saved.profile !== profile.id || saved.tier !== tier.name) throw new Error(t("context-policy.stale"));
          return saved.context_policy;
        },
      });
    }
  }
  for (const purpose of config.purposes) {
    if (!purpose.fields?.includes("context_policy")) continue;
    const { provider, model, effort } = purpose.effective;
    const parent = config.purposes.find((p) => p.id === purpose.parent)?.effective;
    targets.push({
      inherited: parent?.provider === provider && (!parent?.model || parent.model === model) ? parent?.context_policy : undefined,
      id: purpose.id, title: purpose.name, launcher: launcherOf(provider), model, effort,
      saved: purpose.override.context_policy, version: purpose.revision,
      save: async (policy) => (await saveModelPurpose(purpose, { revision: purpose.revision, context_policy: policy }, manager)).purpose.override.context_policy,
    });
  }
  const target = targets.find((item) => item.id === id) ?? targets[0];
  if (!target) return null;
  const launcher = launchers.find((l) => l.name === target.launcher);
  const model = target.model || launcher?.model || "";
  const options = contextOptions(names.listOf(target.launcher).list?.models ?? [], model, target.effort, launcher);
  options.purpose = target.inherited;
  options.capability ??= launcher?.context_models?.[model];
  const name = names.read(target.launcher, model, target.effort);
  return (
    <section className="mt-2 rounded-card bg-surface shadow-card" data-context-settings>
      <button type="button" className="flex min-h-11 w-full items-center justify-between gap-2 rounded-card px-4 text-meta font-medium text-ink hover:bg-hover"
        aria-expanded={open} onClick={() => setOpen(!open)}>
        {t("context-policy.settings")}
        <Chevron open={open} size={12} />
      </button>
      <Collapse open={open} lazy>
        <div className="flex flex-col gap-3 px-4 pt-1 pb-4">
          <select aria-label={t("context-policy.scope")} className="focus-ring min-h-11 w-full min-w-0 rounded-control bg-inset px-2 text-reading text-ink"
            value={target.id} onChange={(e) => setId(e.target.value)}>
            {targets.map((item) => <option key={item.id} value={item.id}>{item.title}</option>)}
          </select>
          <p className="text-label text-ink-2 [overflow-wrap:anywhere]">{[name.model, name.effort && effortTitle(name.effort), launcher?.display_name || names.accountName(name.account), target.profile].filter(Boolean).join(" · ")}</p>
          <EditContext key={JSON.stringify([manager, profile?.id, target.id, target.version])} target={target} options={options} onChanged={onChanged} />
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
        <Button tone="primary" className="min-h-11 shrink-0" disabled={Boolean(problem) || samePolicy(policy, target.saved)} busy={busy} onClick={() => void save()}>{t("common.save")}</Button>
      </div>
    </fieldset>
  );
}
