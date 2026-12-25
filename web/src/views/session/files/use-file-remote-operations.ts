import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { isAbort, onCredentialChange } from "../../../lib/api";
import {
  copyEntries, fileOperation, isNameTaken, opErrorText, parentOf, zipEntries,
  type Conflict, type FileCredential, type FileOperation,
} from "../../../lib/file-ops";
import { shortPath, uuid } from "../../../lib/format";
import { conflictName, type NameAsk } from "./file-name-conflict";
import type { NotifyFileOps } from "./FileOpsNotice";
import type { MutationOwner, OpTarget, useFileOpsScope } from "./use-file-ops-scope";

interface RemoteRequest {
  id: number;
  kind: "copy" | "zip";
  duplicate: boolean;
  name: string;
  targets: OpTarget[];
  dir: string;
  owner: MutationOwner;
}

export interface RemoteOperation extends RemoteRequest {
  attemptId: string;
  state: "running" | "conflict" | "done";
  conflictName?: string;
  shown: boolean;
  progress?: FileOperation;
}

interface Attempt {
  id: string;
  request: RemoteRequest;
  controller: AbortController;
  stopProgress: () => void;
  shown: boolean;
}

// Admitted writes can outlive the panel. Sign-out still has to abort their requests.
const remotePostCredentials = new Map<AbortController, string>();
onCredentialChange((nextOwner) => {
  for (const [controller, owner] of remotePostCredentials) {
    if (owner === nextOwner) continue;
    controller.abort();
    remotePostCredentials.delete(controller);
  }
});

function watchProgress(
  mid: string,
  operationId: string,
  credential: FileCredential,
  signal: AbortSignal,
  visible: () => boolean,
  onProgress: (status: FileOperation) => void,
) {
  let stopped = false;
  async function poll() {
    if (stopped || signal.aborted) return;
    if (visible()) {
      try {
        const status = await fileOperation(mid, operationId, credential, signal);
        if (!stopped && !signal.aborted && visible()) onProgress(status);
      } catch {
        // A missing or failed status read leaves progress unknown. The POST decides the outcome.
      }
    }
    if (!stopped && !signal.aborted) timer = setTimeout(() => void poll(), 250);
  }
  let timer = setTimeout(() => void poll(), 1000);
  return () => {
    stopped = true;
    clearTimeout(timer);
  };
}

async function writeRemote(request: RemoteRequest, id: string, signal: AbortSignal, auth: FileCredential, conflict?: Conflict) {
  const { mid, cwd } = request.owner.workspaceOwner;
  const paths = request.targets.map((target) => target.path);
  const options = { operationId: id, signal };
  if (request.kind === "zip") {
    const archive = await zipEntries(mid, paths, cwd, request.name, request.dir, auth, options);
    return t("files-ops.compressed", { name: archive.name });
  }

  await copyEntries(mid, paths, cwd, request.dir, conflict, auth, options);
  return t(request.duplicate ? "files-ops.duplicated" : "files-ops.copied", { count: paths.length, dir: shortPath(request.dir) });
}

/** Copy and zip writes belong to the workspace. The visible path controls their tray and progress reads. */
export function useFileRemoteOperations(
  { workspaceOwner, mutationOwner, currentWorkspace, currentOwner, visiblePath }: ReturnType<typeof useFileOpsScope>,
  onChanged: (dirs: string[]) => void,
  say: NotifyFileOps,
) {
  const [rows, setRows] = useState<RemoteOperation[]>([]);
  const attempts = useRef(new Map<number, Attempt>());
  const nextId = useRef(0);

  const remove = useCallback((id: number) => setRows((items) => items.filter((row) => row.id !== id)), []);
  const patch = useCallback((id: number, change: Partial<RemoteOperation>) => {
    setRows((items) => items.map((row) => row.id === id ? { ...row, ...change } : row));
  }, []);

  useEffect(() => {
    for (const [id, attempt] of attempts.current) {
      if (attempt.request.owner.workspaceOwner === workspaceOwner) continue;
      attempt.stopProgress();
      attempts.current.delete(id);
    }
    setRows((items) => items.filter((row) => row.owner.workspaceOwner === workspaceOwner));
  }, [workspaceOwner]);

  useEffect(() => () => {
    for (const attempt of attempts.current.values()) attempt.stopProgress();
    attempts.current.clear();
  }, []);

  const execute = useCallback(async (request: RemoteRequest, conflict?: Conflict, shown = false) => {
    const { id, owner } = request;
    const workspace = owner.workspaceOwner;
    const controller = new AbortController();
    const attemptId = uuid();
    const auth = { ...workspace.credential, isAuthContextCurrent: () => currentWorkspace(workspace) };
    const stopProgress = watchProgress(workspace.mid, attemptId, auth, controller.signal, () => visiblePath(owner), (progress) => {
      attempt.shown = true;
      patch(id, { shown: true, progress });
    });
    const attempt: Attempt = { id: attemptId, request, controller, stopProgress, shown };
    attempts.current.set(id, attempt);
    setRows((items) => {
      const row: RemoteOperation = { ...request, attemptId, shown, state: "running" };
      return items.some((entry) => entry.id === id) ? items.map((entry) => entry.id === id ? row : entry) : [...items, row];
    });
    remotePostCredentials.set(controller, workspace.credential.owner);

    const active = () => !controller.signal.aborted && attempts.current.get(id) === attempt;
    let message: string;
    try {
      message = await writeRemote(request, attemptId, controller.signal, auth, conflict);
    } catch (error) {
      if (!active() || !currentWorkspace(workspace)) return;
      if (request.kind === "copy" && isNameTaken(error) && !conflict) {
        patch(id, { state: "conflict", conflictName: conflictName(error, request.name) });
        return;
      }
      attempts.current.delete(id);
      remove(id);
      if (!isAbort(error)) {
        const detail = opErrorText(error);
        say(workspace, request.kind === "copy" ? detail : t("files-ops.zip_failed", { error: detail }), "error");
      }
      return;
    } finally {
      stopProgress();
      remotePostCredentials.delete(controller);
    }
    if (!active() || !currentWorkspace(workspace)) return;
    attempts.current.delete(id);
    if (attempt.shown) {
      patch(id, { state: "done" });
      setTimeout(() => remove(id), 1600);
    } else {
      remove(id);
    }
    onChanged([request.dir]);
    say(workspace, message, "ok");
  }, [currentWorkspace, onChanged, patch, remove, say, visiblePath]);

  const startCopy = useCallback((owner: MutationOwner, targets: OpTarget[], dir: string, duplicate: boolean) => {
    if (!currentOwner(owner) || !targets.length) return;
    void execute({
      id: ++nextId.current, kind: "copy", duplicate, owner, dir,
      name: targets.map((target) => target.name).join(", "),
      targets: targets.map((target) => ({ ...target })),
    }, duplicate ? "keep" : undefined);
  }, [currentOwner, execute]);

  const copyTo = useCallback((owner: MutationOwner, targets: OpTarget[], dir: string) =>
    startCopy(owner, targets, dir, false), [startCopy]);

  const duplicate = useCallback((targets: OpTarget[]) => {
    if (targets.length) startCopy(mutationOwner, targets, parentOf(targets[0].path), true);
  }, [mutationOwner, startCopy]);

  const compress = useCallback((targets: OpTarget[]) => {
    if (!currentOwner(mutationOwner) || !targets.length) return;
    const name = targets.length === 1 ? `${targets[0].name.replace(/\.[^./]+$/, "") || targets[0].name}.zip` : t("files-ops.archive_name");
    void execute({
      id: ++nextId.current, kind: "zip", duplicate: false, name,
      owner: mutationOwner, dir: parentOf(targets[0].path),
      targets: targets.map((target) => ({ ...target })),
    });
  }, [currentOwner, execute, mutationOwner]);

  const cancel = (op: RemoteOperation) => {
    const attempt = attempts.current.get(op.id);
    if (attempt?.id !== op.attemptId || !visiblePath(op.owner)) return;
    attempt.stopProgress();
    attempt.controller.abort();
    attempts.current.delete(op.id);
    remove(op.id);
  };

  const operations = rows.filter((row) => row.owner.workspaceOwner === workspaceOwner && row.owner.path === mutationOwner.path);
  const conflict = operations.find((row) => row.state === "conflict");
  const ask: NameAsk | null = conflict ? {
    name: conflict.conflictName ?? conflict.name,
    dir: conflict.dir,
    more: 0,
    answer: (answer) => {
      const attempt = attempts.current.get(conflict.id);
      if (attempt?.id !== conflict.attemptId || !currentOwner(mutationOwner)) return;
      if (answer) void execute(attempt.request, answer, attempt.shown);
      else cancel(conflict);
    },
  } : null;

  return { operations, ask, cancel, copyTo, duplicate, compress };
}
