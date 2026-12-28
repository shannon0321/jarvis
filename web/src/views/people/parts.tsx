// What the screens of the shared chats draw of their people: a picture or two letters, a face, and the two by name.
import { t } from "../../i18n";
import { hueOf } from "../../lib/owner";
import { isFacePersona } from "../../lib/persona";
import { useRoomPhoto } from "../../lib/rooms";
import type { RoomPerson } from "../../lib/types";
import { AssistantFace, PairName, PersonAvatar } from "../../ui/Faces";

/** A person of `room`: their photo, or two letters of their name on their colour. */
export function RoomAvatar({ room, person, size }: { room: string; person: RoomPerson; size: number }) {
  const photo = useRoomPhoto(room, person.photo);
  return <PersonAvatar name={person.name} photo={photo} hue={hueOf(person.hue)} size={size} />;
}

/** Their assistant's face: one of the eight, and the butler for anything else. */
export function RoomFace({ person, size, asleep }: { person: RoomPerson; size: number; asleep?: boolean }) {
  return <AssistantFace face={person.look && isFacePersona(person.look) ? person.look : "persona"} hue={hueOf(person.hue)} size={size} asleep={asleep} />;
}

/** "Bob & Kira", each behind its own mark. */
export function RoomPair({ room, person }: { room: string; person: RoomPerson }) {
  return (
    <PairName picture={<RoomAvatar room={room} person={person} size={18} />} name={person.name} word={t("rooms.and")}
      face={<RoomFace person={person} size={16} />} assistant={person.assistant} />
  );
}
