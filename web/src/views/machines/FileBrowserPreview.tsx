import { t } from "../../i18n";
import { machineFileDownloadURL } from "../../lib/machine-files-api";
import { Button, cx, Loading } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { FileBrowserEditor } from "./FileBrowserEditor";
import { formatSize, sensitiveReasonLabel } from "./file-browser-labels";
import type { useMachineFilePreview } from "./use-machine-file-preview";

const TAIL_LINE_OPTIONS = [100, 200, 500, 1000] as const;

export function FileBrowserPreview({ mid, view }: { mid: string; view: ReturnType<typeof useMachineFilePreview>["view"] }) {
  const {
    entry: selectedEntry, mode, preview, tail, loading: loadingFile, error: fileError,
    tailLines, changeTailLines, switchMode, wrap, toggleWrap, editor,
  } = view;
  const { canEdit, mixedEol: previewMixedEol, startEdit, editMaxBytes } = editor;
  const editing = Boolean(editor.draft);
  const activeFile = mode === "tail" ? tail : preview;
  const activeSensitive = Boolean(activeFile?.sensitive ?? selectedEntry?.sensitive);
  const activeSensitiveReason = activeFile?.sensitive_reason ?? selectedEntry?.sensitive_reason;
  const activeBinary = Boolean(activeFile?.binary);
  const downloadPath = activeFile?.path ?? selectedEntry?.path ?? "";
  const downloadName = activeFile?.name ?? selectedEntry?.name ?? "";

  return (
    <div className="flex flex-col overflow-hidden rounded-card bg-surface shadow-card">
      {!selectedEntry ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-ink-3" style={{ minHeight: "16rem" }}>
          <Icon name="read" size={20} className="text-ink-3" />
          <p>{t("machines-files.select_file")}</p>
        </div>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="truncate font-mono text-sm font-semibold text-ink">{selectedEntry.name}</h3>
                <span className="font-mono text-xs text-ink-3">{formatSize(activeFile?.size ?? selectedEntry.size)}</span>
                {preview?.mode && <span className="font-mono text-xs text-ink-3">{preview.mode}</span>}
              </div>
              <p className="truncate font-mono text-xs text-ink-3" title={activeFile?.canonical_path || selectedEntry.path}>
                {activeFile?.canonical_path || selectedEntry.path}
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <div className="flex items-center rounded-control bg-inset p-0.5 shadow-hairline" role="tablist">
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "preview"}
                  onClick={() => switchMode("preview")}
                  className={cx(
                    "rounded px-2 py-1 text-xs transition-colors",
                    mode === "preview" ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-3 hover:text-ink",
                  )}
                >
                  {t("machines-files.mode_preview")}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "tail"}
                  onClick={() => switchMode("tail")}
                  className={cx(
                    "rounded px-2 py-1 text-xs transition-colors",
                    mode === "tail" ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-3 hover:text-ink",
                  )}
                >
                  {t("machines-files.mode_tail")}
                </button>
              </div>

              {mode === "preview" && !editing && preview && (
                <Button
                  tone="secondary"
                  icon="pencil"
                  disabled={!canEdit || loadingFile}
                  title={
                    canEdit
                      ? undefined
                      : previewMixedEol
                        ? t("machines-files.edit_mixed_eol_hint")
                        : t("machines-files.edit_disabled_hint", { max: formatSize(editMaxBytes) })
                  }
                  onClick={startEdit}
                >
                  {t("machines-files.edit")}
                </Button>
              )}

              {mode === "tail" && (
                <>
                  <select
                    aria-label={t("machines-files.tail_lines_label")}
                    value={tailLines}
                    onChange={(e) => changeTailLines(Number(e.target.value))}
                    className="h-7 rounded-control bg-inset px-2 text-xs text-ink shadow-hairline outline-none"
                  >
                    {TAIL_LINE_OPTIONS.map((n) => (
                      <option key={n} value={n}>
                        {t("machines-files.tail_lines_option", { count: n })}
                      </option>
                    ))}
                  </select>
                  <Button
                    tone="secondary"
                    icon="retry"
                    disabled={loadingFile}
                    onClick={() => switchMode("tail")}
                  >
                    {t("machines-files.tail_refresh")}
                  </Button>
                </>
              )}

              {!activeBinary && !editing && (
                <Button tone="quiet" onClick={() => toggleWrap()}>
                  {wrap ? t("machines-files.wrap_on") : t("machines-files.wrap_off")}
                </Button>
              )}

              {downloadPath && (
                <a
                  href={machineFileDownloadURL(mid, downloadPath)}
                  download={downloadName}
                  className="inline-flex h-8 items-center gap-1.5 rounded-control bg-inset px-2.5 text-xs font-medium text-ink shadow-hairline transition-colors hover:bg-hover"
                  data-testid="machine-file-download"
                >
                  <Icon name="download" size={13} />
                  {t("machines-files.download")}
                </a>
              )}
            </div>
          </div>

          {activeSensitive && (
            <div className="flex items-center gap-2 border-b border-line bg-orange-tint px-4 py-2 text-xs text-ink" data-testid="sensitive-banner">
              <Icon name="shield" size={14} className="shrink-0 text-orange" />
              <span>{t("machines-files.sensitive_banner", { reason: sensitiveReasonLabel(activeSensitiveReason) })}</span>
            </div>
          )}

          {editor.saveState === "saved" && (
            <div className="border-b border-line bg-green-tint px-4 py-1.5 text-xs text-green" data-testid="saved-notice">
              {t("machines-files.saved_notice")}
            </div>
          )}

          {editor.saveState === "conflict" && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-red-tint px-4 py-2 text-xs text-ink" role="alert" data-testid="cas-conflict-banner">
              <div>
                <div className="font-semibold text-red">{t("machines-files.cas_conflict_title")}</div>
                <p className="text-ink-2">{t("machines-files.cas_conflict_body")}</p>
              </div>
              <Button
                tone="secondary"
                icon="retry"
                onClick={() => switchMode("preview")}
              >
                {t("machines-files.reload_latest")}
              </Button>
            </div>
          )}

          {mode === "preview" && preview?.editable && !preview.binary && !preview.truncated && previewMixedEol && (
            <div className="border-b border-line bg-field px-4 py-2 text-xs text-ink-2" data-testid="mixed-eol-notice">
              {t("machines-files.edit_mixed_eol_hint")}
            </div>
          )}

          {mode === "preview" && preview?.truncated && !preview.binary && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-field px-4 py-2 text-xs text-ink-2">
              <span>
                {t("machines-files.preview_truncated", {
                  max: formatSize(preview.max_bytes),
                  shown: formatSize(preview.bytes_read),
                  total: formatSize(preview.size),
                })}
              </span>
              <Button tone="secondary" onClick={() => switchMode("tail")}>
                {t("machines-files.switch_to_tail")}
              </Button>
            </div>
          )}

          {mode === "tail" && tail && !tail.binary && (
            <div className="border-b border-line bg-field px-4 py-1.5 font-mono text-xs text-ink-3">
              {t("machines-files.tail_meta", {
                lines: tail.lines,
                bytes: formatSize(tail.bytes_read),
                offset: tail.offset,
              })}
            </div>
          )}

          {fileError && (
            <p role="alert" className="m-4 rounded-control bg-red-tint px-3 py-2 text-xs text-red">
              {fileError}
            </p>
          )}

          {loadingFile ? (
            <div className="flex h-56 items-center justify-center">
              <Loading />
            </div>
          ) : activeBinary ? (
            <div className="flex flex-col items-center justify-center gap-3 p-8 text-center" data-testid="binary-refusal">
              <Icon name="warning" size={22} className="text-orange" />
              <h4 className="text-sm font-semibold text-ink">{t("machines-files.binary_title")}</h4>
              <p className="max-w-md text-xs text-ink-2">
                {t("machines-files.binary_body", {
                  mime: activeFile?.mime || "application/octet-stream",
                  size: formatSize(activeFile?.size ?? selectedEntry.size),
                })}
              </p>
              {downloadPath && (
                <a
                  href={machineFileDownloadURL(mid, downloadPath)}
                  download={downloadName}
                  className="inline-flex h-8 items-center gap-1.5 rounded-control bg-ink px-3 text-xs font-medium text-surface transition-opacity hover:opacity-90"
                >
                  <Icon name="download" size={13} />
                  {t("machines-files.download")}
                </a>
              )}
            </div>
          ) : editor.draft ? (
            <FileBrowserEditor editor={editor} preview={preview} />
          ) : activeFile && !(activeFile.text ?? "") ? (
            <p className="p-6 text-center text-xs text-ink-3">{t("machines-files.empty_file")}</p>
          ) : activeFile ? (
            <pre
              className={cx(
                "flex-1 overflow-auto bg-inset p-4 font-mono text-xs leading-relaxed text-ink select-text",
                wrap ? "whitespace-pre-wrap break-words" : "whitespace-pre",
              )}
              style={{ maxHeight: "34rem" }}
              data-testid="machine-file-content"
            >
              {activeFile.text}
            </pre>
          ) : null}
        </>
      )}
    </div>
  );
}
