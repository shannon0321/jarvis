import { useRef, useState } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { currentSteps, moveOf, useTaskDetail } from "../../lib/room-tasks";
import { useStore } from "../../lib/store";
import type { RoomLine, RoomRow, RoomTaskSummary } from "../../lib/types";
import { Button, Collapse } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { setRoomReply } from "./drafts";
import { Exchange } from "./Exchange";
import { actorName, asksMe, Participant, Status, type Goal } from "./GoalParts";
import { TaskPageEnd } from "./TaskPageEnd";

function Delivery({ room, task }: Goal) {
  const reconnecting = useStore((s) => s.conn === "offline" || s.link.nextTry > 0);
  const failed = task.sync_status === "failed" || task.delivery_error;
  // A pending snapshot during normal publication isn't a connection problem.
  if (!failed && !reconnecting && !room.away_since && !room.people.some((p) => !p.left && p.away)) return null;
  const last = clock(task.last_synced_at);
  return <span data-task-delivery="" className="mt-2 flex flex-wrap items-center gap-x-2 text-label text-ink-3">
    {failed ? <span className="text-red">{t("rooms-tasks.failed")} {task.delivery_error === "room_task_conflict" && t("rooms-tasks.conflict")}</span>
      : t(task.sync_status === "syncing" ? "rooms-tasks.syncing" : "rooms.row_offline")}
    {last && t("rooms-tasks.last_sync", { time: last })}
  </span>;
}

function GoalHeading({ room, task }: Goal) {
  return <div data-goal-heading="" className="mb-3 [overflow-wrap:anywhere]">
    <div className="flex items-start justify-between gap-3">
      <h3 className="min-w-0 text-section leading-snug font-semibold text-ink">{task.title}</h3>
      <span className="inline-flex shrink-0 rounded-full bg-inset px-2 py-1">
        <Status state={task.state} mine={asksMe({ room, task })} />
      </span>
    </div>
    <p className="mt-1.5 text-(length:--chat-secondary) leading-relaxed whitespace-pre-wrap text-ink-2">
      {task.next_actor ? <>
        <span className="font-medium text-ink">{t("rooms-tasks.next", { actor: actorName(room, task.next_actor) })}</span>
        {task.next_action && <><Icon name="arrowRight" size={13} className="mx-1.5 inline-block align-middle text-ink-3" />{task.next_action}</>}
      </> : task.result}
    </p>
    <Delivery room={room} task={task} />
    {task.read_only && <span className="mt-1 block text-meta text-ink-3">{t("rooms-tasks.read_only")}</span>}
  </div>;
}

function StepRows({ room, steps, detail }: { room: RoomRow; steps: RoomTaskSummary["steps"]; detail?: boolean }) {
  if (!steps.length) return null;
  return <ul className="@container mt-3 space-y-3 border-t border-line/70 py-3">
    {steps.map((step) => {
      const actor = { side: step.side, kind: "assistant" } as const;
      const local = detail && step.side === room.me && step.local_todo_id;
      return <li key={step.side + ":" + step.step_id} className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 @md:grid-cols-[minmax(0,8rem)_1fr_auto]">
        <span className="flex min-w-0 items-center gap-2 text-meta font-medium text-ink">
          <Participant room={room} actor={actor} size={22} />
          {actorName(room, actor)}
        </span>
        <p data-step-title="" className="col-span-full row-start-2 text-(length:--chat-secondary) text-ink-2 @md:col-span-1 @md:col-start-2 @md:row-start-1">{step.public_title}</p>
        <span className="justify-self-end"><Status state={step.state} /></span>
        {local && <div className="room-private col-span-full mt-1 flex flex-wrap items-center gap-2 rounded-control px-2">
          <span className="text-label text-ink-2">{t("rooms.only_you")}</span>
          <Button tone="quiet" className="min-h-11" onClick={() => openTask(local)}>{t("rooms-tasks.my_work")}</Button>
        </div>}
      </li>;
    })}
  </ul>;
}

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

function Reply({ room, task, onReply }: Goal & { onReply?: () => void }) {
  if (!asksMe({ room, task }) || task.read_only || room.state !== "open" || !room.tasks_ready) return null;
  return <Button tone="quiet" className="min-h-11 min-w-11" icon="cornerUpLeft" onClick={() => {
    setRoomReply(room.id, { id: task.room_task_id, name: task.title, text: task.next_action ?? "", task: task.room_task_id });
    onReply?.();
  }}>{t("rooms.reply_action")}</Button>;
}

export function GoalDetail({ room, id, onReply }: { room: RoomRow; id: string; onReply?: () => void }) {
  const read = useTaskDetail(room, id);
  const page = read.page;
  return <div data-goal-detail="" className="space-y-3 text-(length:--chat-secondary) text-ink [overflow-wrap:anywhere]">
    {page && <>
      {onReply && <>
        <GoalHeading room={room} task={page.task} />
        <Reply room={room} task={page.task} onReply={onReply} />
        {page.task.exchange_line_id && !page.task.read_only && <Exchange key={page.task.exchange_line_id} room={room} line={page.task.exchange_line_id} state={page.task} />}
      </>}
      <div className="border-t border-line pt-3">
        <h4 className="text-meta font-medium text-ink-2">{t("rooms-tasks.goal")}</h4>
        <p>{page.task.goal}</p>
        <h4 className="mt-2 text-meta font-medium text-ink-2">{t("rooms-tasks.acceptance")}</h4>
        <p>{page.task.acceptance}</p>
      </div>
      <StepRows room={room} steps={page.task.steps} detail />
      <ol className="space-y-3 border-t border-line pt-3">
        {page.history.map((line) => <EventRow key={line.id} room={room} line={line} />)}
      </ol>
    </>}
    <TaskPageEnd {...read} />
  </div>;
}

export function SharedGoal({ room, task, hold }: Goal & { hold: (row: Element, closing: boolean) => void }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const steps = currentSteps(task);
  const extra = task.steps.length - steps.length;
  return <article data-room-task={task.room_task_id} data-line={task.room_task_id} aria-label={task.title}
    className="@container/goal w-full min-w-0 rounded-card bg-surface px-3 pt-3 shadow-hairline [overflow-wrap:anywhere] sm:px-4 sm:pt-4">
    <GoalHeading room={room} task={task} />
    <StepRows room={room} steps={steps} />
    <div className="flex flex-wrap items-center justify-between gap-x-2 border-t border-line/70">
      <Button ref={trigger} expanded={open} tone="quiet" className="min-h-11 px-1! text-ink-2" data-goal-timeline=""
        onClick={() => { hold(trigger.current!, open); setOpen(!open); }}>
        <Chevron open={open} from="right" size={13} />
        {t("rooms-tasks.timeline")}
        {extra > 0 && <span className="ml-1 rounded-chip bg-inset px-1.5 py-0.5 text-label font-normal text-ink-2">{t("rooms-tasks.extra", { count: extra })}</span>}
      </Button>
      <Reply room={room} task={task} />
      {task.exchange_line_id && !task.read_only && <Exchange key={task.exchange_line_id} room={room} line={task.exchange_line_id} state={task} />}
    </div>
    <Collapse open={open} lazy>
      <div className="pb-3"><GoalDetail room={room} id={task.room_task_id} /></div>
    </Collapse>
  </article>;
}
