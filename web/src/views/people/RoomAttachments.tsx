import { useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { bytes } from "../../lib/format";
import { roomAttachment, saidText, type TalkLine } from "../../lib/room-talk";
import type { RoomAttachment } from "../../lib/types";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { cx, Spinner, toast } from "../../ui/atoms";
import { ImageViewer } from "../../ui/LazyImageViewer";
import { FileCardButton } from "../chat/FileCards";

interface FileProps { room: string; line: string; index: number; file: RoomAttachment }

function Download({ room, line, index, file }: FileProps) {
  const download = async () => {
    try {
      const blob = await roomAttachment(room, line, index);
      const link = document.createElement("a");
      link.href = URL.createObjectURL(blob);
      link.download = file.name;
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 1000);
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  return <FileCardButton name={file.name} meta={bytes(file.size)} title={t("rooms.download_file", { name: file.name })}
    download onClick={() => void download()} />;
}

/** Only visible images need the authenticated read. The viewer shares the thumbnail's local URL. */
function Photo(props: FileProps) {
  const { room, line, index, file } = props;
  const target = useRef<HTMLDivElement>(null);
  const [src, setSrc] = useState<string>();
  const [failed, setFailed] = useState(false);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    let url: string | undefined;
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) return;
      observer.disconnect();
      void roomAttachment(room, line, index, true, controller.signal).then((blob) => {
        if (controller.signal.aborted) return;
        url = URL.createObjectURL(blob);
        setSrc(url);
      }, () => { if (!controller.signal.aborted) setFailed(true); });
    });
    observer.observe(target.current!);
    return () => {
      observer.disconnect();
      controller.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [room, line, index]);
  if (failed) return <Download {...props} />;
  return (
    <div ref={target} className="max-w-full">
      {src ? (
        <button type="button" className="touch-hit flex max-w-full cursor-zoom-in rounded-card" onClick={() => setOpen(true)}>
          <img src={src} alt={file.name} className="max-h-56 max-w-full rounded-card object-contain" onError={() => setFailed(true)} />
        </button>
      ) : <div className="grid h-24 w-40 max-w-full place-items-center rounded-card bg-field"><Spinner /></div>}
      {open && src && <ImageViewer images={[{ id: src, src, name: file.name, label: file.name, mime: file.mime }]} start={0} onClose={() => setOpen(false)} />}
    </div>
  );
}

export function RoomAttachments({ room, line }: { room: string; line: TalkLine }) {
  const files = line.body.attachments;
  const local = line.sending?.files;
  if (!files?.length && !local) return null;
  return (
    <div data-unsaved={local && ""} className={cx("flex min-w-0 max-w-full flex-col items-start gap-1.5", saidText(line) && "mt-1.5")}>
      {local && <AttachmentTray attachments={local.map((file, index) => ({ id: String(index), name: file.name, local: file }))} />}
      {files?.map((file, index) => {
        const Item = file.mime.startsWith("image/") ? Photo : Download;
        return <Item key={index} room={room} line={line.id} index={index} file={file} />;
      })}
    </div>
  );
}
