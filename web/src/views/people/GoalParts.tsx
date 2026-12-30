import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { personOf } from "../../lib/rooms";
import { stateName } from "../../lib/state-labels";
import type { RoomRow, RoomTaskActor, RoomTaskSummary } from "../../lib/types";
import { useStore } from "../../lib/store";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Mark, type MarkState } from "../../ui/WorkMark";
import { RoomAvatar, RoomFace } from "./parts";
import { cardLook } from "./RoomCard";

export type Goal = { room: RoomRow; task: RoomTaskSummary };

export const asksMe = ({ room, task }: Goal) => task.next_actor?.kind === "human" && task.next_actor.side === room.me;

export function actorName(room: RoomRow, actor: RoomTaskActor) {
  const person = personOf(room, actor.side);
  return (actor.kind === "assistant" ? person?.assistant : person?.name) || stateName("unknown");
}

export function Participant({ room, actor, size }: { room: RoomRow; actor: RoomTaskActor; size: number }) {
  const person = personOf(room, actor.side);
  if (!person) return null;
  const Face = actor.kind === "assistant" ? RoomFace : RoomAvatar;
  return <Face room={room.id} person={person} size={size} />;
}

export function goalLook(state: string, mine = false): [MarkState, string] {
  if (mine) return ["needs", stateName("needs_you")];
  switch (state) {
    case "open": return ["not_started", t("rooms-tasks.open")];
    case "cancelled": return ["undone", t("rooms-tasks.cancelled")];
    case "withdrawn": return ["undone", t("rooms-tasks.withdrawn")];
    case "in_progress": return cardLook("working");
    case "waiting_peer": case "waiting_human": return cardLook("waiting");
    default: return cardLook(state);
  }
}

export function Status({ state, mine }: { state: string; mine?: boolean }) {
  const [mark, label] = goalLook(state, mine);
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

export function GoalHeading({ room, task }: Goal) {
  return <div data-goal-heading="" className="[overflow-wrap:anywhere]">
    <div className="flex items-start justify-between gap-3">
      <h3 className="min-w-0 text-section leading-snug font-semibold text-ink">{task.title}</h3>
      <span className="inline-flex shrink-0 rounded-full bg-inset px-2 py-1">
        <Status state={task.state} mine={asksMe({ room, task })} />
      </span>
    </div>
    {task.next_actor && <p className="mt-1.5 text-(length:--chat-secondary) leading-relaxed whitespace-pre-wrap text-ink-2">
      <span className="font-medium text-ink">{t("rooms-tasks.next", { actor: actorName(room, task.next_actor) })}</span>
      {task.next_action && <><Icon name="arrowRight" size={13} className="mx-1.5 inline-block align-middle text-ink-3" />{task.next_action}</>}
    </p>}
    <Delivery room={room} task={task} />
  </div>;
}

export function StepRows({ room, steps, detail }: { room: RoomRow; steps: RoomTaskSummary["steps"]; detail?: boolean }) {
  if (!steps.length) return null;
  return <ul className="@container mt-3 space-y-3 border-t border-line/70 pt-3">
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
