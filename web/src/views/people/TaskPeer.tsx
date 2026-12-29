import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import type { TaskPeer } from "../../lib/room-task";
import { whoseAssistant } from "../../lib/rooms";
import { navigate, useRoute } from "../../lib/router";
import { GroupMark } from "./GroupMark";
import { RoomAvatar, RoomFace } from "./parts";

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
