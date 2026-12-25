// A picture in the chat, wherever it stands (the strip of a turn, the call that read it, a message of yours), and the
// line that takes its place when it cannot be read.
import { useState } from "react";
import { t } from "../../i18n";
import { pictureFailed, retryPicture, type PictureFault } from "../../lib/picture-faults";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

/** Fills its box, whose ground is all there is to see until the picture has come. `small`: a thumbnail of it; where its
 *  computer draws none, the picture itself. */
export function Picture({ src, small = src, className }: { src: string; small?: string; className?: string }) {
  const [tried, setTried] = useState(small);
  return (
    <img
      key={tried}
      src={tried}
      alt=""
      loading="lazy"
      decoding="async"
      className={cx("size-full object-cover", className)}
      onError={(e) => {
        e.currentTarget.style.visibility = "hidden"; // never the browser's own mark of a broken picture
        if (tried === src) void pictureFailed(src);
        else setTried(src);
      }}
    />
  );
}

/** Which picture it was and why it is not there, in one line, with Retry where that can help: a file that is gone stays gone.
 *  No tile: nothing looks as if it could be opened. */
export function UnreadPicture({ src, name, fault }: { src: string; name?: string; fault: PictureFault }) {
  return (
    <div className="flex min-h-7 max-w-full min-w-0 items-center gap-2 text-meta text-ink-2" data-unread-picture={fault.why}>
      <Icon name="image" size={14} className="shrink-0 text-ink-3" />
      <span className="min-w-0 truncate" title={name}>{name ?? t("chat-picture.picture")}</span>
      <span className="shrink-0 text-ink-3">{t(fault.why === "gone" ? "chat-picture.gone" : "chat-picture.unreadable")}</span>
      {fault.why === "unreadable" && <Button tone="quiet" size="sm" icon="retry" busy={fault.asking} onClick={() => void retryPicture(src)}>{t("chat-picture.retry")}</Button>}
    </div>
  );
}
