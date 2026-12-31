import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { personOf } from "../../lib/rooms";
import { stateName } from "../../lib/state-labels";
import type { RoomRow, RoomTaskActor, RoomTaskSummary } from "../../lib/types";
import { useStore } from "../../lib/store";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Mark } from "../../ui/WorkMark";
import { RoomAvatar, RoomFace } from "./parts";
import { cardLook } from "./RoomCard";

export type Goal = { room: RoomRow; task: RoomTaskSummary };

export const asksMe = ({ room, task }: Goal) => task.next_actor?.kind === "human" && task.next_actor.side === room.me;

export function actorName(room: RoomRow, actor: RoomTaskActor) {
  const person = personOf(room, actor.side);
  return (actor.kind === "assistant" ? person?.assistant : person?.name) || stateName("unknown");
}

function Participant({ room, actor, size }: { room: RoomRow; actor: RoomTaskActor; size: number }) {
  const person = personOf(room, actor.side);
  if (!person) return null;
  const Face = actor.kind === "assistant" ? RoomFace : RoomAvatar;
  return <Face room={room.id} person={person} size={size} />;
}

export function Status({ state, mine }: { state: string; mine?: boolean }) {
  const [mark, label] = cardLook(state, mine);
  return <span className={cx("inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-label font-medium", mine ? "text-attention" : "text-ink-2")}>
    <Mark state={mark} inline calm />{label || stateName("unknown")}
  </span>;
}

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

function NextAction({ room, task }: Goal) {
  if (!task.next_actor) return null;
  return <span data-next-action="" className="block whitespace-pre-wrap [overflow-wrap:anywhere]">
    <span className="font-medium text-ink">{t("rooms-tasks.next", { actor: actorName(room, task.next_actor) })}</span>
    {task.next_action && <><Icon name="arrowRight" size={13} className="mx-1.5 inline-block align-middle text-ink-3" />{task.next_action}</>}
  </span>;
}

export function GoalHeading({ room, task }: Goal) {
  return <div className="[overflow-wrap:anywhere]">
    <div className="flex items-start justify-between gap-3">
      <h3 lang={hanLang(task.title)} className="min-w-0 text-section leading-snug font-semibold text-ink">{task.title}</h3>
      <span className="inline-flex shrink-0 rounded-full bg-inset px-2 py-1">
        <Status state={task.state} mine={asksMe({ room, task })} />
      </span>
    </div>
    {task.next_actor && <div className="mt-1.5 text-(length:--chat-secondary) leading-relaxed text-ink-2">
      <NextAction room={room} task={task} />
    </div>}
    <Delivery room={room} task={task} />
  </div>;
}

function Branch({ room, actor, text, state, local }: {
  room: RoomRow; actor: RoomTaskActor; text: string; state?: string; local?: string;
}) {
  const name = actorName(room, actor);
  return <li className="relative grid min-w-0 grid-cols-[auto_1fr_auto] items-center gap-x-2 gap-y-1 py-1.5 text-meta sm:gap-x-1.5 text-ink-2 [overflow-wrap:anywhere]">
    <span className="flex" title={name}><Participant room={room} actor={actor} size={18} /></span>
    <span className="font-medium sm:sr-only">{name}</span>
    <span lang={hanLang(text)} data-step-title="" className="col-span-full row-start-2 text-(length:--chat-secondary) sm:col-span-1 sm:col-start-2 sm:row-start-1 sm:text-meta">{text}</span>
    {state && <span className="col-start-3 row-start-1"><Status state={state} /></span>}
    {local && <div className="room-private col-span-full flex flex-wrap items-center gap-2 rounded-control px-2">
      <span className="text-label text-ink-2">{t("rooms.only_you")}</span>
      <Button tone="quiet" className="min-h-11" onClick={() => openTask(local)}>{t("rooms-tasks.my_work")}</Button>
    </div>}
  </li>;
}

/** Published steps do not determine who holds the next move. */
export function GoalSteps({ room, task, detail }: Goal & { detail?: boolean }) {
  const actor = task.next_actor;
  const request = !detail && actor && task.next_action;
  if (!task.steps.length && !request) return null;
  return <>
    {!detail && task.steps.length > 0 && <div className="-mt-1 pr-2 pb-2 pl-6 text-label text-ink-2 sm:pl-9">
      <NextAction room={room} task={task} />
    </div>}
    <ul data-task-tree="" className={cx("min-w-0", !detail && "room-branches -mt-1 pb-2 pl-6 pr-2 sm:pl-9 sm:pr-2.5")}>
      {!task.steps.length && actor && request && <Branch room={room} actor={actor} text={request} />}
      {task.steps.map((step) => <Branch key={step.side + ":" + step.step_id} room={room}
        actor={{ side: step.side, kind: "assistant" }} text={step.public_title} state={step.state}
        local={detail && step.side === room.me ? step.local_todo_id : undefined} />)}
    </ul>
  </>;
}
