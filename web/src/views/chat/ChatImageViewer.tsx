import { useState } from "react";
import { t } from "../../i18n";
import { imageURL } from "../../lib/api";
import { sendDraft, type DraftImage } from "../../lib/drafts";
import type { EditedImage } from "../../lib/image-edit";
import { toast } from "../../lib/toast";
import type { Item } from "../../lib/types";
import { ImageViewer, type ViewerImage } from "../../ui/ImageViewer";
import { useChatActions } from "./chat-actions";

function viewerImage({ item, name }: { item: Item; name?: string }, mid: string, sid: string): ViewerImage {
  const src = item.image?.data ? `data:${item.image.mime};base64,${item.image.data}` : imageURL(mid, sid, item.id);
  return { id: item.id, src, mime: item.image?.mime, label: name, name };
}

/** The viewer for a picture in the chat: the whole conversation's images when it is among them, else just this one. */
export function ChatImageViewer({ item, name, mid, sid, onClose }: { item: Item; name?: string; mid: string; sid: string; onClose: () => void }) {
  const chat = useChatActions();
  const [{ images, index }] = useState(() => {
    const all = chat?.images() ?? [];
    const at = all.findIndex((i) => i.item.id === item.id);
    return at >= 0 ? { images: all.map((i) => viewerImage(i, mid, sid)), index: at } : { images: [viewerImage({ item, name }, mid, sid)], index: 0 };
  });
  const attach = chat?.canCompose
    ? (img: DraftImage, edited?: EditedImage) => {
        if (!sendDraft(chat.draftKey, { type: "image", image: img, edited })) {
          toast(t("chat-imageviewer.no_composer"), "error");
          return false;
        }
        toast(t("chat-imageviewer.attached"), "ok");
        return true;
      }
    : undefined;
  return <ImageViewer images={images} start={index} onClose={onClose} attach={attach} />;
}
