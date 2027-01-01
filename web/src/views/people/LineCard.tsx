import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { t } from "../../i18n";
import { useLightLayer } from "../../lib/back-close";
import { withAddress } from "../../lib/leaving-page";
import { useReactions } from "../../lib/reactions";
import { saidText, type TalkLine } from "../../lib/room-talk";
import type { RoomRow } from "../../lib/types";
import { copyText } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { placeHeld, useEscapeClose } from "../../ui/overlay";
import { ReactionChoices } from "../../ui/ReactionPicker";
import type { HeldLine } from "./ChatRows";

const SelectMessageText = lazyDialog(() => import("../chat/ReplyBar").then((m) => m.SelectMessageText));

interface LineCardProps {
  room: RoomRow;
  target?: HeldLine & { line: TalkLine };
  stage: RefObject<HTMLElement | null>;
  onClose: () => void;
  onReply: (line: TalkLine) => void;
}

/** The card opens under a finger without moving focus away from a live draft. */
export function LineCard({ room, target, stage, onClose, onReply }: LineCardProps) {
  const panel = useRef<HTMLDivElement>(null);
  const [selection, setSelection] = useState("");
  const reactions = useReactions(room, target?.id);
  useEscapeClose(Boolean(target), onClose);
  useLightLayer(Boolean(target), onClose);
  useLayoutEffect(() => {
    if (!target) return;
    const { column, fingerY, line } = target;
    const card = panel.current!, scroll = stage.current!;
    const place = () => {
      if (!column.isConnected) return onClose();
      const size = { width: card.offsetWidth, height: card.offsetHeight };
      const at = placeHeld(column.getBoundingClientRect(), size, scroll.getBoundingClientRect(), fingerY, line.side === room.me);
      card.style.left = `${at.left}px`;
      card.style.top = `${at.top}px`;
      card.style.transformOrigin = at.transformOrigin;
    };
    place();
    const observer = new ResizeObserver(place);
    for (const el of [card, column, scroll]) observer.observe(el);
    scroll.addEventListener("scroll", place);
    return () => {
      observer.disconnect();
      scroll.removeEventListener("scroll", place);
    };
  }, [target, room.me, stage, onClose]);

  if (!target) return <SelectMessageText open={!!selection} onClose={() => setSelection("")} text={selection} />;
  const text = saidText(target.line);
  return (
    <div ref={panel} role="dialog" aria-label={t("chat-messageactions.more")} className="room-card fixed z-50 bg-surface p-1.5 text-ink shadow-overlay"
      onMouseDown={(event) => event.preventDefault()}>
      {text && reactions && <>
        <div className="flex flex-wrap"><ReactionChoices value={reactions} onClose={onClose} /></div>
        <hr className="mx-1.5 my-1 border-line" />
      </>}
      <div className="room-cells flex text-label leading-4">
        <button type="button" onClick={() => { onClose(); onReply(target.line); }}>
          <Icon name="cornerUpLeft" size={16} />{t("rooms.reply_action")}
        </button>
        {text && <>
          <button type="button" onClick={() => { onClose(); void copyText(withAddress(text)); }}>
            <Icon name="copy" size={16} />{t("chat-messageactions.copy")}
          </button>
          <button type="button" onClick={() => { onClose(); setSelection(text); }}>
            <Icon name="read" size={16} />{t("chat-messageactions.select_text")}
          </button>
        </>}
      </div>
    </div>
  );
}
