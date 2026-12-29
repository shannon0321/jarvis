// What the screens of the shared chats draw of their people: a picture or two letters, a face, and the two by name.
import { t } from "../../i18n";
import { hueOf } from "../../lib/owner";
import { isFacePersona } from "../../lib/persona";
import { useRoomPhoto } from "../../lib/rooms";
import { cx } from "../../ui/atoms";
import type { RoomPerson } from "../../lib/types";
import { AssistantPhoto } from "../../ui/AssistantAvatar";
import { AssistantFace, PairName, PersonAvatar } from "../../ui/Faces";

/** A person of `room`: their photo, or two letters of their name on their colour. */
export function RoomAvatar({ room, person, size }: { room: string; person: RoomPerson; size: number }) {
  const photo = useRoomPhoto(room, person.photo);
  return <PersonAvatar name={person.name} photo={photo} hue={hueOf(person.hue)} size={size} />;
}

/** Their assistant's photo or pixel face. */
export function RoomFace({ room, person, size, asleep }: { room: string; person: RoomPerson; size: number; asleep?: boolean }) {
  const photo = useRoomPhoto(room, person.assistant_photo);
  if (photo) return <AssistantPhoto src={photo} size={size} className={asleep ? "grayscale" : undefined} />;
  return <AssistantFace face={person.look && isFacePersona(person.look) ? person.look : "persona"} hue={hueOf(person.hue)} size={size} asleep={asleep} />;
}

/** A group's people over each other: what stands for them on the header and the box's tab. */
export function GroupFaces({ room, people, size, asleep }: { room: string; people: RoomPerson[]; size: number; asleep?: boolean }) {
  return (
    <span aria-hidden className={cx("flex shrink-0 -space-x-1.5", asleep && "opacity-60 grayscale")}>
      {people.map((person) => <span key={person.side} className="flex rounded-full ring-[1.5px] ring-page"><RoomAvatar room={room} person={person} size={size} /></span>)}
    </span>
  );
}

/** "Bob & Kira", each behind its own mark. */
export function RoomPair({ room, person }: { room: string; person: RoomPerson }) {
  return (
    <PairName picture={<RoomAvatar room={room} person={person} size={18} />} name={person.name} word={t("rooms.and")}
      face={<RoomFace room={room} person={person} size={16} />} assistant={person.assistant} />
  );
}
