import { useMemo, useState } from "react";
import { t } from "../../../i18n";
import { parentOf, within } from "../../../lib/file-ops";
import { joinPath } from "../../../lib/files";
import { shortPath } from "../../../lib/format";
import { Button, Dialog, IconButton, Loading } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { FileGlyph } from "./parts";
import { useFileTargetFolders } from "./use-file-target-folders";
import type { MoveIntent } from "./use-file-move";

/** "Move to...": a folder picker on the machine, from the folder the first one is in; up, into a folder, then move here. */
export function FileTargetPicker({
  intent,
  initialDir,
  current,
  busy,
  failure,
  onClose,
  onMove,
}: {
  intent: MoveIntent;
  initialDir: string;
  current: () => boolean;
  busy: boolean;
  failure: string;
  onClose: () => void;
  onMove: (dir: string) => void;
}) {
  const { targets, owner: { workspaceOwner } } = intent;
  const [at, setAt] = useState(initialDir);
  const listing = useFileTargetFolders(workspaceOwner, at, current);
  const sources = useMemo(() => new Set(targets.map((x) => parentOf(x.path))), [targets]);
  // not where they all are already, nor into one of the folders moved
  // a copy may go beside them (it is then a duplicate); never into a folder copied
  const blocked = targets.some((x) => x.dir && within(x.path, at)) || (!intent.copy && sources.size === 1 && sources.has(at));
  const title = intent.copy
    ? targets.length === 1 ? t("files-ops.copy_one_title", { name: targets[0].name }) : t("files-ops.copy_title", { count: targets.length })
    : targets.length === 1 ? t("files-ops.move_one_title", { name: targets[0].name }) : t("files-ops.move_title", { count: targets.length });
  return (
    <Dialog
      open
      onClose={() => !busy && onClose()}
      title={title}
      width={420}
      footer={
        <>
          <Button tone="quiet" onClick={onClose} disabled={busy}>
            {t("files-ops.cancel")}
          </Button>
          <Button tone="primary" onClick={() => onMove(at)} busy={busy} disabled={blocked || listing?.kind !== "ready"}>
            {intent.copy ? t("files-ops.copy_here") : t("files-ops.move_here")}
          </Button>
        </>
      }
    >
      <div className="flex items-center gap-1 pb-2">
        <IconButton icon="chevronLeft" label={t("files-ops.up")} onClick={() => setAt(parentOf(at))} disabled={at === "/"} iconSize={16} />
        <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-ink" title={at} aria-live="polite">
          {shortPath(at) || "/"}
        </span>
      </div>
      <div aria-label={t("files-ops.folders")} role="group" className="h-56 overflow-y-auto rounded-[10px] border border-line focus-ring-inset">
        {!listing ? (
          <div className="flex h-full items-center justify-center">
            <Loading label={t("files-ops.reading")} />
          </div>
        ) : listing.kind === "error" ? (
          <p className="p-3 text-[12.5px] text-red">{listing.error}</p>
        ) : listing.dirs.length === 0 ? (
          <p className="p-3 text-[12.5px] text-ink-3">{t("files-ops.no_folders")}</p>
        ) : (
          listing.dirs.map((name) => {
            const path = joinPath(at, name);
            const self = targets.some((x) => x.dir && within(x.path, path));
            return (
              <button
                key={name}
                type="button"
                disabled={self}
                onClick={() => setAt(path)}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[13px] text-ink transition-colors hover:bg-hover disabled:opacity-40"
              >
                <FileGlyph name={name} dir />
                <span className="min-w-0 flex-1 truncate">{name}</span>
                <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
              </button>
            );
          })
        )}
      </div>
      {failure && (
        <p role="alert" className="pt-2 text-[12px] text-red">
          {failure}
        </p>
      )}
    </Dialog>
  );
}
