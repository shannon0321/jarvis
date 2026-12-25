// Settings › Models › Advanced: everything technical in one place, folded. A search over every launcher, hidden ones too,
// importing from a computer's aliases, when each computer last answered, and every use of a model with its calls.
import { useState } from "react";
import { t } from "../../../i18n";
import { managedProvider } from "../../../lib/compatibility";
import { syncStateText, type LauncherSync } from "../../../lib/launcher-list";
import { providerTitle } from "../../../lib/provider-names";
import { useStore } from "../../../lib/store";
import { Button, cx, IconButton } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ModelConfiguration, type LoadedConfiguration } from "../ModelConfiguration";
import { Group } from "../SettingsParts";
import { LauncherRow, type LauncherActions } from "./LauncherDetails";
import type { LauncherView } from "./launchers";

/** The ones Persona keeps, then the computers' own, then the hidden ones. */
const place = (l: LauncherView) => (l.hidden ? 2 : managedProvider(l.source) ? 0 : 1);

export function Advanced({ launchers, sync, reloading, shown, manager, config, purpose, onPurpose, onReload, onImport, ...actions }: {
  launchers: LauncherView[];
  sync: LauncherSync[];
  reloading: boolean;
  /** The launcher that a link opened the page on, when no account has it. */
  shown?: string;
  manager: string;
  config: LoadedConfiguration;
  /** The use whose editor is open. */
  purpose: string | null;
  onPurpose: (id: string | null) => void;
  onReload: () => void;
  onImport: () => void;
} & LauncherActions) {
  const machines = useStore((s) => s.machines);
  const [query, setQuery] = useState(""), [open, setOpen] = useState(shown);
  const name = (id: string) => sync.find((s) => s.machine === id)?.name || machines.find((m) => m.id === id)?.name || id;
  const q = query.trim().toLowerCase();
  const rows = launchers.filter((l) => !q || [l.name, l.display_name, providerTitle(l), l.model, l.small_model, l.base_url,
    ...(l.machines ?? []).map(name)].some((v) => v?.toLowerCase().includes(q))).sort((a, b) => place(a) - place(b));
  return (
    <div className="flex flex-col gap-7 pt-3">
      <section>
        <div className="mb-3 flex items-center gap-1">
          <label className="mr-1 flex h-8 min-w-0 flex-1 items-center gap-2 rounded-control bg-surface px-3 shadow-hairline focus-within:shadow-[inset_0_0_0_1px_var(--accent)]">
            <Icon name="search" size={13} className="text-ink-3" />
            <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t("settings.search_placeholder")} aria-label={t("settings.search_providers")} className="min-w-0 flex-1 bg-transparent text-label text-ink outline-none placeholder:text-ink-3" />
            {query && <IconButton icon="x" label={t("settings.clear")} size={22} iconSize={12} onClick={() => setQuery("")} />}
          </label>
          <Button tone="quiet" icon="download" title={t("settings-providerimport.title")} onClick={onImport}><span className="max-sm:sr-only">{t("settings-providerimport.import")}</span></Button>
          <IconButton icon="retry" label={t("settings-models.reload")} busy={reloading} onClick={onReload} />
        </div>
        {rows.length > 0
          ? <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">{rows.map((l) => <LauncherRow key={l.name} launcher={l} open={open === l.name} onToggle={() => setOpen(open === l.name ? undefined : l.name)} {...actions} />)}</div>
          : q && <p className="py-6 text-center text-label text-ink-3">{t("settings.no_matching_providers", { query })}</p>}
      </section>
      {sync.length > 0 && (
        <Group title={t("settings-models.computers")}>
          {sync.map((s) => {
            const state = syncStateText(s);
            return (
              <div key={s.machine} className="flex items-baseline gap-3 px-4 py-2.5 text-label">
                <span className="shrink-0 text-ink">{name(s.machine)}</span>
                <span className="min-w-0 flex-1 truncate text-ink-3" title={state.detail}>{state.detail}</span>
                <span className={cx("shrink-0", state.tone === "red" ? "text-red" : state.tone === "orange" ? "text-attention" : "text-ink-3")}>{state.label}</span>
              </div>
            );
          })}
        </Group>
      )}
      <section><ModelConfiguration manager={manager} config={config} open={purpose} onOpen={onPurpose} /></section>
    </div>
  );
}
