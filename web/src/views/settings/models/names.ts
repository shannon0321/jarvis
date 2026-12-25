// What names the models on Settings › Models: each launcher's own list, read once in the page's life from a computer that
// has it (lib/session-models.ts keeps them for every place), and the makers' names for a gateway's ids.
import { useEffect, useMemo } from "react";
import { t } from "../../../i18n";
import { agentId } from "../../../lib/agent-kind";
import type { LauncherModels } from "../../../lib/launcher-models";
import { providerAgent, providerName, type ModelProvider } from "../../../lib/model-config";
import { signsInAs } from "../../../lib/model-accounts";
import type { ReadSetup } from "../../../lib/model-uses";
import { knownModelNames, levelInId, plainModel } from "../../../lib/plain-model";
import { modelList, readModels, useModelLists, type ModelList } from "../../../lib/session-models";
import { useStore } from "../../../lib/store";
import { useUsageWindows } from "../../../lib/usage-windows";

/** A launcher and the computers it is on. */
export interface Placed {
  name: string;
  machines?: string[];
}

export interface ModelNames {
  /** A launcher's list as last read. */
  listOf: (launcher: string) => ModelList;
  known: string[];
  /** A setup in words. */
  read: (launcher: string, model?: string, effort?: string) => ReadSetup;
  /** What `ReadSetup.account` is called. */
  accountName: (account: string) => string;
}

/** `placed`: whose lists are read. `providers`: the model configuration's, which say whose program a launcher runs. */
export function useModelNames(placed: readonly Placed[], providers: readonly ModelProvider[]): ModelNames {
  const version = useModelLists(), usage = useUsageWindows();
  const online = useStore((s) => s.machines.filter((m) => m.online).map((m) => m.id).join("\n"));
  // name → the first computer at hand that has it
  const at = useMemo(() => {
    const here = online.split("\n").filter(Boolean);
    return new Map(placed.flatMap(({ name, machines }) => {
      const machine = here.find((id) => !machines?.length || machines.includes(id));
      return machine ? [[name, machine] as const] : [];
    }));
  }, [placed, online]);
  useEffect(() => {
    for (const [name, machine] of at) void readModels(machine, name);
  }, [at]);
  return useMemo(() => {
    const listOf = (launcher: string): ModelList => {
      const machine = at.get(launcher);
      return machine ? modelList(machine, launcher) : { list: null };
    };
    const lists = [...at.keys()].map((name) => listOf(name).list).filter((list): list is LauncherModels => !!list);
    const known = knownModelNames(lists);
    const read = (launcher: string, model = "", effort = ""): ReadSetup => {
      const provider = providers.find((v) => v.id === `launcher.${launcher}`), engine = provider?.kind === "api" ? "" : agentId(providerAgent(provider, `launcher.${launcher}`));
      const id = model || provider?.model || "default", level = effort || levelInId(id);
      return { engine, model: plainModel(id, listOf(launcher).list, known) || t("chat-modelpill.default_model"), ...(level ? { effort: level } : {}), account: signsInAs(launcher, engine, usage) };
    };
    const accountName = (account: string) => usage.find((a) => a.id === account)?.name.trim() || (providerName(`launcher.${account}`, [...providers]) ?? account);
    return { listOf, known, read, accountName };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `version` stands for the lists read
  }, [at, providers, usage, version]);
}
