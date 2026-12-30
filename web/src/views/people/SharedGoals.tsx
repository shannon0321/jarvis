import { useState } from "react";
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import { activeCount, useTaskList, waiting, type TaskFilter } from "../../lib/room-tasks";
import { stateName } from "../../lib/state-labels";
import type { RoomRow } from "../../lib/types";
import { UnderlineTabs } from "../../ui/UnderlineTabs";
import { GoalHeading } from "./SharedGoal";
import { TaskPageEnd } from "./TaskPageEnd";

export function SharedGoals({ room }: { room: RoomRow }) {
  const [filter, choose] = useState<TaskFilter>("active");
  const read = useTaskList(room, filter);
  // A downgraded room still has history. Only an older Manager lacks the owner read route.
  if (read.unsupported) return null;
  const page = read.page;
  const waits = page?.complete && filter !== "recent" ? page.tasks.filter(waiting).length : undefined;
  return <section data-shared-goals="" className="mb-4">
    <UnderlineTabs<TaskFilter> ariaLabel={t("rooms-tasks.tasks_in_chat")} className="mx-2 [&_button]:min-h-11 [&_button]:min-w-11 [&_button]:focus-ring-inset"
      items={[
        { key: "active", label: t("rooms-tasks.active"), count: activeCount(room) },
        { key: "waiting", label: stateName("waiting"), count: waits },
        { key: "recent", label: t("rooms-tasks.recent") },
      ]} value={filter} onChange={choose} />
    <ul className="mt-2 space-y-1">
      {page?.tasks.map((task) => <li key={task.room_task_id}>
        <button type="button" data-rail-stop="" data-shared-goal={task.room_task_id}
          className="block min-h-11 w-full rounded-control px-3 py-2 text-left hover:bg-hover focus-visible:bg-hover"
          onClick={() => openChatBeside(room.id, "tasks", task.room_task_id)}>
          <GoalHeading room={room} task={task} />
        </button>
      </li>)}
    </ul>
    {page?.complete && !page.tasks.length && <p className="px-3 py-2 text-meta text-ink-3">{t("rooms-tasks.empty")}</p>}
    <TaskPageEnd {...read} />
  </section>;
}
