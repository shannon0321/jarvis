// A quick look into a shared chat, in the right column beside Main or an Agent: the chat's own lines, the questions of it that
// wait, its message box, and the way into the middle. The page under the column stays as it is.
import { t } from "../../i18n";
import { isGroup, partnerOf, readersOf, useRoom } from "../../lib/rooms";
import { navigate } from "../../lib/router";
import { IconButton, Loading } from "../../ui/atoms";
import { PageHead } from "../../ui/PageHead";
import { GroupMark } from "./GroupMark";
import { RoomPair } from "./parts";
import { RoomQuestions } from "./RoomQuestions";
import { RoomTranscript } from "./RoomTranscript";
import { SharedComposer } from "./SharedComposer";

export function ChatPeek({ room: id }: { room: string }) {
  const { room, here } = useRoom(id), them = room && partnerOf(room);
  return (
    <section data-chat-peek={id} aria-label={t("rooms-tasks.chat")} className="flex min-h-0 flex-1 flex-col">
      <PageHead>
        <h2 tabIndex={-1} className="flex min-w-0 flex-1 items-center text-meta font-semibold text-ink outline-none">
          {them ? <RoomPair room={id} person={them} />
            : room && (isGroup(room) ? <span className="flex min-w-0 items-center gap-2"><GroupMark room={id} people={readersOf(room)} size={18} /><span className="truncate">{room.name}</span></span> : t("rooms.invitation"))}
        </h2>
        {room && <IconButton icon="expand" label={t("rooms-tasks.open_in_middle")} size={28} iconSize={14} onClick={() => navigate({ name: "chat", id })} />}
      </PageHead>
      {room ? <>
        <RoomTranscript id={id} narrow />
        <div className="flex max-h-[60%] shrink-0 flex-col gap-1.5 px-2 pb-2">
          <RoomQuestions room={id} aside />
          <SharedComposer room={id} narrow />
        </div>
      </> : here ? <p className="px-4 py-3 text-meta text-ink-3">{t("rooms-tasks.gone")}</p> : <div className="flex flex-1 items-center justify-center"><Loading /></div>}
    </section>
  );
}
