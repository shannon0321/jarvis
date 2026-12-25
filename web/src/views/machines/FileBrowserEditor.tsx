import { t } from "../../i18n";
import type { MachineFilePreviewResponse } from "../../lib/machine-files-api";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { formatSize, sensitiveReasonLabel } from "./file-browser-labels";
import type { useMachineFilePreview } from "./use-machine-file-preview";

export function FileBrowserEditor({
  editor, preview,
}: {
  editor: ReturnType<typeof useMachineFilePreview>["view"]["editor"];
  preview: MachineFilePreviewResponse | null;
}) {
  const { draft, setDraft, diff: diffResult, draftBytes, editMaxBytes, saveState, saveText, confirmSave, resetEditor } = editor;
  if (!draft) return null;
  const saving = saveState === "saving";
  const draftOversized = draftBytes > editMaxBytes;

  return diffResult ? (
    <div className="flex flex-col gap-3 p-4 text-xs" data-testid="machine-file-diff">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="font-semibold text-ink">{t("machines-files.diff_title")}</span>
        <span className="font-mono text-ink-3">
          {t("machines-files.diff_summary", { added: diffResult.added, removed: diffResult.removed })}
        </span>
      </div>

      {!diffResult.changed ? (
        <p className="rounded-control bg-field px-3 py-2 text-ink-3">{t("machines-files.diff_no_changes")}</p>
      ) : (
        <div className="overflow-auto rounded-control bg-inset font-mono text-xs" style={{ maxHeight: "22rem" }}>
          {diffResult.hunks.map((hunk, hi) => (
            <div key={hi}>
              <div className="bg-field px-3 py-1 text-ink-3">
                {`@@ -${hunk.oldStart},${hunk.oldCount} +${hunk.newStart},${hunk.newCount} @@`}
              </div>
              {hunk.lines.map((line, li) => (
                <div
                  key={li}
                  className={cx(
                    "whitespace-pre px-3 py-0.5",
                    line.type === "add" && "bg-green-tint text-green",
                    line.type === "del" && "bg-red-tint text-red",
                    line.type === "context" && "text-ink-2",
                  )}
                >
                  {`${line.type === "add" ? "+" : line.type === "del" ? "-" : " "}${line.text}`}
                </div>
              ))}
            </div>
          ))}
        </div>
      )}

      {preview?.sensitive && (
        <div className="flex flex-col gap-2 rounded-control bg-orange-tint p-3 text-xs text-ink" data-testid="sensitive-write-warning">
          <div className="flex items-center gap-2 font-semibold">
            <Icon name="shield" size={14} className="shrink-0 text-orange" />
            <span>{t("machines-files.sensitive_write_warning", { reason: sensitiveReasonLabel(preview.sensitive_reason) })}</span>
          </div>
          <label className="flex items-start gap-2">
            <input
              type="checkbox"
              checked={draft.acknowledged}
              onChange={(e) => setDraft({ ...draft, acknowledged: e.target.checked })}
              data-testid="sensitive-confirm-checkbox"
            />
            <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(preview.sensitive_reason) })}</span>
          </label>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <Button
          tone="primary"
          disabled={saving || !diffResult.changed || (Boolean(preview?.sensitive) && !draft.acknowledged)}
          onClick={() => void confirmSave()}
        >
          {saving ? t("machines-files.saving") : t("machines-files.confirm_save")}
        </Button>
        <Button tone="secondary" disabled={saving} onClick={() => setDraft({ ...draft, review: false })}>
          {t("machines-files.back_to_edit")}
        </Button>
      </div>
    </div>
  ) : (
    <div className="flex flex-1 flex-col gap-2 p-4">
      <textarea
        value={draft.text}
        onChange={(e) => setDraft({ ...draft, text: e.target.value })}
        aria-label={t("machines-files.edit_label")}
        data-testid="machine-file-editor"
        className="flex-1 rounded-control bg-inset p-3 font-mono text-xs leading-relaxed text-ink shadow-hairline outline-none"
        style={{ minHeight: "22rem", maxHeight: "34rem" }}
      />
      {draftOversized && (
        <p role="alert" className="rounded-control bg-red-tint px-3 py-1.5 text-xs text-red">
          {t("machines-files.edit_oversized", { max: formatSize(editMaxBytes) })}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span className="font-mono text-ink-3 tabular-nums">
          {t("machines-files.edit_bytes", { bytes: formatSize(draftBytes), max: formatSize(editMaxBytes) })}
        </span>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            tone="primary"
            disabled={draftOversized || saveText === (preview?.text ?? "")}
            onClick={() => setDraft({ ...draft, acknowledged: false, review: true })}
          >
            {t("machines-files.review_diff")}
          </Button>
          <Button tone="secondary" onClick={resetEditor}>
            {t("machines-files.cancel")}
          </Button>
        </div>
      </div>
    </div>
  );
}
