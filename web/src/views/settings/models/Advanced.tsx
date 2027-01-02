// Settings › Models › Advanced: everything technical in one place, folded. A search over every launcher, hidden ones too,
// reusable shared endpoints, importing from a computer's aliases, when each computer last answered, and every use of a model.
import { useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { managedProvider } from "../../../lib/compatibility";
import { deleteProviderEndpoint, protocolLabel, type EndpointSpec, type ProtocolSummary } from "../../../lib/harness-descriptors";
import { syncStateText, type LauncherSync } from "../../../lib/launcher-list";
import { providerTitle } from "../../../lib/provider-names";
import { hostOf, names } from "../../../lib/providers";
import { useStore } from "../../../lib/store";
import { Button, cx, IconButton, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ModelConfiguration, type LoadedConfiguration } from "../ModelConfiguration";
import { Group, RowConfirm } from "../SettingsParts";
import { LauncherRow, type LauncherActions } from "./LauncherDetails";
import type { LauncherView } from "./launchers";

/** The ones Persona keeps, then the computers' own, then the hidden ones. */
const place = (l: LauncherView) => (l.hidden ? 2 : managedProvider(l.source) ? 0 : 1);

export function Advanced({
  launchers,
  endpoints = [],
  protocols = [],
  sync,
  reloading,
  shown,
  manager,
  config,
  purpose,
  onPurpose,
  onReload,
  onImport,
  onAddEndpoint,
  onEditEndpoint,
  ...actions
}: {
  launchers: LauncherView[];
  endpoints?: readonly EndpointSpec[];
  protocols?: readonly ProtocolSummary[];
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
  onAddEndpoint?: () => void;
  onEditEndpoint?: (ep: EndpointSpec) => void;
} & LauncherActions) {
  const machines = useStore((s) => s.machines);
  const [query, setQuery] = useState(""), [open, setOpen] = useState(shown);
  const [confirmDeleteEp, setConfirmDeleteEp] = useState("");
  const name = (id: string) => sync.find((s) => s.machine === id)?.name || machines.find((m) => m.id === id)?.name || id;
  const q = query.trim().toLowerCase();
  const rows = launchers.filter((l) => !q || [l.name, l.display_name, providerTitle(l), l.model, l.small_model, l.base_url,
    ...(l.machines ?? []).map(name)].some((v) => v?.toLowerCase().includes(q))).sort((a, b) => place(a) - place(b));

  const removeEndpoint = async (ep: EndpointSpec) => {
    try {
      await deleteProviderEndpoint(ep.id);
      setConfirmDeleteEp("");
      toast(t("settings-providerwizard.endpoint_deleted", { name: ep.display_name || hostOf(ep.base_url) || ep.id }), "ok");
      actions.onChanged();
    } catch (e) {
      toast(errorText(e), "error");
    }
  };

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
          ? <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">{rows.map((l) => <LauncherRow key={l.name} launcher={l} open={open === l.name} onToggle={() => setOpen(open === l.name ? undefined : l.name)} protocols={protocols} {...actions} />)}</div>
          : q && <p className="py-6 text-center text-label text-ink-3">{t("settings.no_matching_providers", { query })}</p>}
      </section>

      {(endpoints.length > 0 || onAddEndpoint) && (
        <section>
          <div className="mb-2 flex items-center justify-between gap-2 px-1">
            <h3 className="text-label font-medium text-ink-3">{t("settings-models.shared_endpoints")}</h3>
            {onAddEndpoint && (
              <Button size="sm" tone="quiet" icon="plus" onClick={onAddEndpoint}>{t("settings-models.add_endpoint")}</Button>
            )}
          </div>
          {endpoints.length > 0 ? (
            <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
              {endpoints.map((ep) => {
                const title = ep.display_name || hostOf(ep.base_url) || ep.id;
                const inUse = (ep.bindings?.length ?? 0) > 0;
                const detail = [
                  hostOf(ep.base_url),
                  ep.protocol ? protocolLabel(ep.protocol, protocols) : "",
                  ep.models?.length ? t("lib-providers.model_count", { count: ep.models.length }) : "",
                ].filter(Boolean).join(" · ");
                const usage = inUse
                  ? t("settings-providerwizard.endpoint_used_by", { names: names(ep.bindings!) })
                  : t("settings-providerwizard.endpoint_unused");
                return (
                  <div key={ep.id} data-endpoint={ep.id} className="flex flex-col gap-2 px-3 py-2.5 text-label sm:flex-row sm:items-center sm:gap-3">
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-meta text-ink">{title}</span>
                      {detail && <span className="mt-0.5 block break-words text-label text-ink-3">{detail}</span>}
                      <span className="mt-0.5 block break-words text-label text-ink-3">{usage}</span>
                    </span>
                    <div className="flex shrink-0 flex-wrap items-center gap-1">
                      {actions.onBindEndpoint && (
                        <Button size="sm" tone="secondary" onClick={() => actions.onBindEndpoint!(ep.id)}>{t("settings-models.bind_cli")}</Button>
                      )}
                      {onEditEndpoint && (
                        <Button size="sm" tone="quiet" onClick={() => onEditEndpoint(ep)}>{t("settings.edit")}</Button>
                      )}
                      {!inUse ? (
                        <RowConfirm
                          open={confirmDeleteEp === ep.id}
                          confirm={t("settings-models.confirm_delete_endpoint")}
                          onCancel={() => setConfirmDeleteEp("")}
                          onConfirm={() => void removeEndpoint(ep)}
                          trigger={
                            <Button size="sm" tone="quiet" className="text-red enabled:hover:text-red" onClick={() => setConfirmDeleteEp(ep.id)}>
                              {t("settings-models.delete_endpoint")}
                            </Button>
                          }
                        />
                      ) : (
                        <Button size="sm" tone="quiet" disabled title={t("settings-models.endpoint_in_use_delete")}>
                          {t("settings-models.delete_endpoint")}
                        </Button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <p className="rounded-card bg-surface px-4 py-3 text-label text-ink-3 shadow-card">{t("settings-models.endpoint_empty")}</p>
          )}
        </section>
      )}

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
