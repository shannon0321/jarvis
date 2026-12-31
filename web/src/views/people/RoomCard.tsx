// A short public title and state. Only a local task or a shared goal has a destination.
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { goalResult, useTaskUnread } from "../../lib/task-seen";
import type { Goal } from "./GoalParts";
import { stateName } from "../../lib/state-labels";
import { cx } from "../../ui/atoms";
import { Mark, type MarkState } from "../../ui/WorkMark";

export function cardLook(state: string, needsYou = false): [MarkState, string] {
  if (needsYou) return ["needs", stateName("needs_you")];
  switch (state) {
    case "working": case "in_progress": return ["live", stateName("working")];
    case "waiting": case "waiting_peer": case "waiting_human": return ["waits", stateName("waiting")];
    case "done": return ["done", stateName("done")];
    case "blocked": return ["failed", t("rooms.card_blocked")];
    case "open": return ["not_started", t("rooms-tasks.open")];
    case "cancelled": return ["undone", t("rooms-tasks.cancelled")];
    case "withdrawn": return ["undone", t("rooms-tasks.withdrawn")];
    default: return ["unknown", ""];
  }
}

export function GoalResult({ room, task, inline }: Goal & { inline?: boolean }) {
  return <Mark state={useTaskUnread(goalResult(room.id, task)) ? "unread" : "done"} inline={inline} />;
}

export function RoomCard({ title, state, task, onOpen, className, goal, needsYou }: {
  title: string; state: string; task?: string; onOpen?: () => void; className?: string; goal?: Goal; needsYou?: boolean;
}) {
  const [mark, word] = cardLook(state, needsYou);
  const inside = <>
    {goal && mark === "done" ? <GoalResult {...goal} inline /> : <Mark task={task} state={mark} inline calm={!!goal} />}
    <span lang={hanLang(title)} className={cx("min-w-0 flex-1 leading-snug font-medium text-ink", goal ? "truncate" : "line-clamp-2 [overflow-wrap:anywhere]")}>{title}</span>
    {word && <span className={cx("shrink-0 whitespace-nowrap text-label", needsYou ? "text-attention" : state === "blocked" ? "text-red" : "text-ink-3")}>{word}</span>}
  </>;
  const sheet = cx("flex max-w-full min-w-0 items-center gap-2 rounded-card bg-surface px-3 py-2 text-left text-meta shadow-hairline sm:rounded-[14px] sm:pr-3.5", className);
  return onOpen
    ? <button type="button" data-task-card={state} data-room-task={goal?.task.room_task_id} data-line={goal?.task.room_task_id} title={goal ? title : t("rooms.open_task")} onClick={onOpen}
        className={cx(sheet, "touch-hit transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover")}>{inside}</button>
    : <span data-task-card={state} className={sheet}>{inside}</span>;
}
