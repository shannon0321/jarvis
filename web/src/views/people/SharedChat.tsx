// A chat shared with a colleague and both assistants, at /chat/{id}: its lines and the message box.
// A chat that ended stays readable; one that has not opened yet is a way to connect.
import { useRef, useState } from "react";
import { hanLang } from "../../lib/fonts";
import { formatList, t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import { isGroup, partnerOf, personOf, readersOf, roomName, useRoom, wantsToConnect } from "../../lib/rooms";
import { activeCount } from "../../lib/room-tasks";
import { navigate } from "../../lib/router";
import type { RoomRow } from "../../lib/types";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { PageHead } from "../../ui/PageHead";
import { lazyDialog } from "../../ui/LazyOverlay";
import { useChatColumn } from "../chat/ChatColumn";
import { TITLE } from "../chat/ConversationTitle";
import { GroupFaces, RoomPair } from "./parts";
import { RoomTranscript } from "./RoomTranscript";
import { SharedComposer } from "./SharedComposer";

const ConnectDialog = lazyDialog(() => import("./ConnectDialog").then((m) => m.ConnectDialog));
const DisconnectChat = lazyDialog(() => import("./DisconnectChat").then((m) => m.DisconnectChat));

export function SharedChat({ id }: { id: string }) {
  const pane = useRef<HTMLDivElement>(null);
  const { room } = useRoom(id);
  const them = room && partnerOf(room);
  const column = useChatColumn();
  const title = room ? roomName(room) : t("app.title_chat");
  const unopened = room?.state === "invited" || room?.state === "comparing";
  return (
    <div ref={pane} data-shared-chat={id} data-room-state={room?.state} className="chat-layout flex h-full min-h-0 flex-col bg-page" style={column.style} id={column.id}>
      <PageHead className="gap-1.5 border-line/70">
        <h1 lang={hanLang(title)} className={cx(TITLE, "flex flex-1 items-center")}>
          {room && (them || isGroup(room)) ? (
            <button type="button" onClick={() => openChatBeside(id, "tasks")} title={t("rooms.open_tasks")} className="touch-hit -ml-2 flex max-w-full min-w-0 items-center gap-1.5 rounded-control px-2 py-1 transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover">
              {them ? <>
                <span className="truncate sm:hidden">{title}</span>
                <span className="hidden min-w-0 sm:flex"><RoomPair room={id} person={them} /></span>
              </> : <><GroupFaces room={id} people={readersOf(room).slice(0, 2)} size={18} /><span className="truncate">{room.name}</span></>}
              <Icon name="chevron" size={12} className="hidden shrink-0 text-ink-3 sm:block" />
            </button>
          ) : <span className="truncate">{title}</span>}
        </h1>
        {room && !unopened && <Button tone="quiet" data-room-goals="" className="min-h-11 min-w-11 focus-ring-inset max-sm:px-1.5!" onClick={() => openChatBeside(id, "tasks")}>
          {t("rooms-tasks.count", { count: activeCount(room) })}
        </Button>}
        {room && (them || isGroup(room)) && <Audience room={room} />}
      </PageHead>
      {unopened && room ? <Unopened room={room} /> : <RoomTranscript id={id} />}
      {room && !unopened && (
        <div data-chat-dock className="chat-column flex flex-col gap-1.5 pb-2 max-sm:[:root:not([data-kb])_&]:pb-[max(8px,env(safe-area-inset-bottom))] sm:pb-4 [@media(max-height:500px)]:pb-1.5">
          {room.state === "closed" ? <Ended room={room} /> : <SharedComposer pane={pane} room={id} />}
        </div>
      )}
    </div>
  );
}

/** Who reads what is written here, always in sight: it is what differs from every other conversation. */
function Audience({ room }: { room: RoomRow }) {
  const others = readersOf(room), people = others.length + 1, count = people * 2;
  return (
    <button type="button" data-audience={count} onClick={() => openChatBeside(room.id, "tasks")}
      title={t("rooms.read_by", { names: formatList(others.map((one) => t("rooms.pair_and", { person: one.name, assistant: one.assistant }))) })}
      className="touch-hit flex h-7 min-w-11 shrink-0 items-center gap-1 rounded-full bg-surface px-2 text-label font-medium text-ink-2 shadow-hairline transition-colors duration-(--dur-touch) focus-ring hover:bg-hover hover:text-ink sm:gap-1.5 sm:px-2.5">
      <Icon name="eye" size={13} />
      <span className="max-sm:sr-only">{isGroup(room) ? t("rooms.shared_group", { count: people }) : t("rooms.shared_with", { person: others[0]?.name ?? "" })}</span>
      <span aria-hidden className="tabular-nums sm:hidden">{count}</span>
    </button>
  );
}

/** An invitation nobody took, or four words nobody agreed on yet: what to do about them. */
function Unopened({ room }: { room: RoomRow }) {
  const [open, setOpen] = useState(false);
  const them = partnerOf(room);
  return (
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 text-center">
      <p className="max-w-[26rem] text-meta leading-relaxed text-ink-2">{them && wantsToConnect(room) ? t("rooms.wants_to_connect", { person: them.name }) : t("rooms.waiting_to_open")}</p>
      <Button tone="primary" icon="link" onClick={() => setOpen(true)} testId="rooms-open-connect">{them && wantsToConnect(room) ? t("rooms.compare_words") : t("rooms.show_invitation")}</Button>
      <ConnectDialog open={open} room={room.id} onClose={() => setOpen(false)} />
    </div>
  );
}

/** A chat that ended: who ended it, and the one way to remove it, which asks first. */
function Ended({ room }: { room: RoomRow }) {
  const [asking, setAsking] = useState(false);
  const group = isGroup(room);
  const them = group ? room.host && room.host !== room.me ? personOf(room, room.host) : undefined : partnerOf(room);
  const words = group
    ? room.closed_by !== "me" && them ? t("rooms.ended_group_by", { person: them.name }) : t(room.host === room.me ? "rooms.ended_group_by_you" : "rooms.left_by_you")
    : room.closed_by !== "me" && them ? t("rooms.ended_by", { person: them.name }) : t("rooms.ended_by_you");
  return (
    <div data-ended={room.closed_by} className="flex flex-wrap items-center justify-center gap-3 rounded-card bg-inset px-3 py-2.5 text-meta text-ink-2">
      <span>{words}</span>
      <Button size="sm" tone="quiet" onClick={() => setAsking(true)} testId="rooms-remove">{t("rooms.remove_chat")}</Button>
      {asking && <DisconnectChat open room={room.id} person={them?.name ?? ""} closed onClose={() => setAsking(false)} onLeft={() => navigate({ name: "persona" })} />}
    </div>
  );
}
