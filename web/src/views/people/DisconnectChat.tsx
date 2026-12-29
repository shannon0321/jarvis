// "Disconnect from Bob?", "Leave this group?", or for a chat that has ended "Remove this chat?": asked once, as it cannot be
// undone. It says what stays and what ends: a group ends for everybody when the one who started it leaves. `onClose` follows
// every way out; `onLeft`, before it, only a chat that was left.
import { useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { leaveRoom } from "../../lib/room-talk";
import { isGroup, useRoom } from "../../lib/rooms";
import { Button, Dialog, toast } from "../../ui/atoms";

export function DisconnectChat({ open, room: id, person, closed, onClose, onLeft }: {
  open: boolean; room: string; /** Whom a chat of two is with. */ person?: string; /** It has ended already: this removes it. */ closed: boolean; onClose: () => void; onLeft?: () => void;
}) {
  const [busy, setBusy] = useState(false);
  // what it asks does not change while the server takes the chat away
  const { room: now } = useRoom(id), kept = useRef(now);
  kept.current = now ?? kept.current;
  const room = kept.current, group = room && isGroup(room), hosting = group && room.host === room.me;
  const go = () => {
    setBusy(true);
    void leaveRoom(id).then(() => { onLeft?.(); onClose(); }, (e) => {
      setBusy(false);
      toast(errorText(e), "error");
    });
  };
  const title = closed ? t("rooms-tasks.remove_title") : group ? t("rooms-tasks.leave_group_title", { group: room.name! }) : t("rooms-tasks.disconnect_title", { person: person! });
  const body = closed ? group ? t("rooms-tasks.remove_group_body") : t("rooms-tasks.remove_body", { person: person! })
    : group ? t(hosting ? "rooms-tasks.end_group_body" : "rooms-tasks.leave_group_body") : t("rooms-tasks.disconnect_body", { person: person! });
  return (
    <Dialog open={open} onClose={() => !busy && onClose()} width={420} title={title}
      footer={<>
        <Button tone="quiet" onClick={onClose} disabled={busy}>{t("common.cancel")}</Button>
        <Button tone="danger" busy={busy} testId="chat-leave-confirm" onClick={go}>
          {t(closed ? "rooms-tasks.remove_confirm" : group ? hosting ? "rooms-tasks.end_group_confirm" : "rooms-tasks.leave_group_confirm" : "rooms-tasks.disconnect_confirm")}
        </Button>
      </>}>
      <p className="text-meta leading-relaxed text-ink-2">{body}</p>
    </Dialog>
  );
}
