import { useRef, useState } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { personOf } from "../../lib/rooms";
import { currentSteps, moveOf, useTaskDetail } from "../../lib/room-tasks";
import { stateName } from "../../lib/state-labels";
import type { RoomLine, RoomRow, RoomTaskActor, RoomTaskSummary } from "../../lib/types";
import { Button, Collapse, cx } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { Mark, type MarkState } from "../../ui/WorkMark";
import { setRoomReply } from "./drafts";
import { Exchange } from "./Exchange";
import { cardLook } from "./RoomCard";
import { TaskPageEnd } from "./TaskPageEnd";

type Goal = { room: RoomRow; task: RoomTaskSummary };

function actorName(room: RoomRow, actor: RoomTaskActor) {
  const person = personOf(room, actor.side);
  return (actor.kind === "assistant" ? person?.assistant : person?.name) || stateName("unknown");
}

function Status({ state, mine }: { state: string; mine?: boolean }) {
  const [mark, label]: [MarkState, string] = mine ? ["needs", stateName("needs_you")]
    : state === "open" ? ["not_started", t("rooms-tasks.open")]
    : state === "cancelled" ? ["undone", t("rooms-tasks.cancelled")]
    : state === "withdrawn" ? ["undone", t("rooms-tasks.withdrawn")]
    : cardLook(state === "in_progress" ? "working" : state === "waiting_peer" || state === "waiting_human" ? "waiting" : state);
  return <span className={cx("inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-label font-medium", mine ? "text-attention" : "text-ink-2")}>
    <Mark state={mark} inline calm />{label || stateName("unknown")}
  </span>;
}

const asksMe = ({ room, task }: Goal) => task.next_actor?.kind === "human" && task.next_actor.side === room.me;

function Delivery({ task }: { task: RoomTaskSummary }) {
  const last = clock(task.last_synced_at);
  const failed = task.sync_status === "failed" || task.delivery_error;
  if (!failed && !last && task.sync_status !== "syncing") return null;
  return <span data-task-delivery="" className="mt-1 block text-label text-ink-3">
    {failed ? <span className="mr-2 text-red">{t("rooms-tasks.failed")} {task.delivery_error === "room_task_conflict" && t("rooms-tasks.conflict")}</span>
      : task.sync_status === "syncing" && <span className="mr-2">{t("rooms-tasks.syncing")}</span>}
    {last && t("rooms-tasks.last_sync", { time: last })}
  </span>;
}

/** The same public snapshot in the chat, the list and the open detail. */
export function GoalHeading({ room, task }: Goal) {
  return <span data-goal-heading="" className="block text-(length:--chat-secondary) [overflow-wrap:anywhere]">
    <span className="flex items-baseline justify-between gap-2">
      <span className="min-w-0 text-card-title font-semibold text-ink">{task.title}</span>
      <Status state={task.state} mine={asksMe({ room, task })} />
    </span>
    <span className="mt-1 block whitespace-pre-wrap text-ink-2">
      {task.next_actor ? <>
        <span className="font-medium text-ink">{t("rooms-tasks.next", { actor: actorName(room, task.next_actor) })}</span>
        {" "}{task.next_action}
      </> : task.result}
    </span>
    <Delivery task={task} />
    {task.read_only && <span className="mt-1 block text-meta text-ink-3">{t("rooms-tasks.read_only")}</span>}
  </span>;
}

function StepRows({ room, steps, detail }: { room: RoomRow; steps: RoomTaskSummary["steps"]; detail?: boolean }) {
  if (!steps.length) return null;
  return <ul className="mt-3 space-y-2.5 border-t border-line/70 pt-2.5">
    {steps.map((step) => <li key={step.side + ":" + step.step_id}>
      <div className="flex items-baseline justify-between gap-2 text-meta font-medium text-ink-2">
        <span>{t("rooms-tasks.worker", { name: actorName(room, { side: step.side, kind: "assistant" }) })}</span>
        <Status state={step.state} />
      </div>
      <p data-step-title="" className="text-(length:--chat-secondary) text-ink">{step.public_title}</p>
      {detail && step.side === room.me && step.local_todo_id && <div className="room-private mt-1 flex flex-wrap items-center rounded-control px-2">
        <span className="text-label text-ink-2">{t("rooms.only_you")}</span>
        <Button tone="quiet" className="min-h-11" onClick={() => openTask(step.local_todo_id!)}>{t("rooms-tasks.my_work")}</Button>
      </div>}
    </li>)}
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
    className="w-full min-w-0 rounded-card bg-surface px-3 pt-3 pb-1 shadow-hairline [overflow-wrap:anywhere] sm:px-4 sm:pt-4 sm:pb-2">
    <GoalHeading room={room} task={task} />
    <StepRows room={room} steps={steps} />
    <div className="mt-1 flex flex-wrap items-center justify-between">
      <Button ref={trigger} expanded={open} tone="quiet" className="-ml-2 min-h-11 px-2!" data-goal-timeline=""
        onClick={() => { hold(trigger.current!, open); setOpen(!open); }}>
        <Chevron open={open} from="right" size={13} />
        {t("rooms-tasks.timeline")}
        {extra > 0 && <span className="text-label text-ink-3">{t("rooms-tasks.extra", { count: extra })}</span>}
      </Button>
      <Reply room={room} task={task} />
      {task.exchange_line_id && !task.read_only && <Exchange key={task.exchange_line_id} room={room} line={task.exchange_line_id} state={task} />}
    </div>
    <Collapse open={open} lazy>
      <div className="pb-3"><GoalDetail room={room} id={task.room_task_id} /></div>
    </Collapse>
  </article>;
}
