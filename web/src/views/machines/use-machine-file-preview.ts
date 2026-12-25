import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText, isAbort } from "../../lib/api";
import {
  previewMachineFile,
  saveMachineFile,
  tailMachineFile,
  type MachineFileEntry,
  type MachineFilePreviewResponse,
  type MachineFileTailResponse,
} from "../../lib/machine-files-api";
import { pathIsWithin, shouldDefaultToTail } from "./file-browser-model";
import { computeLineDiff, detectLineEnding, normalizeToLF, restoreLineEnding, type LineEnding } from "./fileDiff";

type ViewMode = "preview" | "tail";
type FileRead = {
  entry: MachineFileEntry;
  mode: ViewMode;
  lines: number;
  controller: AbortController;
  resolvedPath?: string;
};
type Content =
  | { kind: "preview"; file: MachineFilePreviewResponse }
  | { kind: "tail"; file: MachineFileTailResponse };
type Draft = { text: string; eol: LineEnding; review: boolean; acknowledged: boolean };

const DEFAULT_EDIT_MAX_BYTES = 1024 * 1024;

export type PreviewPreferences = {
  tailLines: number;
  setTailLines: (lines: number) => void;
  wrap: boolean;
  setWrap: (update: (current: boolean) => boolean) => void;
};

export function useMachineFilePreview(mid: string, { tailLines, setTailLines, wrap, setWrap }: PreviewPreferences, onSaved: () => void) {
  const currentRead = useRef<FileRead | null>(null);
  const [read, setRead] = useState<FileRead | null>(null);
  const [content, setContent] = useState<Content | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [draft, setDraft] = useState<Draft | null>(null);
  const [saveState, setSaveState] = useState<"idle" | "saving" | "saved" | "conflict">("idle");

  useLayoutEffect(() => () => currentRead.current?.controller.abort(), []);

  function resetEditor() {
    setDraft(null);
    setSaveState("idle");
  }

  function clear() {
    currentRead.current?.controller.abort();
    currentRead.current = null;
    setRead(null);
    setContent(null);
    setLoading(false);
    setError("");
    resetEditor();
  }

  async function load(entry: MachineFileEntry, mode: ViewMode, lines: number, path = entry.path) {
    currentRead.current?.controller.abort();
    const controller = new AbortController();
    const { signal } = controller;
    const request: FileRead = { entry, mode, lines, controller };
    currentRead.current = request;
    setRead(request);
    setContent(null);
    setLoading(true);
    setError("");
    resetEditor();
    try {
      const result: Content = mode === "tail"
        ? { kind: "tail", file: await tailMachineFile(mid, path, lines, signal) }
        : { kind: "preview", file: await previewMachineFile(mid, path, signal) };
      if (signal.aborted) return;
      currentRead.current = { ...request, resolvedPath: result.file.path };
      setContent(result);
    } catch (error) {
      if (!signal.aborted && !isAbort(error)) {
        setError(t("machines-files.load_error", { error: errorText(error) }));
      }
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }

  function open(entry: MachineFileEntry, mode: ViewMode = shouldDefaultToTail(entry) ? "tail" : "preview") {
    void load(entry, mode, tailLines);
  }

  function rename(oldPath: string, entry: MachineFileEntry, newPath: string, directory: boolean) {
    const selected = currentRead.current;
    if (!selected) return;
    if (directory) {
      if (pathIsWithin(selected.entry.path, oldPath)) clear();
    } else if (selected.entry.path === oldPath || selected.resolvedPath === oldPath) {
      void load(entry, selected.mode, selected.lines, newPath);
    }
  }

  function remove(path: string) {
    if (currentRead.current?.entry.path === path) clear();
  }

  function switchMode(mode: ViewMode) {
    if (read) void load(read.entry, mode, tailLines);
  }

  function changeTailLines(lines: number) {
    setTailLines(lines);
    if (read?.mode === "tail") void load(read.entry, "tail", lines);
  }

  const preview = content?.kind === "preview" ? content.file : null;
  const tail = content?.kind === "tail" ? content.file : null;
  const previewEol = useMemo(() => preview && !preview.binary ? detectLineEnding(preview.text ?? "") : "lf", [preview]);
  const mixedEol = previewEol === "mixed";
  const canEdit = Boolean(preview?.editable && !preview.binary && !preview.truncated && !mixedEol && preview.mtime && preview.sha256);
  const editMaxBytes = preview?.edit_max_bytes ?? DEFAULT_EDIT_MAX_BYTES;
  const saveText = useMemo(() => draft ? restoreLineEnding(draft.text, draft.eol) : "", [draft?.text, draft?.eol]);
  const draftBytes = useMemo(() => new TextEncoder().encode(saveText).length, [saveText]);
  const diff = useMemo(
    () => draft?.review && preview ? computeLineDiff(preview.text ?? "", saveText) : null,
    [draft?.review, preview, saveText],
  );

  function startEdit() {
    if (!canEdit || !preview) return;
    setDraft({ text: normalizeToLF(preview.text ?? ""), eol: previewEol, review: false, acknowledged: false });
    setSaveState("idle");
    setError("");
  }

  async function confirmSave() {
    if (!read || !preview || !draft) return;
    const { signal } = read.controller;
    setSaveState("saving");
    setError("");
    try {
      const result = await saveMachineFile(mid, preview, saveText, Boolean(preview.sensitive && draft.acknowledged));
      onSaved();
      if (signal.aborted) return;
      setContent({
        kind: "preview",
        file: {
          ...preview,
          text: saveText,
          size: result.size,
          bytes_read: result.size,
          mode: result.mode,
          perm: result.perm,
          mtime: result.mtime,
          revision: result.revision,
          sha256: result.sha256,
          sensitive: result.sensitive ?? preview.sensitive,
          sensitive_reason: result.sensitive_reason ?? preview.sensitive_reason,
        },
      });
      setDraft(null);
      setSaveState("saved");
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof ApiError && error.code === "file_changed") {
        setSaveState("conflict");
        setDraft({ ...draft, review: false });
      } else {
        setSaveState("idle");
        setError(t("machines-files.action_error", { error: errorText(error) }));
      }
    }
  }

  return {
    open, clear, rename, remove,
    view: {
      entry: read?.entry, mode: read?.mode, preview, tail, loading, error,
      tailLines, changeTailLines, switchMode, wrap, toggleWrap: () => setWrap((on) => !on),
      editor: {
        draft, setDraft, diff, draftBytes, editMaxBytes, saveState, saveText,
        mixedEol, canEdit, startEdit, confirmSave, resetEditor,
      },
    },
  };
}
