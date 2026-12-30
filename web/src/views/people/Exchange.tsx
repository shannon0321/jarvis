import { useState } from "react";
import { t } from "../../i18n";
import { answerLine } from "../../lib/room-talk";
import { taskError } from "../../lib/room-tasks";
import type { RoomLine, RoomRow } from "../../lib/types";
import { Button } from "../../ui/atoms";

/** Only the local Manager identifies a call and confirms the stop. */
export function Exchange({ room, line, state }: {
  room: RoomRow; line: string; state: Pick<RoomLine, "exchange_repeated" | "exchange_stopped">;
}) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  if (!room.tasks_ready || room.state !== "open") return null;
  const stopped = state.exchange_stopped;
  const change = async () => {
    setBusy(true);
    setFailure("");
    try {
      await answerLine(room.id, line, stopped ? "resume_exchange" : "stop_exchange");
    } catch (e) {
      setFailure(taskError(e));
    } finally {
      setBusy(false);
    }
  };
  return <div data-exchange={line} className="flex flex-wrap items-center gap-x-2 text-meta text-ink-2">
    {stopped ? t("rooms-tasks.stopped") : state.exchange_repeated && t("rooms-tasks.repeated")}
    <Button tone="quiet" busy={busy} className="min-h-11 min-w-11" onClick={change}>
      {t(stopped ? "rooms-tasks.undo" : "rooms-tasks.stop")}
    </Button>
    {failure && <span role="alert" className="text-red [overflow-wrap:anywhere]">{failure}</span>}
  </div>;
}
