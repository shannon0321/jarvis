import { t } from "../../../i18n";
import { joinPath } from "../../../lib/files";
import { bytes } from "../../../lib/format";
import { cx, IconButton } from "../../../ui/atoms";
import type { RemoteOperation } from "./use-file-remote-operations";
import type { Upload } from "./use-file-uploads";
import { FileGlyph } from "./parts";

/** Uploads and remote operations at the panel's foot: progress and cancel, with upload failure retry. */
export function FileOpsTray({ uploads, operations, onCancel, onCancelRemote, onRetry }: {
  uploads: Upload[];
  operations: RemoteOperation[];
  onCancel: (u: Upload) => void;
  onCancelRemote: (op: RemoteOperation) => void;
  onRetry: (u: Upload) => void;
}) {
  const shown = uploads.filter((u) => u.state !== "conflict");
  const remoteShown = operations.filter((op) => op.shown && op.state !== "conflict");
  if (!shown.length && !remoteShown.length) return null;
  const left = shown.filter((u) => u.state === "queued" || u.state === "sending").length;
  const remoteLeft = remoteShown.filter((op) => op.state === "running").length;
  return (
    <section aria-label={shown.length ? t("files-ops.uploads") : t("files-ops.file_operations")} data-unsaved={left ? "" : undefined} className="shrink-0 border-t border-line bg-inset px-3 py-2">
      <p className="pb-1 text-[11.5px] font-medium text-ink-2" aria-live="polite">
        {left ? t("files-ops.uploading", { count: left }) : remoteLeft ? t("files-ops.operations_running", { count: remoteLeft }) : t("files-ops.uploads_done")}
      </p>
      <ul className="flex max-h-40 flex-col gap-1 overflow-y-auto">
        {shown.map((u) => {
          const pct = u.file.size ? Math.min(100, Math.round((u.sent / u.file.size) * 100)) : u.state === "done" ? 100 : 0;
          return (
            <li key={u.id} className="flex items-center gap-2">
              <FileGlyph name={u.file.name} />
              <span className="min-w-0 flex-1">
                <span className="flex items-baseline gap-2">
                  <span className="truncate text-[12.5px] text-ink" title={joinPath(u.dir, u.file.name)}>
                    {u.file.name}
                  </span>
                  <span className="ml-auto shrink-0 text-[11px] text-ink-3 tabular-nums">
                    {u.state === "done" ? t("files-ops.upload_done") : u.state === "queued" ? t("files-ops.upload_waiting") : u.state === "failed" ? "" : `${pct}%`}
                  </span>
                </span>
                {u.state === "failed" ? (
                  <span className="block truncate text-[11.5px] text-red" title={u.error}>
                    {u.error}
                  </span>
                ) : (
                  <span
                    role="progressbar"
                    aria-label={u.file.name}
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={pct}
                    aria-valuetext={`${pct}% · ${bytes(u.sent)} / ${bytes(u.file.size)}`}
                    className="mt-1 block h-1 overflow-hidden rounded-full bg-field"
                  >
                    <span className={cx("block h-full rounded-full transition-[width] duration-200", u.state === "done" ? "bg-green" : "bg-accent")} style={{ width: `${pct}%` }} />
                  </span>
                )}
              </span>
              {u.state === "failed" && <IconButton icon="retry" label={t("files-ops.upload_retry", { name: u.file.name })} onClick={() => onRetry(u)} size={26} iconSize={13} />}
              {u.state !== "done" && <IconButton icon="x" label={t("files-ops.upload_cancel", { name: u.file.name })} onClick={() => onCancel(u)} size={26} iconSize={13} />}
            </li>
          );
        })}
        {remoteShown.map((op) => <RemoteOperationRow key={`remote-${op.id}`} operation={op} onCancel={() => onCancelRemote(op)} />)}
      </ul>
    </section>
  );
}

function RemoteOperationRow({ operation: op, onCancel }: { operation: RemoteOperation; onCancel: () => void }) {
  const { bytes_done: bytesDone = 0, bytes_total: bytesTotal = 0, files_done: filesDone = 0, files_total: filesTotal = 0 } = op.progress ?? {};
  const pct = op.state === "done" ? 100 : bytesTotal > 0 ? Math.min(100, Math.round((bytesDone / bytesTotal) * 100)) : filesTotal > 0 ? Math.min(100, Math.round((filesDone / filesTotal) * 100)) : 0;
  const name = op.kind === "zip" ? op.name : op.targets[0]?.name ?? op.name;
  const files = filesTotal > 0 ? `${filesDone} / ${filesTotal}` : "";
  const detail = op.state === "done" ? t("files-ops.operation_done") : bytesTotal > 0 ? `${files}${files ? " · " : ""}${bytes(bytesDone)} / ${bytes(bytesTotal)}` : files || t("files-ops.operation_preparing");
  return (
    <li className="flex items-center gap-2">
      <FileGlyph name={name} />
      <span className="min-w-0 flex-1">
        <span className="flex items-baseline gap-2">
          <span className="truncate text-xs text-ink" title={op.dir}>{op.name}</span>
          <span className="ml-auto shrink-0 text-xs text-ink-3 tabular-nums">{op.state === "done" ? t("files-ops.operation_done") : `${pct}%`}</span>
        </span>
        <span
          role="progressbar"
          aria-label={op.targets[0]?.name ?? op.name}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={pct}
          aria-valuetext={`${pct}% · ${detail}`}
          className="mt-1 block h-1 overflow-hidden rounded-full bg-field"
        >
          <span className={cx("block h-full rounded-full transition-[width] duration-200", op.state === "done" ? "bg-green" : "bg-accent")} style={{ width: `${pct}%` }} />
        </span>
        <span className="mt-1 block truncate text-xs text-ink-3" title={detail}>{detail}</span>
      </span>
      {op.state !== "done" && <IconButton
        icon="x"
        label={t(op.kind === "copy" ? "files-ops.copy_cancel" : "files-ops.compress_cancel", { name: op.name })}
        onClick={onCancel}
        size={26}
        iconSize={13}
      />}
    </li>
  );
}
