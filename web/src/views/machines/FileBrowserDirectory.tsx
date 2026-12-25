import { useMemo } from "react";
import { t } from "../../i18n";
import type { MachineFileEntry } from "../../lib/machine-files-api";
import { cx, IconButton, Loading } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { entryKindLabel, formatMtime, formatSize, sensitiveReasonLabel } from "./file-browser-labels";
import { isNavigableDir } from "./file-browser-model";
import type { useMachineFileDirectory } from "./use-machine-file-directory";

export function FileBrowserDirectory({
  directory: { dir, filter, setFilter, loading: loadingDir, error: dirError },
  selectedPath, openEntry, onRename, onDelete,
}: {
  directory: Pick<ReturnType<typeof useMachineFileDirectory>, "dir" | "filter" | "setFilter" | "loading" | "error">;
  selectedPath?: string;
  openEntry: (entry: MachineFileEntry) => void;
  onRename: (entry: MachineFileEntry) => void;
  onDelete: (entry: MachineFileEntry) => void;
}) {
  const visibleEntries = useMemo(() => {
    const list = dir?.entries ?? [];
    const query = filter.trim().toLowerCase();
    return query ? list.filter((entry) => entry.name.toLowerCase().includes(query)) : list;
  }, [dir, filter]);

  return (
    <div className="flex flex-col overflow-hidden rounded-card bg-surface shadow-card">
      <div className="flex items-center gap-2 border-b border-line px-3 py-2">
        <Icon name="search" size={13} className="shrink-0 text-ink-3" />
        <input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder={t("machines-files.filter_placeholder")}
          aria-label={t("machines-files.filter_label")}
          className="min-w-0 flex-1 bg-transparent text-xs text-ink outline-none placeholder:text-ink-3"
        />
        {dir && (
          <span className="shrink-0 text-xs text-ink-3 tabular-nums">
            {t("machines-files.entries_count", { count: visibleEntries.length })}
          </span>
        )}
      </div>

      {dir?.truncated && (
        <p className="border-b border-line bg-orange-tint px-3 py-1.5 text-xs text-ink">
          {t("machines-files.entries_truncated", { shown: dir.entries.length, total: dir.total })}
        </p>
      )}

      {dirError && (
        <p role="alert" className="m-3 rounded-control bg-red-tint px-3 py-2 text-xs text-red" data-testid="dir-error">
          {dirError}
        </p>
      )}

      {loadingDir && !dir ? (
        <div className="flex h-48 items-center justify-center">
          <Loading />
        </div>
      ) : visibleEntries.length === 0 ? (
        <p className="px-4 py-8 text-center text-xs text-ink-3">
          {filter.trim() ? t("machines-files.no_filter_matches", { query: filter.trim() }) : t("machines-files.empty_dir")}
        </p>
      ) : (
        <div className="divide-y divide-line overflow-y-auto" style={{ maxHeight: "34rem" }} role="table" aria-label={t("machines-files.title")}>
          <div className="hidden grid-cols-[minmax(0,1fr)_auto_auto_auto] gap-2 border-b border-line bg-field/60 px-3 py-1.5 text-xs font-medium text-ink-3 sm:grid" role="row">
            <span role="columnheader">{t("machines-files.col_name")}</span>
            <span role="columnheader">{t("machines-files.col_size")}</span>
            <span role="columnheader">{t("machines-files.col_mode")}</span>
            <span role="columnheader">{t("machines-files.col_mtime")}</span>
          </div>
          {visibleEntries.map((entry) => {
            const selected = selectedPath === entry.path;
            const dirLike = isNavigableDir(entry);
            return (
              <div
                key={entry.path}
                className={cx(
                  "flex items-center gap-1 pr-2 transition-colors hover:bg-hover",
                  selected && "bg-accent-tint/60",
                )}
              >
                <button
                  type="button"
                  onClick={() => openEntry(entry)}
                  className="flex min-w-0 flex-1 items-center gap-2 px-3 py-2 text-left text-xs"
                  data-testid={`file-entry-${entry.name}`}
                >
                  <Icon
                    name={entry.symlink ? "link" : dirLike ? "folder" : "file"}
                    size={14}
                    className={cx("shrink-0", dirLike ? "text-accent-ink" : "text-ink-3")}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate font-medium text-ink" title={`${entryKindLabel(entry)}: ${entry.name}`}>
                        {entry.name}
                      </span>
                      {entry.symlink && (
                        <span
                          className={cx(
                            "inline-flex items-center rounded px-1 py-0.5 font-mono text-xs",
                            entry.link_broken ? "bg-red-tint text-red" : "bg-field text-ink-3",
                          )}
                          title={entry.link_target ? t("machines-files.symlink_target", { target: entry.link_target }) : undefined}
                        >
                          {entry.link_broken ? t("machines-files.symlink_broken") : `→ ${entry.link_target ?? ""}`}
                        </span>
                      )}
                      {entry.sensitive && (
                        <span
                          className="inline-flex items-center gap-1 rounded bg-orange-tint px-1.5 py-0.5 text-xs font-medium text-orange"
                          title={sensitiveReasonLabel(entry.sensitive_reason)}
                        >
                          <Icon name="shield" size={11} />
                          {t("machines-files.badge_sensitive")}
                        </span>
                      )}
                      {entry.binary && (
                        <span className="inline-flex items-center rounded bg-field px-1.5 py-0.5 text-xs text-ink-3">
                          {t("machines-files.badge_binary")}
                        </span>
                      )}
                    </span>
                    <span className="mt-0.5 flex flex-wrap items-center gap-2 font-mono text-xs text-ink-3">
                      <span>{dirLike ? "—" : formatSize(entry.size)}</span>
                      <span>{entry.mode}</span>
                      {entry.mtime && <span>{formatMtime(entry.mtime)}</span>}
                    </span>
                  </span>
                </button>
                <IconButton
                  icon="pencil"
                  label={`${t("machines-files.rename_move")}: ${entry.name}`}
                  onClick={() => onRename(entry)}
                />
                <IconButton
                  icon="trash"
                  label={`${t("machines-files.delete")}: ${entry.name}`}
                  onClick={() => onDelete(entry)}
                />
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
