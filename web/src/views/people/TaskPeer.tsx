// A task's page where a colleague is part of it: under its name, whom it is for and the chat it began in; and what their side
// is shown of it, the card itself, with the word that all the rest of the page is the owner's alone.
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import type { TaskPeer } from "../../lib/room-task";
import { cardOfTodo, useRoomTalk } from "../../lib/room-talk";
import { useRoom, whoseAssistant } from "../../lib/rooms";
import { navigate, useRoute } from "../../lib/router";
import type { Todo } from "../../lib/todos";
import { Icon } from "../../ui/icons";
import { GroupMark } from "./GroupMark";
import { RoomAvatar, RoomFace } from "./parts";
import { RoomCard } from "./RoomCard";

/** "For Bob, from the chat with Bob & Kira", or with whom it is while its answer is awaited; an answered one says only the
 *  chat, and one of a group that nobody's side has says only the group. It leads to the chat: beside the page, or back to
 *  it where it has the middle. */
export function TaskOrigin({ peer, done }: { peer: TaskPeer; done: boolean }) {
  const route = useRoute(), here = route.name === "chat" && route.id === peer.room, { chat, faces } = peer;
  const lead = !peer.asks ? faces || !peer.person ? "" : t("rooms-tasks.for", { person: peer.person.name }) : done ? ""
    : peer.asks === "person" ? t("rooms-tasks.with_person", { person: peer.person.name }) : t("rooms-tasks.with_assistant", { name: peer.person.assistant, whose: whoseAssistant(peer.person) });
  const mark = peer.asks === "assistant" && !done ? <RoomFace room={peer.room} person={peer.person} size={16} />
    : faces && !peer.asks ? <GroupMark room={peer.room} people={faces} size={16} />
    : peer.person && <RoomAvatar room={peer.room} person={peer.person} size={16} />;
  return (
    <button type="button" data-task-origin={peer.room} title={t(faces ? "rooms-tasks.open_group" : "rooms-tasks.open_chat", { chat })} onClick={() => here ? navigate({ name: "chat", id: peer.room }) : openChatBeside(peer.room)}
      className="touch-hit mt-1.5 flex max-w-full min-w-0 items-start gap-1.5 text-left text-label text-ink-3 transition-colors hover:text-ink">
      {mark}
      <span className="min-w-0 [overflow-wrap:anywhere]">{lead ? <><b className="font-medium text-ink-2">{lead}</b>{t(faces ? "rooms-tasks.from_group" : "rooms-tasks.from_chat", { chat })}</> : t(faces ? "rooms-tasks.from_group_alone" : "rooms-tasks.from_chat_alone", { chat })}</span>
    </button>
  );
}

/** What the chat shows of the task: its card as the chat has it now, without a state once the card is older than the lines read.
 *  Nothing where the chat has no title for it, or took it away. */
export function SeenByThem({ room: id, todo }: { room: string; todo: Todo }) {
  const { room } = useRoom(id), { lines, loading } = useRoomTalk(room);
  const card = cardOfTodo(lines, todo.id), title = card?.title ?? todo.public_title;
  if (!room || !title || card?.state === "gone" || !card && loading) return null;
  return (
    <section data-seen-by-them className="flex flex-col gap-1.5">
      <h3 className="text-meta font-semibold text-ink">{t("rooms-tasks.seen_by_all")}</h3>
      <div className="flex min-w-0 items-center gap-2"><RoomFace room={id} person={room.people[0]!} size={24} /><RoomCard title={title} state={card?.state ?? ""} /></div>
      <p className="flex min-w-0 items-center gap-1 text-label text-ink-3"><Icon name="lock" size={12} className="shrink-0" />{t("rooms-tasks.rest_only_you")}</p>
    </section>
  );
}
