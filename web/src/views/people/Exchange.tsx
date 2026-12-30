import { useState } from "react";
import { t } from "../../i18n";
import { answerLine } from "../../lib/room-talk";
import { taskError } from "../../lib/room-tasks";
import type { RoomLine, RoomRow } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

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
  return <div data-exchange={line} className="flex flex-wrap items-center justify-between gap-x-3 text-label text-ink-3 @max-md/goal:w-full @max-md/goal:border-t @max-md/goal:border-line/60">
    {(stopped || state.exchange_repeated) && <span className="inline-flex items-center gap-1.5">
      <Icon name={stopped ? "pause" : "rotateLeft"} size={13} />
      {t(stopped ? "rooms-tasks.stopped" : "rooms-tasks.repeated")}
    </span>}
    <Button tone="quiet" busy={busy} icon={stopped ? "undo" : "stop"} className="ml-auto min-h-11 min-w-11 px-2! text-label!" onClick={change}>
      {t(stopped ? "rooms-tasks.undo" : "rooms-tasks.stop")}
    </Button>
    {failure && <span role="alert" className="text-red [overflow-wrap:anywhere]">{failure}</span>}
  </div>;
}
