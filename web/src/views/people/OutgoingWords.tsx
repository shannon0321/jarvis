// The words a decision asks to send, on its card as they will stand in the chat, all of them, with everybody who will read
// them. What is approved is this text and no other: the server sends the card's own copy.
import { t } from "../../i18n";
import { useRoom } from "../../lib/rooms";
import { Icon } from "../../ui/icons";
import { Markdown } from "../../ui/Markdown";
import { RoomAvatar, RoomFace } from "./parts";
import "./words.css";

export function OutgoingWords({ room: id, text }: { room: string; text: string }) {
  const { room } = useRoom(id);
  const me = room?.people[0], others = room?.people.slice(1) ?? [];
  return (
    <div data-outgoing className="mt-2 flex min-w-0 flex-col gap-1.5">
      <div className="flex min-w-0 items-start gap-2.5">
        {me && <RoomFace room={id} person={me} size={32} />}
        <div data-outgoing-words className="room-words min-w-0 flex-1 rounded-[14px] rounded-tl-[6px] bg-surface px-3 py-2 text-meta leading-relaxed text-ink shadow-hairline [overflow-wrap:anywhere]">
          <Markdown text={text} small />
        </div>
      </div>
      {others.length > 0 && (
        <p data-outgoing-readers className="flex min-w-0 flex-wrap items-start gap-x-3 gap-y-1 text-label text-ink-3">
          <span className="flex items-center gap-1.5"><Icon name="eye" size={12} />{t("rooms-tasks.read_by")}</span>
          {others.map((person) => (
            <span key={person.side} data-reader={person.side} className="flex min-w-0 flex-wrap items-start gap-x-3 gap-y-1 [overflow-wrap:anywhere]">
              <span className="flex min-w-0 items-start gap-1.5"><RoomAvatar room={id} person={person} size={16} />{person.name}</span>
              <span className="flex min-w-0 items-start gap-1.5"><RoomFace room={id} person={person} size={16} />{person.assistant}</span>
            </span>
          ))}
        </p>
      )}
    </div>
  );
}
