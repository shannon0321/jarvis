// Settings › Models, second half, with what it says it from: the launchers by what they sign in to (lib/model-accounts.ts),
// the usage bars' accounts, what a gateway tells of its budget, and the launchers' last checks for the one thing that is
// wrong and what a person can do about it.
import { useMemo, useRef, useState } from "react";
import { formatList, t } from "../../../i18n";
import { api, enc, errorText } from "../../../lib/api";
import { managedProvider } from "../../../lib/compatibility";
import type { LauncherSync } from "../../../lib/launcher-list";
import { launcherFailing, type LauncherHealthRecord } from "../../../lib/machine-alerts";
import { accountModels, accountNote, accountTrouble, modelAccounts, quotaLines, type ModelAccount, type Trouble } from "../../../lib/model-accounts";
import { useStore } from "../../../lib/store";
import { useUsageWindows } from "../../../lib/usage-windows";
import { useLauncherHealth } from "../../../lib/use-launcher-health";
import { Button, toast } from "../../../ui/atoms";
import { AccountDetails } from "./AccountDetails";
import { AccountRow } from "./Accounts";
import type { LauncherActions } from "./LauncherDetails";
import { launcherMachines, useGatewayQuotas, type LauncherView } from "./launchers";
import type { ModelNames } from "./names";

type Account = ModelAccount<LauncherView>;

/** The launchers by account; the ones in use lead. */
export function useAccounts(launchers: LauncherView[] | null, inUse: ReadonlySet<string>): Account[] {
  const machines = useStore((s) => s.machines), usage = useUsageWindows();
  return useMemo(() => modelAccounts({
    launchers: launchers ?? [], usage, inUse,
    machinesOf: (l) => launcherMachines(l, machines),
    nameOf: (id) => machines.find((m) => m.id === id)?.name ?? id,
  }), [launchers, usage, inUse, machines]);
}

export function AccountsCard({ accounts, names, inUse, sync, reloading, shown, onReload, ...actions }: {
  accounts: Account[];
  names: ModelNames;
  inUse: ReadonlySet<string>;
  sync: LauncherSync[];
  reloading: boolean;
  /** The launcher that a link opened the page on. */
  shown?: string;
  onReload: () => void;
} & LauncherActions) {
  const machines = useStore((s) => s.machines);
  const { list: records, merge } = useLauncherHealth();
  const quotas = useGatewayQuotas(accounts.filter((a) => a.gateway && !a.usage).map((a) => a.members[0].launcher.name).sort().join("\n"));
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set()), [help, setHelp] = useState(""), [trying, setTrying] = useState("");
  const nameOf = (id: string) => machines.find((m) => m.id === id)?.name ?? id;
  const toggle = (key: string, on: boolean) => setOpen((now) => new Set(on ? [...now, key] : [...now].filter((k) => k !== key)));

  // the card a link means opens and comes into view, once
  const target = shown && accounts.find((a) => a.members.some((m) => m.launcher.name === shown))?.key;
  const [met, setMet] = useState<string>();
  if (target && met !== shown) {
    setMet(shown);
    toggle(target, true);
  }
  const came = useRef("");
  const into = (el: HTMLDivElement | null) => {
    if (!el || !shown || came.current === shown) return;
    came.current = shown;
    el.scrollIntoView?.({ block: "start" });
  };

  const retry = async (key: string, { machine = "", launcher = "" }: Trouble) => {
    setTrying(key);
    try {
      const r = await api<{ records?: LauncherHealthRecord[] }>(`/launchers/health/check?machine=${enc(machine)}&launcher=${enc(launcher)}`, { method: "POST", timeout: 180_000 });
      const now = (r.records ?? []).filter((x) => x.launcher === launcher);
      merge(now);
      if (now[0] && launcherFailing(now[0])) toast(t("machines-alerts.launcher_still_failing"), "error");
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setTrying("");
    }
  };
  const act = (a: Account, trouble: Trouble) => {
    const launcher = a.members.find((m) => m.launcher.name === trouble.launcher)?.launcher;
    if (trouble.remedy === "retry") return void retry(a.key, trouble);
    // only a key that Persona keeps is entered here
    if (trouble.remedy === "key" && launcher && managedProvider(launcher.source)) return actions.onEdit(launcher);
    setHelp(a.key);
    toggle(a.key, true);
  };

  const now = Date.now();
  const unread = sync.filter((s) => s.state !== "ok" && s.state !== "offline");
  return (
    <>
      <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
        {accounts.map((a) => {
          const first = a.members[0].launcher.name, quota = quotaLines(a.usage, quotas[first], now);
          const trouble = accountTrouble(a, { quota, records, inUse, online: (id) => machines.find((m) => m.id === id)?.online !== false, nameOf, now });
          const models = accountModels(a, (l) => names.listOf(l.name).list, names.known);
          return (
            <div key={a.key} ref={a.key === target ? into : undefined} className="scroll-mt-4">
              <AccountRow account={a} models={models} quota={quota} note={accountNote(a, quotas[first])} trouble={trouble} open={open.has(a.key)} onToggle={() => toggle(a.key, !open.has(a.key))}
                action={trouble?.remedy && <Button size="sm" tone="quiet" busy={trying === a.key} onClick={() => act(a, trouble)}>{t(`settings-models.do_${trouble.remedy}`)}</Button>}>
                <AccountDetails account={a} models={models} trouble={trouble} help={help === a.key} shown={a.key === target ? shown : undefined} {...actions} />
              </AccountRow>
            </div>
          );
        })}
        {!accounts.length && <p className="px-4 py-3 text-label text-ink-3">{t("settings-models.none")}</p>}
      </div>
      {unread.length > 0 && (
        <p className="mt-2 flex items-center gap-1 px-1 text-label text-ink-3">
          <span className="min-w-0">{t("settings-models.unread", { machines: formatList(unread.map((s) => s.name || nameOf(s.machine)), { type: "conjunction", style: "narrow" }) })}</span>
          <Button size="sm" tone="quiet" busy={reloading} onClick={onReload}>{t("settings-models.do_retry")}</Button>
        </p>
      )}
    </>
  );
}
