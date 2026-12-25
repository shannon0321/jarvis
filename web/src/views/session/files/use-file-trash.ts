import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { opErrorText, parentOf, restoreEntries, trashEntries } from "../../../lib/file-ops";
import type { ToastAction } from "../../../ui/atoms";
import type { NotifyFileOps } from "./FileOpsNotice";
import type { MutationOwner, OpTarget, WorkspaceOwner } from "./use-file-ops-scope";

interface TrashConfirmation {
  owner: MutationOwner;
  targets: OpTarget[];
  busy: boolean;
}

function undoTrash(
  owner: WorkspaceOwner,
  ids: string[],
  dirs: string[],
  isCurrent: (owner: WorkspaceOwner) => boolean,
  onChanged: (dirs: string[]) => void,
  say: NotifyFileOps,
): ToastAction {
  let started = false;
  return {
    label: t("files-ops.undo"),
    run: async () => {
      if (started || !isCurrent(owner)) return;
      started = true;
      try {
        await restoreEntries(owner.mid, ids, { ...owner.credential, isAuthContextCurrent: () => isCurrent(owner) });
        if (!isCurrent(owner)) return;
        onChanged(dirs);
        say(owner, t("files-ops.restored", { count: ids.length }), "ok");
      } catch (error) {
        say(owner, t("files-ops.restore_failed", { error: opErrorText(error) }), "error");
      }
    },
  };
}

export function useFileTrash(
  owner: MutationOwner,
  isCurrent: (owner: MutationOwner) => boolean,
  currentWorkspace: (owner: WorkspaceOwner) => boolean,
  onChanged: (dirs: string[]) => void,
  say: NotifyFileOps,
) {
  const [confirmation, setConfirmation] = useState<TrashConfirmation | null>(null);
  const live = useRef<TrashConfirmation | null>(null);
  const publish = useCallback((next: TrashConfirmation | null) => {
    live.current = next;
    setConfirmation(next);
  }, []);

  useEffect(() => {
    if (live.current && live.current.owner !== owner) publish(null);
  }, [owner, publish]);

  const open = useCallback((targets: OpTarget[]) => {
    if (!targets.length || !isCurrent(owner)) return;
    publish({ owner, targets: targets.map((target) => ({ ...target })), busy: false });
  }, [isCurrent, owner, publish]);

  const isActive = (candidate: TrashConfirmation) => live.current === candidate && isCurrent(candidate.owner);
  const trash = async (candidate: TrashConfirmation) => {
    if (candidate.busy || !isActive(candidate)) return;
    const pending = { ...candidate, busy: true };
    publish(pending);
    const { targets, owner: { workspaceOwner } } = pending;
    const { mid, cwd, credential } = workspaceOwner;
    try {
      const done = await trashEntries(mid, targets.map((target) => target.path), cwd, {
        ...credential,
        isAuthContextCurrent: () => isActive(pending),
      });
      if (!isActive(pending)) return;
      publish(null);
      const dirs = [...new Set(targets.map((target) => parentOf(target.path)))];
      onChanged(dirs);
      const ids = done.map((entry) => entry.trash_id).filter(Boolean);
      const message = targets.length === 1
        ? t("files-ops.trashed_named", { name: targets[0].name })
        : t("files-ops.trashed", { count: targets.length });
      say(workspaceOwner, message, "ok", ids.length ? undoTrash(workspaceOwner, ids, dirs, currentWorkspace, onChanged, say) : undefined);
    } catch (error) {
      if (!isActive(pending)) return;
      say(workspaceOwner, t("files-ops.trash_failed", { error: opErrorText(error) }), "error");
      publish(candidate);
    }
  };

  const dialog = confirmation?.owner === owner && isCurrent(owner) ? {
    targets: confirmation.targets,
    busy: confirmation.busy,
    onClose: () => {
      if (!confirmation.busy && isActive(confirmation)) publish(null);
    },
    onTrash: () => void trash(confirmation),
  } : null;

  return { open, dialog };
}
