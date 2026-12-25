import { useCallback, useRef } from "react";
import { t } from "../../../i18n";
import { parentOf } from "../../../lib/file-ops";
import { baseName } from "../../../lib/format";
import { contextMenuProps } from "../../../ui/context-menu";
import type { MenuAt, MenuItem } from "../../../ui/menu-model";
import { copyText, IconButton } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { FileNameConflict } from "./FileNameConflict";
import { FileOpsNotice, useFileOpsNotice } from "./FileOpsNotice";
import { FileOpsTray } from "./FileOpsTray";
import { FileTargetPicker } from "./FileTargetPicker";
import { FileTrashDialog } from "./FileTrashDialog";
import { useFileTrash } from "./use-file-trash";
import { useFileMove } from "./use-file-move";
import { useFileOpsScope, type OpTarget } from "./use-file-ops-scope";
import { useFileRemoteOperations } from "./use-file-remote-operations";
import { downloadFiles, fileRowItems, renameCommit } from "./file-row-actions";
import { useFileUploads } from "./use-file-uploads";

export type { OpTarget } from "./use-file-ops-scope";

export interface FileOps {
  /** Identity of this panel's current mutation context, for menus and selections. */
  scope: object;
  /** Sends files into `dir` (dropped or chosen). */
  upload: (files: File[], dir: string) => void;
  /** Opens the file chooser for `dir`. */
  choose: (dir: string) => void;
  /** The row's menu: open, download, rename, move, copy path, move to the trash. */
  rowItems: (target: OpTarget, open: () => void) => MenuItem[];
  move: (targets: OpTarget[]) => void;
  /** Copy to… (#5830). */
  copy: (targets: OpTarget[]) => void;
  /** Copies beside themselves as "name 2.ext" (#5830). */
  duplicate: (targets: OpTarget[]) => void;
  /** Zips them beside the first one (#5830). */
  compress: (targets: OpTarget[]) => void;
  trash: (targets: OpTarget[]) => void;
  download: (targets: OpTarget[]) => void;
  /** The tray, the dialogs and the hidden chooser: rendered once by the panel. */
  ui: React.ReactNode;
}

/** What a row of either view does with the actions: a checkbox while selecting, a menu on right click and on its ⋯. */
export interface RowOps {
  selecting: boolean;
  isSelected: (path: string) => boolean;
  toggle: (x: OpTarget) => void;
  menu: (x: OpTarget, at: MenuAt, open: () => void) => void;
}

/** Whether a drag carries files from the computer (not a row of the panel, lib/entry-drag.ts). */
export const dragHasFiles = (e: React.DragEvent) => Array.from(e.dataTransfer.types).includes("Files");

export function useFileOps({
  mid, cwd, path = cwd, workspace = cwd, onChanged,
}: { mid: string; cwd: string; path?: string; workspace?: string; onChanged: (dirs: string[]) => void }): FileOps {

  const scope = useFileOpsScope(mid, cwd, path, workspace);
  const changed = useRef(onChanged);
  changed.current = onChanged;
  const refresh = useCallback((dirs: string[]) => changed.current(dirs), []);

  const { workspaceOwner, mutationOwner, currentWorkspace, currentOwner } = scope;
  const notice = useFileOpsNotice(workspaceOwner, currentWorkspace);
  const uploads = useFileUploads(mid, cwd, workspaceOwner.credential.owner, refresh);
  const remote = useFileRemoteOperations(scope, refresh, notice.say);
  const move = useFileMove(mutationOwner, currentOwner, remote.copyTo, refresh, notice.say);
  const trash = useFileTrash(mutationOwner, currentOwner, currentWorkspace, refresh, notice.say);
  const download = useCallback((targets: OpTarget[]) => downloadFiles(mid, cwd, targets), [mid, cwd]);

  const actions = {
    upload: uploads.upload,
    choose: uploads.choose,
    move: move.open,
    copy: (targets: OpTarget[]) => move.open(targets, true),
    duplicate: remote.duplicate,
    compress: remote.compress,
    trash: trash.open,
    download,
  };

  return {
    scope: mutationOwner,
    ...actions,
    rowItems: (target, open) => fileRowItems(target, open, actions, renameCommit(target, mutationOwner, currentOwner, refresh)),
    ui: (
      <>
        <input
          ref={uploads.input}
          type="file"
          multiple
          hidden
          data-file-ops-input
          aria-hidden
          tabIndex={-1}
          onChange={uploads.onChoose}
        />
        <FileOpsTray
          uploads={uploads.uploads}
          operations={remote.operations}
          onCancel={uploads.cancel}
          onCancelRemote={remote.cancel}
          onRetry={uploads.retry}
        />
        <FileOpsNotice notice={notice.notice} onDone={notice.dismiss} />
        <FileNameConflict ask={uploads.ask ?? remote.ask ?? move.ask} />
        {move.picker && <FileTargetPicker {...move.picker} />}
        {trash.dialog && <FileTrashDialog {...trash.dialog} />}
      </>
    ),
  };
}

/** The bar a selection brings: how many, and what can be done to them all. */
export function SelectionBar({ ops, selected, onClear }: { ops: FileOps; selected: OpTarget[]; onClear: () => void }) {
  return (
    <div role="toolbar" aria-label={t("files-ops.selection")} className="flex h-10 shrink-0 items-center gap-1 border-b border-line bg-inset px-2">
      <IconButton icon="x" label={t("files-ops.clear_selection")} onClick={onClear} iconSize={14} />
      <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-ink" aria-live="polite">
        {t("files-ops.selected", { count: selected.length })}
      </span>
      <IconButton icon="download" label={t("files-ops.download")} onClick={() => ops.download(selected)} disabled={!selected.length} iconSize={14} />
      <IconButton icon="copy" label={t("files-ops.copy_to")} onClick={() => ops.copy(selected)} disabled={!selected.length} iconSize={14} />
      <IconButton icon="arrowRight" label={t("files-ops.move")} onClick={() => ops.move(selected)} disabled={!selected.length} iconSize={14} />
      <IconButton icon="archive" label={t("files-ops.compress")} onClick={() => ops.compress(selected)} disabled={!selected.length} iconSize={14} />
      <IconButton icon="trash" label={t("files-ops.trash")} onClick={() => ops.trash(selected)} disabled={!selected.length} iconSize={14} />
    </div>
  );
}

/** What covers a folder while files are dragged over it: where they will go. */
export function DropHint({ dir }: { dir: string }) {
  return (
    <div aria-hidden className="pointer-events-none absolute inset-1 z-10 flex items-center justify-center rounded-[12px] border-2 border-dashed border-accent bg-accent-tint/50">
      <span className="flex items-center gap-1.5 rounded-full bg-surface px-3 py-1.5 text-[12.5px] font-medium text-ink shadow-btn">
        <Icon name="upload" size={14} />
        {t("files-ops.drop_here", { dir: baseName(dir) || dir })}
      </span>
    </div>
  );
}

/** A row's own handlers: its menu on right click and the menu key, the folder files dropped on it go to, its selection
 *  state for a screen reader. */
export function rowFrameProps(ops: RowOps | undefined, x: OpTarget, open: () => void) {
  if (!ops) return {};
  return {
    ...contextMenuProps((at) => ops.menu(x, at, open)),
    "data-drop-dir": x.dir ? x.path : parentOf(x.path),
    "aria-selected": ops.selecting ? ops.isSelected(x.path) : undefined,
  };
}

/** A click on a row while selecting (or with ⌘ / Ctrl) picks it instead of opening it. */
export function rowClick(ops: RowOps | undefined, x: OpTarget, open: () => void) {
  return (e: React.MouseEvent) => {
    if (ops && (ops.selecting || e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      ops.toggle(x);
    } else open();
  };
}

/** The checkbox at a row's start while selecting. */
export function RowCheck({ ops, x }: { ops: RowOps | undefined; x: OpTarget }) {
  if (!ops?.selecting) return null;
  return (
    <input
      type="checkbox"
      checked={ops.isSelected(x.path)}
      onChange={() => ops.toggle(x)}
      aria-label={t("files-ops.select_row", { name: x.name })}
      className="ml-3 size-3.5 shrink-0 accent-[var(--accent)]"
    />
  );
}

/** A row's end: Copy path and the ⋯ with the same menu as a right click, shown on hover (or focus). A touch screen, with
 *  no hover and on iOS no right click, always shows the ⋯, its only way to the row's menu (which has Copy path, so not
 *  that button as well). */
export function RowEnd({ ops, x, open }: { ops: RowOps | undefined; x: OpTarget; open: () => void }) {
  return (
    <span className="flex items-center pr-2 opacity-0 transition-opacity group-hover/row:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100">
      <IconButton icon="copy" label={t("files-ops.copy_path")} onClick={() => copyText(x.path)} size={26} iconSize={13} className="[@media(hover:none)]:hidden" />
      {ops && <IconButton icon="more" label={t("files-ops.row_more", { name: x.name })} onClick={(e) => ops.menu(x, { anchor: e.currentTarget }, open)} size={26} iconSize={13} />}
    </span>
  );
}
