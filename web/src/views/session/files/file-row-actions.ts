import { t } from "../../../i18n";
import { fileDownloadURL, isAbort } from "../../../lib/api";
import { nameProblem, opErrorText, parentOf, renameEntry, zipEntries } from "../../../lib/file-ops";
import { copyText, toast } from "../../../ui/atoms";
import type { MenuItem } from "../../../ui/menu-model";
import type { FileOps } from "./FileOps";
import type { MutationOwner, OpTarget } from "./use-file-ops-scope";

function saveFile(mid: string, cwd: string, path: string, name: string) {
  const link = document.createElement("a");
  link.href = fileDownloadURL(mid, path, cwd);
  link.download = name;
  link.rel = "noopener";
  document.body.append(link);
  link.click();
  link.remove();
}

export function downloadFiles(mid: string, cwd: string, targets: OpTarget[]) {
  if (!targets.length) return;
  if (targets.length === 1 && !targets[0].dir) {
    saveFile(mid, cwd, targets[0].path, targets[0].name);
    return;
  }
  const name = targets.length === 1 ? `${targets[0].name}.zip` : t("files-ops.archive_name");
  toast(t("files-ops.zipping", { count: targets.length }));
  zipEntries(mid, targets.map((target) => target.path), cwd, name)
    .then((archive) => saveFile(mid, cwd, archive.path, name))
    .catch((error) => {
      if (!isAbort(error)) toast(t("files-ops.zip_failed", { error: opErrorText(error) }), "error");
    });
}

export function renameCommit(
  target: OpTarget,
  owner: MutationOwner,
  isCurrent: (owner: MutationOwner) => boolean,
  onChanged: (dirs: string[]) => void,
) {
  let renaming = false;
  return async (name: string) => {
    if (!isCurrent(owner) || renaming) throw new DOMException("aborted", "AbortError");
    const problem = nameProblem(name);
    if (problem) throw new Error(problem);
    renaming = true;
    const { mid, cwd, credential } = owner.workspaceOwner;
    try {
      await renameEntry(mid, target.path, cwd, name.trim(), { ...credential, isAuthContextCurrent: () => isCurrent(owner) });
      if (!isCurrent(owner)) throw new DOMException("aborted", "AbortError");
      onChanged([parentOf(target.path)]);
    } catch (error) {
      if (!isCurrent(owner)) throw new DOMException("aborted", "AbortError");
      throw new Error(opErrorText(error));
    } finally {
      renaming = false;
    }
  };
}

type MenuCommands = Pick<FileOps, "choose" | "download" | "move" | "copy" | "duplicate" | "compress" | "trash">;

export function fileRowItems(target: OpTarget, open: () => void, commands: MenuCommands, rename: (name: string) => Promise<void>): MenuItem[] {
  return [
    { key: "open", label: target.dir ? t("files-ops.open_folder") : t("files-ops.open"), icon: target.dir ? "folder" : "file", onSelect: open },
    { key: "download", label: target.dir ? t("files-ops.download_zip") : t("files-ops.download"), icon: "download", onSelect: () => commands.download([target]) },
    ...(target.dir ? [{ key: "upload", label: t("files-ops.upload_here"), icon: "upload" as const, onSelect: () => commands.choose(target.path) }] : []),
    { key: "rename", label: t("files-ops.rename"), icon: "pencil", divider: true, onSelect: () => {}, rename: { value: target.name, commit: rename } },
    { key: "move", label: t("files-ops.move"), icon: "arrowRight", onSelect: () => commands.move([target]) },
    { key: "copy_to", label: t("files-ops.copy_to"), icon: "copy", onSelect: () => commands.copy([target]) },
    { key: "duplicate", label: t("files-ops.duplicate"), icon: "copy", onSelect: () => commands.duplicate([target]) },
    { key: "compress", label: t("files-ops.compress"), icon: "archive", onSelect: () => commands.compress([target]) },
    { key: "copy", label: t("files-ops.copy_path"), icon: "copy", onSelect: () => copyText(target.path) },
    { key: "trash", label: t("files-ops.trash"), icon: "trash", danger: true, divider: true, onSelect: () => commands.trash([target]) },
  ];
}
