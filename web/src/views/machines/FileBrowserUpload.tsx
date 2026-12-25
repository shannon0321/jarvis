import { t } from "../../i18n";
import { Button } from "../../ui/atoms";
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
        <div className="mt-3 flex flex-col gap-2 rounded-control bg-orange-tint p-3 text-xs text-ink" data-testid="upload-confirm-panel">
          {pendingUpload.kind === "sensitive" ? (
            <>
              <div className="flex items-center gap-2 font-medium">
                <Icon name="shield" size={14} className="shrink-0 text-orange" />
                <span>
                  {t("machines-files.upload_sensitive_prompt", {
                    name: pendingUpload.file.name,
                    reason: sensitiveReasonLabel(pendingUpload.reason),
                  })}
                </span>
              </div>
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  checked={pendingUpload.acknowledged}
                  onChange={(e) => upload.acknowledge(e.target.checked)}
                  data-testid="upload-sensitive-checkbox"
                />
                <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(pendingUpload.reason) })}</span>
              </label>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  tone="primary"
                  disabled={!pendingUpload.acknowledged}
                  onClick={upload.confirm}
                >
                  {t("machines-files.upload_confirm_start")}
                </Button>
                <Button tone="secondary" onClick={upload.clearPending}>
                  {t("machines-files.cancel")}
                </Button>
              </div>
            </>
          ) : (
            <>
              <div className="font-medium">
                {t("machines-files.upload_exists_prompt", { name: pendingUpload.file.name })}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  tone="primary"
                  onClick={upload.confirm}
                >
                  {t("machines-files.upload_overwrite")}
                </Button>
                <Button tone="secondary" onClick={upload.clearPending}>
                  {t("machines-files.cancel")}
                </Button>
              </div>
            </>
          )}
        </div>
      )}
    </>
  );
}
