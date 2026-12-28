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
import { RoomAvatar, RoomFace } from "./parts";
import { RoomCard } from "./RoomCard";

/** "For Bob, from the chat with Bob & Kira", or with whom it is while its answer is awaited; an answered one says only the
 *  chat. It leads to the chat: beside the page, or back to it where it has the middle. */
export function TaskOrigin({ peer, done }: { peer: TaskPeer; done: boolean }) {
  const route = useRoute(), here = route.name === "chat" && route.id === peer.room, { person, asks } = peer;
  const chat = t("rooms.pair", { person: person.name, assistant: person.assistant });
  const lead = !asks ? t("rooms-tasks.for", { person: person.name }) : done ? ""
    : asks === "person" ? t("rooms-tasks.with_person", { person: person.name }) : t("rooms-tasks.with_assistant", { name: person.assistant, whose: whoseAssistant(person) });
  return (
    <button type="button" data-task-origin={peer.room} title={t("rooms-tasks.open_chat", { chat })} onClick={() => here ? navigate({ name: "chat", id: peer.room }) : openChatBeside(peer.room)}
      className="touch-hit mt-1.5 flex max-w-full min-w-0 items-start gap-1.5 text-left text-label text-ink-3 transition-colors hover:text-ink">
      {asks === "assistant" && !done ? <RoomFace person={person} size={16} /> : <RoomAvatar room={peer.room} person={person} size={16} />}
      <span className="min-w-0 [overflow-wrap:anywhere]">{lead ? <><b className="font-medium text-ink-2">{lead}</b>{t("rooms-tasks.from_chat", { chat })}</> : t("rooms-tasks.from_chat_alone", { chat })}</span>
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
      <div className="flex min-w-0 items-center gap-2"><RoomFace person={room.people[0]!} size={24} /><RoomCard title={title} state={card?.state ?? ""} /></div>
      <p className="flex min-w-0 items-center gap-1 text-label text-ink-3"><Icon name="lock" size={12} className="shrink-0" />{t("rooms-tasks.rest_only_you")}</p>
    </section>
  );
}
