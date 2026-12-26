// Synchronous image, video, and audio viewers for FileView.
import { useState } from "react";
import type { FileContent } from "../../../lib/file-reader";
import { bytes } from "../../../lib/format";
import { cx } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ImageViewer, type ViewerImage } from "../../../ui/ImageViewer";
import { MediaPlayer } from "../../../ui/Media";
import { t } from "../../../i18n";
import { Empty } from "./parts";

/**
 * An image; `fallback` is what to show when this browser cannot draw it (HEIC outside Safari): the picture the machine
 * draws for its thumbnail.
 */
export function ImageView({ file, src: original, fallback }: { file: FileContent; src: string; fallback?: string }) {
  const [dims, setDims] = useState<[number, number] | null>(null);
  const [big, setBig] = useState(false);
  const [stage, setStage] = useState<"original" | "fallback" | "failed">("original");
  const src = stage === "fallback" && fallback ? fallback : original;
  const failed = () => setStage((s) => (s === "original" && fallback ? "fallback" : "failed"));
  if (stage === "failed")
    return <Empty icon="image" title={t("session-files-fileview.image_failed")} detail={t("session-files-fileview.image_failed_detail", { type: file.mime || t("session-files-fileview.image"), size: bytes(file.size) })} />;
  // A tiny image (an icon) is drawn bigger, pixel for pixel, so it can be seen.
  const scale = dims ? Math.max(1, Math.min(8, Math.floor(160 / Math.max(dims[0], dims[1])))) : 1;
  return (
    <>
      <div className="flex min-h-8 shrink-0 items-center gap-2 border-b border-line px-3 py-1.5 text-[11.5px] whitespace-nowrap text-ink-3 tabular-nums">
        {dims && (
          <>
            <span>
              {dims[0]} × {dims[1]}
            </span>
            <span>·</span>
          </>
        )}
        <span>{bytes(file.size)}</span>
        <span>·</span>
        <span>{file.mime}</span>
        {stage === "fallback" && <span className="truncate">· {t("session-files-fileview.image_fallback")}</span>}
        {scale > 1 && <span className="ml-auto">{t("session-files-fileview.zoomed", { scale })}</span>}
      </div>
      <div
        className="flex min-h-0 flex-1 items-center justify-center overflow-auto p-6"
        style={{ backgroundImage: "conic-gradient(var(--field) 25%, var(--inset) 0 50%, var(--field) 0 75%, var(--inset) 0)", backgroundSize: "20px 20px" }}
      >
        <button type="button" onClick={() => setBig(true)} aria-label={t("session-files-fileview.view_large")} className="max-h-full max-w-full cursor-zoom-in focus-ring-inset">
          <img
            src={src}
            alt={file.name}
            onLoad={(e) => setDims([e.currentTarget.naturalWidth, e.currentTarget.naturalHeight])}
            onError={failed}
            className="block max-h-full max-w-full shadow-hairline"
            style={dims && scale > 1 ? { width: dims[0] * scale, imageRendering: "pixelated" } : undefined}
          />
        </button>
      </div>
      {big && <ImageViewer images={[viewerImage(file, src, stage === "fallback")]} start={0} onClose={() => setBig(false)} />}
    </>
  );
}

/**
 * What the viewer shows for an image file. On the fallback the picture is the PNG the machine drew (file/thumb), so "Download"
 * saves it as a .png with that type; the caption on top stays the file's own name.
 */
export function viewerImage(file: FileContent, src: string, fallback: boolean): ViewerImage {
  if (!fallback) return { id: file.path, src, mime: file.mime, label: file.name, name: file.name };
  return { id: file.path, src, mime: "image/png", label: file.name, name: `${file.name.replace(/\.[^.]+$/, "") || file.name}.png` };
}

/** A video or an audio file, playing from file/download by Range (or the old base64 when it is all there). */
export function MediaFileView({ mid, cwd, file, kind }: { mid: string; cwd?: string; file: FileContent; kind: "video" | "audio" }) {
  if (!file.stream && file.truncated)
    return <Empty icon="info" title={t("session-files-fileview.hub_too_old_media")} detail={t("session-files-fileview.hub_too_old_media_detail", { size: bytes(file.size) })} />;
  return (
    <>
      <div className="flex min-h-8 shrink-0 items-center gap-2 border-b border-line px-3 py-1.5 text-[11.5px] whitespace-nowrap text-ink-3 tabular-nums">
        <span>{bytes(file.size)}</span>
        <span>·</span>
        <span>{file.mime}</span>
      </div>
      <div className={cx("flex min-h-0 flex-1 items-center justify-center overflow-auto p-6", kind === "video" ? "bg-black/90" : "bg-inset")}>
        {kind === "video" ? <MediaPlayer mid={mid} path={file.path} cwd={cwd} kind="video" className="max-h-full max-w-full" /> : (
          <div className="flex w-full max-w-[560px] flex-col items-center gap-4 rounded-[16px] bg-surface p-6 shadow-hairline">
            <span className="flex size-16 items-center justify-center rounded-full bg-accent-tint text-accent-ink">
              <Icon name="play" size={26} />
            </span>
            <div className="max-w-full truncate text-[14px] font-medium text-ink">{file.name}</div>
            <MediaPlayer mid={mid} path={file.path} cwd={cwd} kind="audio" />
          </div>
        )}
      </div>
    </>
  );
}
