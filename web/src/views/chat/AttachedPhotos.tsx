// Photos that came with one of your messages as `<attached_images>` paths (iOS AttachedImages, Android AttachedPhotos):
// the phone, this composer or Codex's local_image put them on the session's machine, the message carries where. A row
// of square thumbnails on your side above the bubble (file/thumb; the file itself when the machine draws none); a
// click opens them in the image viewer, whole.
import { useState } from "react";
import { fileDownloadURL, fileThumbURL } from "../../lib/api";
import { usePictureFaults } from "../../lib/picture-faults";
import { getSession } from "../../lib/store";
import type { ViewerImage } from "../../ui/ImageViewer";
import { ImageViewer } from "../../ui/LazyImageViewer";
import { t } from "../../i18n";
import { Picture, UnreadPicture } from "./Picture";

/** The side of a thumbnail: the same as an image item's in the bubble (Thumb size 96). */
const SIDE = 96;

export function AttachedPhotos({ paths, mid, sid }: { paths: string[]; mid: string; sid: string }) {
  const [open, setOpen] = useState<{ images: ViewerImage[]; start: number } | null>(null);
  const faults = usePictureFaults();
  if (!paths.length) return null;
  const cwd = getSession(mid, sid)?.cwd;
  const photos = paths.map((path) => ({ id: path, src: fileDownloadURL(mid, path, cwd, { inline: true }) }));
  const shown = photos.filter(({ src }) => !faults.has(src));
  return (
    <div className="flex flex-wrap justify-end gap-1.5" data-attached-photos>
      {photos.map((photo) => {
        const fault = faults.get(photo.src);
        if (fault) return <UnreadPicture key={photo.id} src={photo.src} fault={fault} />;
        return (
          <button
            key={photo.id}
            type="button"
            onClick={() => setOpen({ images: shown, start: shown.indexOf(photo) })}
            title={photo.id}
            aria-label={t("chat-attachedphotos.photo", { n: photos.indexOf(photo) + 1 })}
            className="block shrink-0 overflow-hidden rounded-[10px] bg-field shadow-hairline transition-transform duration-150 active:scale-[0.98] motion-reduce:transition-none"
            style={{ width: SIDE, height: SIDE }}
          >
            <Picture src={photo.src} small={fileThumbURL(mid, photo.id, cwd, 256)} />
          </button>
        );
      })}
      {open && <ImageViewer {...open} onClose={() => setOpen(null)} />}
    </div>
  );
}
