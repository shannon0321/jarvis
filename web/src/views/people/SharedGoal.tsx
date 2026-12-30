import { currentSteps } from "../../lib/room-tasks";
import { GoalHeading, StepRows, type Goal } from "./GoalParts";

export function SharedGoal({ room, task }: Goal) {
  return <article data-room-task={task.room_task_id} data-line={task.room_task_id} aria-label={task.title}
    className="w-full min-w-0 rounded-card bg-surface p-3 shadow-hairline [overflow-wrap:anywhere] sm:p-4">
    <GoalHeading room={room} task={task} />
    <StepRows room={room} steps={currentSteps(task)} />
  </article>;
}
