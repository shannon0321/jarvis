import { t } from "../../i18n";
import { Button } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { formatSize, sensitiveReasonLabel } from "./file-browser-labels";
import type { useMachineFileUpload } from "./use-machine-file-upload";

export function FileBrowserUpload({ upload }: { upload: ReturnType<typeof useMachineFileUpload> }) {
  const { progress: uploadProgress, pending: pendingUpload } = upload;
  const uploadPct = uploadProgress && uploadProgress.total > 0
    ? Math.min(100, Math.round((uploadProgress.loaded / uploadProgress.total) * 100))
    : 0;

  return (
    <>
      {uploadProgress && (
        <div className="mt-3 flex flex-col gap-2 rounded-control bg-field p-3 text-xs" data-testid="upload-progress-panel">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-mono text-ink">
              {t("machines-files.upload_uploading", {
                name: uploadProgress.name,
                loaded: formatSize(uploadProgress.loaded),
                total: formatSize(uploadProgress.total),
                percent: uploadPct,
              })}
            </span>
            <Button tone="secondary" onClick={upload.cancel}>
              {t("machines-files.upload_cancel")}
            </Button>
          </div>
          <div className="h-2 overflow-hidden rounded-full bg-inset">
            <div className="h-2 bg-ink" style={{ width: `${uploadPct}%`, transition: "width 120ms linear" }} />
          </div>
        </div>
      )}

      {pendingUpload && (
        <Notice
          tone="attention"
          compact
          className="mt-3"
          data-testid="upload-confirm-panel"
          icon={pendingUpload.kind === "sensitive" ? <Icon name="lock" size={12} /> : undefined}
          message={
            <span className="font-medium">
              {pendingUpload.kind === "sensitive"
                ? t("machines-files.upload_sensitive_prompt", { name: pendingUpload.file.name, reason: sensitiveReasonLabel(pendingUpload.reason) })
                : t("machines-files.upload_exists_prompt", { name: pendingUpload.file.name })}
            </span>
          }
          description={pendingUpload.kind === "sensitive" && (
            <label className="flex items-start gap-2 text-ink">
              <input
                type="checkbox"
                checked={pendingUpload.acknowledged}
                onChange={(e) => upload.acknowledge(e.target.checked)}
                data-testid="upload-sensitive-checkbox"
              />
              <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(pendingUpload.reason) })}</span>
            </label>
          )}
          actions={
            <>
              <Button
                size="sm"
                tone="primary"
                disabled={pendingUpload.kind === "sensitive" && !pendingUpload.acknowledged}
                onClick={upload.confirm}
              >
                {pendingUpload.kind === "sensitive" ? t("machines-files.upload_confirm_start") : t("machines-files.upload_overwrite")}
              </Button>
              <Button size="sm" onClick={upload.clearPending}>
                {t("machines-files.cancel")}
              </Button>
            </>
          }
        />
      )}
    </>
  );
}
