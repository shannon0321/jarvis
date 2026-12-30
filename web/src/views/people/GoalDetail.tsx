import { useRef } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { leaveColumn } from "../../lib/panel";
import { goalResult, useTaskSeen } from "../../lib/task-seen";
import { moveOf, useTaskDetail } from "../../lib/room-tasks";
import type { RoomLine, RoomRow } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { setRoomReply } from "./drafts";
import { Exchange } from "./Exchange";
import { actorName, asksMe, GoalHeading, Status, GoalSteps, type Goal } from "./GoalParts";
import { TaskPageEnd } from "./TaskPageEnd";

function EventRow({ room, line }: { room: RoomRow; line: RoomLine }) {
  const move = moveOf(line);
  const author = actorName(room, { side: line.side, kind: line.assistant ? "assistant" : "human" });
  const text = move?.text ?? (line.kind === "said" && typeof line.body.text === "string" ? line.body.text : undefined);
  return <li className="space-y-0.5">
    <div className="flex flex-wrap items-baseline gap-x-2 text-meta text-ink-2">
      <span className="font-medium">{author}{move?.to && t("rooms-tasks.to", { name: actorName(room, move.to) })}</span>
      {move?.step && <Status state={move.step.state} />}
      <time dateTime={line.at} className="ml-auto text-label tabular-nums text-ink-3">{clock(line.at)}</time>
    </div>
    <p className="whitespace-pre-wrap">{move?.step?.public_title ?? text ?? t("rooms-tasks.unavailable")}</p>
    {move?.links?.map((link) => <a key={link.url} href={link.url} target="_blank" rel="noopener noreferrer"
      className="flex min-h-11 min-w-11 items-center rounded-control font-medium underline underline-offset-2">{link.label}</a>)}
  </li>;
}

function Reply({ room, task }: Goal) {
  if (!asksMe({ room, task }) || task.read_only || room.state !== "open" || !room.tasks_ready) return null;
  return <Button tone="quiet" className="min-h-11 min-w-11" icon="cornerUpLeft" onClick={() => {
    setRoomReply(room.id, { id: task.room_task_id, name: task.title, text: task.next_action ?? "", task: task.room_task_id });
    leaveColumn();
  }}>{t("rooms.reply_action")}</Button>;
}

export function GoalDetail({ room, id }: { room: RoomRow; id: string }) {
  const read = useTaskDetail(room, id);
  const page = read.page;
  const detail = useRef<HTMLDivElement>(null);
  useTaskSeen(goalResult(room.id, page?.task), detail);
  return <div ref={detail} data-goal-detail="" className="space-y-3 text-(length:--chat-secondary) text-ink [overflow-wrap:anywhere]">
    {page && <>
      <GoalHeading room={room} task={page.task} />
      {page.task.result && <p className="whitespace-pre-wrap">{page.task.result}</p>}
      {page.task.read_only && <p className="text-meta text-ink-3">{t("rooms-tasks.read_only")}</p>}
      <Reply room={room} task={page.task} />
      <Exchange key={page.task.exchange_line_id} room={room} task={page.task} />
      <div className="border-t border-line pt-3">
        <h4 className="text-meta font-medium text-ink-2">{t("rooms-tasks.goal")}</h4>
        <p>{page.task.goal}</p>
        <h4 className="mt-2 text-meta font-medium text-ink-2">{t("rooms-tasks.acceptance")}</h4>
        <p>{page.task.acceptance}</p>
      </div>
      <GoalSteps room={room} task={page.task} detail />
      <ol className="space-y-3 border-t border-line pt-3">
        {page.history.map((line) => <EventRow key={line.id} room={room} line={line} />)}
      </ol>
    </>}
    <TaskPageEnd {...read} />
  </div>;
}
