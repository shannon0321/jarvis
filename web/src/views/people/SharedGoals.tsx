import { useState } from "react";
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import { activeCount, useTaskList } from "../../lib/room-tasks";
import type { RoomRow, RoomTaskSummary } from "../../lib/types";
import { Collapse } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { Mark, Row, Zone } from "../cockpit/Row";
import { actorName, asksMe, goalLook, Participant } from "./GoalParts";
import { TaskPageEnd } from "./TaskPageEnd";

export function SharedGoals({ room }: { room: RoomRow }) {
  const active = useTaskList(room, "active");
  const recent = useTaskList(room, "recent");
  const [expanded, setExpanded] = useState(false);
  const tasks = active.page?.tasks ?? [], finished = recent.page?.tasks ?? [];
  const row = (task: RoomTaskSummary) => {
    const [mark, label] = goalLook(task.state, asksMe({ room, task }));
    const actor = task.next_actor;
    const next = actor ? [actorName(room, actor), task.next_action].filter(Boolean).join(" · ") : task.result;
    return <li key={task.room_task_id} data-shared-goal={task.room_task_id}>
      <Row mark={<Mark calm state={mark} />} title={task.title} tip={next} end={label} warn={mark === "needs"} faint={!actor}
        onOpen={() => openChatBeside(room.id, "tasks", task.room_task_id)}
        branch={next && <span className="ck-holder ck-wait pointer-events-none">
          {actor && <Participant room={room} actor={actor} size={15} />}
          <span className="min-w-0 truncate">{next}</span>
        </span>} />
    </li>;
  };
  // Capability gates writes. An older Manager may lack the owner reads altogether.
  if (active.unsupported || !tasks.length && !finished.length && !active.error && !recent.error) return null;
  return <div data-shared-goals="" className="[&_button]:min-h-11">
    <Zone id="shared" title={t("rooms-tasks.shared")} ground rows={tasks} total={activeCount(room)}
      pinnedCount={tasks.findLastIndex((task) => asksMe({ room, task })) + 1} render={row} />
    {!active.loading && <TaskPageEnd {...active} />}
    {finished.length > 0 && <>
      <button type="button" data-finished-goals="" data-rail-stop="" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}
        className="mt-1 flex min-h-11 w-full items-center gap-1.5 rounded-control px-2.5 text-label font-medium text-ink-3 hover:bg-hover hover:text-ink">
        <Chevron open={expanded} size={12} />{t("rooms-tasks.finished")}
        {recent.page?.complete && <span className="font-normal tabular-nums">{finished.length}</span>}
      </button>
      <Collapse open={expanded} lazy>
        <ul>{finished.map(row)}</ul>
        <TaskPageEnd {...recent} />
      </Collapse>
    </>}
    {!finished.length && recent.error && !recent.unsupported && <TaskPageEnd {...recent} />}
  </div>;
}
