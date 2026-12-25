import type { ReactNode } from "react";
import { t } from "../../i18n";
import type { PanelRow, PanelSection, PanelState } from "../../lib/model-panel";
import type { LauncherQuotaAnswer } from "../../lib/quota";
import { cx, Spinner } from "../atoms";
import { Chevron } from "../icons/IconTurn";
import { LauncherDetails, LauncherWarning } from "./LauncherHealth";
import { LauncherRow } from "./LauncherRow";
import type { ListAction, ModelListView } from "./use-model-list";

interface ModelListProps {
  view: ModelListView;
  columns: boolean;
  state: PanelState;
  quotas?: Readonly<Record<string, LauncherQuotaAnswer>>;
  frozen: boolean;
  renderRow: (row: PanelRow) => ReactNode;
  onAction: (action: ListAction) => void;
  onHelp?: (provider: string) => void;
  onReload?: (provider: string) => void;
  onRecheck?: (provider: string) => Promise<void>;
}

export function ModelList({ view, columns, state, quotas, frozen, renderRow, onAction, onHelp, onReload, onRecheck }: ModelListProps) {
  const onFold = (key: string) => onAction({ kind: "toggle-family", key });
  switch (view.kind) {
    case "search":
      if (!view.rows.length && !view.launchers.length && !view.loading) return <NoMatch columns={columns} />;
      return (
        <>
          {view.launchers.map((provider) => (
            <LauncherRow
              key={provider.id}
              provider={provider}
              state={state}
              quota={quotas?.[provider.id]}
              expanded={false}
              frozen={frozen}
              onToggle={() => onAction({ kind: "show-launcher", id: provider.id })}
              onReload={onReload}
              onHelp={onHelp}
            />
          ))}
          {view.rows.map(renderRow)}
          {view.loading && <LoadingModels />}
        </>
      );
    case "saved":
      return <SavedModels rows={view.rows} renderRow={renderRow} />;
    case "launcher": {
      const section = view.section;
      if (!section) return null;
      return (
        <div role="group" aria-label={section.provider.name} data-panel-section="provider">
          <LauncherDetails provider={section.provider} frozen={frozen} onHelp={onHelp} onReload={onReload} onRecheck={onRecheck} />
          {section.loading && <LoadingModels />}
          <ModelFamilies section={section} renderRow={renderRow} frozen={frozen} onFold={onFold} />
        </div>
      );
    }
    case "groups":
      if (!view.sections.length) return <NoMatch columns={false} />;
      return (
        <>
          <SavedModels rows={view.quick} renderRow={renderRow} compact />
          {view.sections.map((section) => {
            const { provider } = section;
            const expanded = view.expanded.has(provider.id);
            return (
              <div key={section.key} role="group" aria-label={provider.name} data-panel-section="provider">
                <LauncherRow
                  provider={provider}
                  state={state}
                  quota={quotas?.[provider.id]}
                  expanded={expanded}
                  frozen={frozen}
                  onToggle={() => onAction({ kind: "toggle-launcher", id: provider.id })}
                  onReload={onReload}
                  warning={provider.launchWarning && <LauncherWarning provider={provider} onRecheck={onRecheck} />}
                  onHelp={onHelp}
                />
                {expanded && (
                  <div className="ml-2 border-l border-line pl-1">
                    {section.loading && <LoadingModels nested />}
                    <ModelFamilies section={section} renderRow={renderRow} frozen={frozen} onFold={onFold} />
                  </div>
                )}
              </div>
            );
          })}
        </>
      );
  }
}

function SavedModels({ rows, renderRow, compact }: {
  rows: PanelRow[];
  renderRow: ModelListProps["renderRow"];
  compact?: boolean;
}) {
  if (!rows.length) return null;
  return (
    <div role="group" aria-label={t("ui-modelpanel.quick_picks")} data-panel-quick className={cx("relative", compact && "mb-1 border-b border-line pb-1")}>
      {rows.map(renderRow)}
    </div>
  );
}

function LoadingModels({ nested }: { nested?: boolean }) {
  return (
    <div role="status" className={cx("flex items-center gap-2 px-3 py-2 text-ink-3", nested ? "text-[12px]" : "text-label")}>
      <Spinner size={12} />
      {t("ui-modelpanel.loading")}
    </div>
  );
}

function NoMatch({ columns }: { columns: boolean }) {
  return (
    <div className={cx("w-0 min-w-full px-3 py-6 text-center text-ink-3", columns ? "text-meta" : "text-[13px]")}>
      {t("ui-modelpanel.no_match")}
    </div>
  );
}

interface ModelFamiliesProps {
  section: PanelSection;
  renderRow: ModelListProps["renderRow"];
  frozen: boolean;
  onFold: (key: string) => void;
}

// a provider's rows by family (lib/model-families.ts): a family's header and its fold, then its rows
function ModelFamilies({ section, renderRow, frozen, onFold }: ModelFamiliesProps) {
  return section.blocks
    ? section.blocks.map((b) =>
        b.family ? (
          <div key={b.key} role="group" aria-label={b.family.label} data-panel-family={b.family.key}>
            <div className="flex min-w-0 items-center gap-2 px-3 pt-1.5 pb-0.5">
              <span aria-hidden className="min-w-0 truncate text-submeta leading-[1.4] text-ink-3">
                {b.family.label}
              </span>
              {b.older > 0 && (
                <button
                  type="button"
                  aria-expanded={Boolean(b.open)}
                  aria-label={
                    b.open
                      ? t("ui-modelpanel.hide_older_of", {
                          family: b.family.label,
                        })
                      : t("ui-modelpanel.older_of", {
                          family: b.family.label,
                          count: b.older,
                        })
                  }
                  data-panel-fold={b.key}
                  disabled={frozen}
                  onClick={() => onFold(b.key)}
                  className="ml-auto flex shrink-0 items-center gap-0.5 rounded-control px-1.5 py-0.5 text-submeta leading-[1.4] whitespace-nowrap text-ink-3 transition-colors duration-150 enabled:hover:bg-hover-2 enabled:hover:text-ink focus-ring-inset disabled:cursor-not-allowed"
                >
                  {b.open
                    ? t("ui-modelpanel.hide_older")
                    : t("ui-modelpanel.older", {
                        count: b.older,
                      })}
                  <Chevron open={b.open} from="down" size={11} />
                </button>
              )}
            </div>
            {b.rows.map(renderRow)}
          </div>
        ) : (
          <div key={b.key}>{b.rows.map(renderRow)}</div>
        ),
      )
    : section.rows.map(renderRow);
}
