import { useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { answerLine } from "../../lib/room-talk";
import { Button, toast } from "../../ui/atoms";

export function RoomAnswer({ room, line, resume }: { room: string; line: string; resume?: boolean }) {
  const [busy, setBusy] = useState(false);
  const choose = async (choice: "yes" | "no" | "continue") => {
    setBusy(true);
    try {
      await answerLine(room, line, choice);
    } catch (error) {
      toast(errorText(error), "error");
      setBusy(false);
    }
  };
  return <span data-answer-room={line} className="flex shrink-0 items-center gap-1">
    {resume ? <Button size="sm" tone="quiet" disabled={busy} onClick={() => void choose("continue")}>{t("rooms.continue_calls")}</Button>
      : <>
        <Button size="sm" disabled={busy} onClick={() => void choose("yes")}>{t("rooms.yes")}</Button>
        <Button size="sm" tone="quiet" disabled={busy} onClick={() => void choose("no")}>{t("rooms.no")}</Button>
      </>}
  </span>;
}
