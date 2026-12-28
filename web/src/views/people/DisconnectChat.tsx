// "Disconnect from Bob?", or for a chat that has ended "Remove this chat?": asked once, as it cannot be undone. It says what
// stays and what ends. `onClose` follows every way out; `onLeft`, before it, only a chat that was left.
import { useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { leaveRoom } from "../../lib/room-talk";
import { Button, Dialog, toast } from "../../ui/atoms";

export function DisconnectChat({ open, room, person, closed, onClose, onLeft }: {
  open: boolean; room: string; person: string; /** It has ended already: this removes it. */ closed: boolean; onClose: () => void; onLeft?: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const go = () => {
    setBusy(true);
    void leaveRoom(room).then(() => { onLeft?.(); onClose(); }, (e) => {
      setBusy(false);
      toast(errorText(e), "error");
    });
  };
  return (
    <Dialog open={open} onClose={() => !busy && onClose()} width={420} title={t(closed ? "rooms-tasks.remove_title" : "rooms-tasks.disconnect_title", { person })}
      footer={<>
        <Button tone="quiet" onClick={onClose} disabled={busy}>{t("common.cancel")}</Button>
        <Button tone="danger" busy={busy} testId="chat-leave-confirm" onClick={go}>{t(closed ? "rooms-tasks.remove_confirm" : "rooms-tasks.disconnect_confirm")}</Button>
      </>}>
      <p className="text-meta leading-relaxed text-ink-2">{t(closed ? "rooms-tasks.remove_body" : "rooms-tasks.disconnect_body", { person })}</p>
    </Dialog>
  );
}
