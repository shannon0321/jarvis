import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import {
  createMachineFile, deleteMachineFile, renameMachineFile,
  type MachineFileEntry, type MachineFileListResponse,
} from "../../lib/machine-files-api";
import { classifyTargetPath } from "./file-browser-model";
import { classifySensitivePathClient } from "./fileDiff";

type CreateKind = "file" | "dir";
type EntryForm =
  | { kind: "create"; createKind: CreateKind; name: string; text: string; acknowledged: boolean; serverReason?: string }
  | { kind: "rename"; target: MachineFileEntry; destination: string; acknowledged: boolean }
  | { kind: "delete"; target: MachineFileEntry; acknowledged: boolean };

export type EntryChange =
  | { kind: "create"; entry?: MachineFileEntry }
  | { kind: "rename"; target: MachineFileEntry; entry: MachineFileEntry; path: string }
  | { kind: "delete"; target: MachineFileEntry };

function sensitivity(form: EntryForm, dir: MachineFileListResponse) {
  if (form.kind === "create") {
    return form.serverReason === undefined
      ? classifyTargetPath(dir, form.name)
      : { sensitive: true, reason: form.serverReason };
  }
  if (form.target.sensitive) return { sensitive: true, reason: form.target.sensitive_reason ?? "" };
  if (form.kind === "rename") return classifySensitivePathClient(form.destination);
  return { sensitive: false, reason: "" };
}

export function useMachineFileEntryAction(
  mid: string,
  { dir, isCurrent, setError, setNotice }: {
    dir: MachineFileListResponse | null;
    isCurrent: (path: string) => boolean;
    setError: (error: string) => void;
    setNotice: (notice: string) => void;
  },
  onWritten: (change: EntryChange, path: string) => void,
) {
  const [form, setForm] = useState<EntryForm | null>(null);
  const [busy, setBusy] = useState(false);
  const pending = useRef<object | null>(null);
  const sensitive = form && dir ? sensitivity(form, dir) : { sensitive: false, reason: "" };

  useLayoutEffect(() => () => { pending.current = null; }, []);

  function open(next: EntryForm | null) {
    if (next && (!dir || !isCurrent(dir.path))) return;
    pending.current = null;
    setBusy(false);
    setForm(next);
  }

  async function submit() {
    if (!form || !dir || !isCurrent(dir.path) || pending.current) return;
    const confirmSensitive = sensitive.sensitive && form.acknowledged;
    const operation = {};
    pending.current = operation;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let change: EntryChange;
      switch (form.kind) {
        case "create": {
          const result = await createMachineFile(mid, dir.path, form.name.trim(), form.createKind, form.text, confirmSensitive);
          change = { kind: "create", entry: form.createKind === "file" ? result.entry : undefined };
          break;
        }
        case "rename": {
          const result = await renameMachineFile(mid, form.target.path, form.destination.trim(), confirmSensitive);
          change = { kind: "rename", target: form.target, entry: result.entry, path: result.entry.path || result.path };
          break;
        }
        case "delete":
          await deleteMachineFile(mid, form.target.path, confirmSensitive);
          change = { kind: "delete", target: form.target };
          break;
      }
      if (pending.current !== operation || !isCurrent(dir.path)) return;
      setForm(null);
      onWritten(change, dir.path);
    } catch (error) {
      if (pending.current !== operation || !isCurrent(dir.path)) return;
      if (form.kind === "create" && error instanceof ApiError && error.code === "machine_file_sensitive_confirm") {
        const reason = typeof error.body.sensitive_reason === "string" ? error.body.sensitive_reason : "";
        setForm({ ...form, serverReason: reason, acknowledged: false });
      } else {
        setError(t("machines-files.action_error", { error: errorText(error) }));
      }
    } finally {
      if (pending.current === operation) {
        pending.current = null;
        setBusy(false);
      }
    }
  }

  return {
    dialog: { form, setForm, busy, sensitive, submit, close: () => open(null) },
    create: (createKind: CreateKind) => open({ kind: "create", createKind, name: "", text: "", acknowledged: false }),
    rename: (target: MachineFileEntry) => open({ kind: "rename", target, destination: target.path, acknowledged: false }),
    remove: (target: MachineFileEntry) => open({ kind: "delete", target, acknowledged: false }),
  };
}
