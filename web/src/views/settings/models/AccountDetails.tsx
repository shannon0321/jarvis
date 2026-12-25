// What a card of Settings › Models opens to, in place: how to sign in again where that is what's missing, all its models
// where the card named only some, the computers it runs on, a real try, and last, folded, every launcher of the account
// with what only its technical details say.
import { useState, type ReactNode } from "react";
import { t } from "../../../i18n";
import { copyText } from "../../../lib/clipboard";
import { computerIcon } from "../../../lib/computer-icon";
import { accountMachines, type ModelAccount, type Trouble } from "../../../lib/model-accounts";
import { useStore } from "../../../lib/store";
import { Button, Collapse, cx, IconButton } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Chevron } from "../../../ui/icons/IconTurn";
import { NAMED } from "./Accounts";
import { CheckLines, LauncherRow, type LauncherActions } from "./LauncherDetails";
import { useLauncherCheck, type LauncherView } from "./launchers";

export function AccountDetails({ account: a, models, trouble, help, shown, ...actions }: {
  account: ModelAccount<LauncherView>;
  models: string[];
  trouble?: Trouble;
  /** The way to sign in, or to another key, was asked for on the card. */
  help: boolean;
  /** The launcher that a link opened the page on: its technical details are open. */
  shown?: string;
} & LauncherActions) {
  const machines = useStore((s) => s.machines);
  const [deep, setDeep] = useState(Boolean(shown)), [open, setOpen] = useState(shown);
  const [seen, setSeen] = useState(shown);
  if (seen !== shown) {
    // another link while the card is open
    setSeen(shown);
    if (shown) (setDeep(true), setOpen(shown));
  }
  const nameOf = (id: string) => machines.find((m) => m.id === id)?.name ?? id;
  const at = accountMachines(a), online = at.filter((id) => machines.find((m) => m.id === id)?.online !== false);
  const first = trouble?.launcher ? a.members.find((m) => m.launcher.name === trouble.launcher) ?? a.members[0] : a.members[0];
  const { checks, run, running, possible } = useLauncherCheck(first.launcher, online.filter((id) => first.machines.includes(id)));
  const where = trouble?.machine ? nameOf(trouble.machine) : "";
  return (
    <>
      {help && trouble?.remedy === "login" && (
        <div data-model-help className="flex flex-col gap-2 text-label leading-[1.5] text-ink-2">
          <p>{t("settings-models.help_login", { machine: where })}</p>
          <div className="flex min-w-0 items-center gap-1 self-start rounded-control bg-page py-0.5 pr-0.5 pl-3 shadow-hairline">
            <code className="min-w-0 truncate font-mono text-ink">{first.launcher.name}</code>
            <IconButton icon="copy" label={t("settings-models.copy")} size={28} iconSize={13} onClick={() => void copyText(first.launcher.name)} />
          </div>
        </div>
      )}
      {help && trouble?.remedy === "key" && <p data-model-help className="text-label leading-[1.5] text-ink-2">{t("settings-models.help_key", { machine: where })}</p>}
      {models.length > NAMED && <Part label={t("settings-models.models")}>{models.join(t("settings-models.comma"))}</Part>}
      {at.length > 0 && (
        <Part label={t("settings-models.computers")}>
          <span className="flex flex-wrap gap-x-5 gap-y-1.5">
            {at.map((id) => {
              const m = machines.find((x) => x.id === id);
              return <span key={id} className={cx("inline-flex min-w-0 items-center gap-1.5", m?.online === false && "text-ink-3")}><Icon name={computerIcon(m)} size={14} className="shrink-0 text-ink-3" /><span className="min-w-0 truncate">{nameOf(id)}</span>{m?.online === false && t("settings-models.away")}</span>;
            })}
          </span>
        </Part>
      )}
      <div className="flex flex-col gap-2">
        <Button size="sm" icon="run" busy={running} disabled={!possible} onClick={() => void run()} className="self-start">{t("settings-models.test")}</Button>
        <CheckLines checks={checks} nameOf={(id) => (id ? nameOf(id) : a.name)} plain />
      </div>
      <div>
        <button type="button" aria-expanded={deep} onClick={() => setDeep(!deep)} className="-ml-1 inline-flex h-7 items-center gap-1.5 rounded-control px-1 text-label text-ink-2 transition-colors duration-(--dur-touch) hover:text-ink focus-ring">
          <Chevron open={deep} size={11} />{t("settings-models.details")}
        </button>
        <Collapse open={deep} lazy>
          <div className="mt-1.5 divide-y divide-line overflow-hidden rounded-control bg-inset shadow-hairline">
            {a.members.map(({ launcher: l }) => <LauncherRow key={l.name} launcher={l} open={open === l.name} onToggle={() => setOpen(open === l.name ? undefined : l.name)} {...actions} />)}
          </div>
        </Collapse>
      </div>
    </>
  );
}

function Part({ label, children }: { label: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5 text-label leading-[1.5] text-ink-2">
      <h4 className="text-ink-3">{label}</h4>
      {children}
    </section>
  );
}
