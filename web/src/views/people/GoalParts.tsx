import { t } from "../../i18n";
import { personOf } from "../../lib/rooms";
import { stateName } from "../../lib/state-labels";
import type { RoomRow, RoomTaskActor, RoomTaskSummary } from "../../lib/types";
import { cx } from "../../ui/atoms";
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
