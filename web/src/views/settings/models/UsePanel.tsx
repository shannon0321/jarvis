// The model panel of a use that Settings › Models saves itself: what a pick saves holds from the next Agent or the next job.
import { useEffect, useMemo, useState } from "react";
import { t } from "../../../i18n";
import { ApiError, errorText } from "../../../lib/api";
import type { ModelProvider, ModelPurpose } from "../../../lib/model-config";
import { saveModelPurpose } from "../../../lib/model-config-execution";
import type { PanelConfig } from "../../../lib/model-panel";
import { panelForUse, patchForUse, providersForUse } from "../../../lib/model-use-panel";
import { launcherOf } from "../../../lib/model-uses";
import { usePanelQuotas } from "../../../lib/panel-quotas";
import { modelList, readModels, useModelLists } from "../../../lib/session-models";
import { useStore } from "../../../lib/store";
import { toast } from "../../../ui/atoms";
import { ModelPanel } from "../../../ui/model-panel/ModelPanel";

export function UsePanel({ manager, purpose, name, providers, anchor, onClose, onSaved }: {
  manager: string;
  purpose: ModelPurpose;
  /** Whose model it is, on top of the panel. */
  name: string;
  providers: ModelProvider[];
  anchor: HTMLElement;
  onClose: () => void;
  onSaved: () => void;
}) {
  const version = useModelLists();
  // what the last save here answered, until the configuration read again has it
  const [saved, setSaved] = useState(purpose);
  const use = saved.revision > purpose.revision ? saved : purpose;
  const online = useStore((s) => s.machines.filter((m) => m.online).map((m) => m.id).join("\n"));
  // launcher → the computer whose list stands for it: the use's own first
  const at = useMemo(() => {
    const here = online.split("\n").filter(Boolean).sort((a, b) => Number(b === use.machine_id) - Number(a === use.machine_id));
    return new Map(providersForUse(use, providers).flatMap((v) => {
      const machine = v.kind === "launcher" ? here.find((id) => !v.machines?.length || v.machines.includes(id)) : undefined;
      return machine ? [[launcherOf(v.id), machine] as const] : [];
    }));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a use's launchers don't change with what is picked
  }, [use.id, use.machine_id, providers, online]);
  const runs = launcherOf(use.effective?.provider);
  useEffect(() => {
    for (const [launcher, machine] of at) void readModels(machine, launcher, { again: true, first: launcher === runs });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  }, [at]);
  const { providers: shown, state } = useMemo(
    () => panelForUse(use, providers, (launcher) => { const machine = at.get(launcher); return machine ? modelList(machine, launcher) : { list: null }; }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `version` stands for the lists read
    [use, providers, at, version],
  );
  const quotas = usePanelQuotas(at.get(runs) ?? [...at.values()][0] ?? "", shown);
  const onPick = async (config: PanelConfig) => {
    try {
      setSaved((await saveModelPurpose(use, patchForUse(use, providers, config), manager)).purpose);
      toast(t("settings-modelconfiguration.saved"), "ok");
      onSaved();
      return true;
    } catch (e) {
      const elsewhere = e instanceof ApiError && e.status === 409;
      toast(elsewhere ? t("settings-models.changed_elsewhere") : errorText(e), "error");
      if (elsewhere) onSaved();
      return false;
    }
  };
  return (
    <ModelPanel anchor={anchor} onClose={onClose} providers={shown} state={shown.length ? state : { ...state, note: t("settings-models.none_fit"), noteTone: "info" }} scope="agent" quotas={quotas} onPick={onPick}
      onApplyCurrent={async (patch) => (state.current ? onPick({ ...state.current, ...patch }) : false)}
      onReload={(launcher) => { const machine = at.get(launcher); if (machine) void readModels(machine, launcher, { refresh: true, first: true }); }}
      onConfigure={() => document.getElementById("settings-providers")?.scrollIntoView({ block: "start" })}
      header={<p className="border-b border-line px-3.5 py-2 text-label text-ink-2">{t("settings-models.change_label", { name })}</p>} />
  );
}
