import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText, isAbort } from "../../lib/api";
import { uploadMachineFile, type MachineFileListResponse } from "../../lib/machine-files-api";
import { formatSize } from "./file-browser-labels";
import { classifyTargetPath } from "./file-browser-model";

const MAX_UPLOAD_BYTES = 100 * 1024 * 1024;

type UploadTarget = { dir: string; file: File; overwrite?: boolean; confirmSensitive?: boolean };
type PendingUpload = UploadTarget & ({ kind: "exists" } | { kind: "sensitive"; reason: string; acknowledged: boolean });

export function useMachineFileUpload(
  mid: string,
  { isCurrent, load, setError, setNotice }: {
    isCurrent: (path: string) => boolean;
    load: (path: string) => Promise<void>;
    setError: (error: string) => void;
    setNotice: (notice: string) => void;
  },
) {
  const request = useRef<AbortController | null>(null);
  const [progress, setProgress] = useState<{ name: string; loaded: number; total: number } | null>(null);
  const [pending, setPending] = useState<PendingUpload | null>(null);
  const tooLarge = () => t("machines-files.upload_too_large", { max: formatSize(MAX_UPLOAD_BYTES) });

  useLayoutEffect(() => () => {
    const previous = request.current;
    request.current = null;
    previous?.abort();
  }, []);

  async function start(target: UploadTarget) {
    if (!isCurrent(target.dir)) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const { dir, file, overwrite, confirmSensitive } = target;
    setError("");
    setNotice("");
    setPending(null);
    setProgress({ name: file.name, loaded: 0, total: file.size });
    try {
      const done = await uploadMachineFile(mid, file, {
        dir, overwrite, confirmSensitive, signal: controller.signal,
        onProgress: (loaded, total) => {
          if (request.current === controller) setProgress({ name: file.name, loaded, total });
        },
      });
      if (request.current !== controller) return;
      setNotice(t("machines-files.upload_complete", { name: file.name, size: formatSize(done.size ?? file.size) }));
      if (isCurrent(dir)) void load(dir);
    } catch (error) {
      if (request.current !== controller) return;
      if (isAbort(error)) {
        setNotice(t("machines-files.upload_cancelled"));
      } else if (error instanceof ApiError) {
        if (isCurrent(dir) && error.status === 409 && error.code === "exists") {
          setPending({ ...target, kind: "exists" });
        } else if (isCurrent(dir) && error.status === 412 && error.code === "machine_file_sensitive_confirm") {
          const reason = typeof error.body.sensitive_reason === "string" ? error.body.sensitive_reason : "";
          setPending({ ...target, kind: "sensitive", reason, acknowledged: false });
        } else if (error.status === 413 || error.code === "too_large") {
          setError(tooLarge());
        } else {
          setError(t("machines-files.action_error", { error: error.message }));
        }
      } else {
        setError(t("machines-files.action_error", { error: errorText(error) }));
      }
    } finally {
      if (request.current === controller) {
        request.current = null;
        setProgress(null);
      }
    }
  }

  function pick(file: File | undefined, dir: MachineFileListResponse) {
    if (!file || !isCurrent(dir.path)) return;
    if (file.size > MAX_UPLOAD_BYTES) {
      setError(tooLarge());
      return;
    }
    const target = { file, dir: dir.path };
    const sensitive = classifyTargetPath(dir, file.name);
    if (sensitive.sensitive) {
      setPending({ ...target, kind: "sensitive", reason: sensitive.reason, acknowledged: false });
    } else {
      void start(target);
    }
  }

  return {
    pick, progress, pending,
    clearPending: () => setPending(null),
    cancel: () => request.current?.abort(),
    confirm: () => {
      if (pending?.kind === "exists") void start({ ...pending, overwrite: true });
      if (pending?.kind === "sensitive" && pending.acknowledged) void start({ ...pending, confirmSensitive: true });
    },
    acknowledge: (acknowledged: boolean) => {
      setPending((value) => value?.kind === "sensitive" ? { ...value, acknowledged } : value);
    },
  };
}
