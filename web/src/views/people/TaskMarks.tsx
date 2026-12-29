// What a task's row says when the task came out of a shared chat: whom it is for, at the end of the row, or whose answer it
// waits for there, on its second line. Both open the chat beside the page. They load with the first such row, as the
// assistants' faces they draw do.
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import type { TaskPeer } from "../../lib/room-task";
import { whoseAssistant } from "../../lib/rooms";
import { useRoute } from "../../lib/router";
import { dots, lasted } from "../../lib/waits";
import type { RoomPerson } from "../../lib/types";
import { GroupMark } from "./GroupMark";
import { RoomAvatar, RoomFace } from "./parts";

/** Whom a task is for: the colleague, or a group by its name. Where that chat has the middle of the page it only says so. */
export function PeerBadge({ peer }: { peer: TaskPeer }) {
  const route = useRoute(), group = Boolean(peer.faces);
  const body = <>
    {peer.faces ? <GroupMark room={peer.room} people={peer.faces} size={16} ring="ring-surface" /> : peer.person && <RoomAvatar room={peer.room} person={peer.person} size={16} />}
    <span className="min-w-0 truncate">{group ? t("rooms-tasks.for_group", { group: peer.chat }) : t("rooms-tasks.for", { person: peer.person!.name })}</span>
  </>;
  const look = "flex h-5 min-w-0 items-center gap-1 rounded-full bg-surface pr-2 pl-0.5 text-label font-medium text-ink-2 shadow-hairline";
  if (route.name === "chat" && route.id === peer.room) return <span data-peer={peer.room} className={look}>{body}</span>;
  return (
    <button type="button" data-peer={peer.room} title={t(group ? "rooms-tasks.open_group" : "rooms-tasks.open_chat", { chat: peer.chat })}
      onClick={() => openChatBeside(peer.room)} className={`${look} transition-colors duration-(--dur-touch) hover:bg-hover hover:text-ink`}>{body}</button>
  );
}

/** The second line of a task that is with the colleague's side: whose turn it is there, and for how long. */
export function PeerLine({ peer, since, now }: { peer: TaskPeer & { person: RoomPerson }; since?: string; now: number }) {
  const { person } = peer, self = peer.asks === "person";
  const words = dots(self ? t("rooms-tasks.with_person", { person: person.name }) : t("rooms-tasks.with_assistant", { name: person.assistant, whose: whoseAssistant(person) }),
    lasted(since, now));
  return (
    <button type="button" data-baton="outside" data-peer-line={peer.room} data-flip-sub="" title={words} onClick={() => openChatBeside(peer.room)} className="ck-holder ck-wait">
      {self ? <RoomAvatar room={peer.room} person={person} size={14} /> : <RoomFace room={peer.room} person={person} size={14} />}
      <span className="min-w-0 truncate">{words}</span>
    </button>
  );
}
