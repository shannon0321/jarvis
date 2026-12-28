// The sidebar's People: the chats shared with colleagues and their assistants, between Main chat and the Agents, folding like
// their groups. What waits for the owner comes first, then what moved last; a colleague who wants to connect is a row too, and
// so is an invitation nobody took yet. "+" connects with somebody.
import { memo, useCallback, useMemo, useState } from "react";
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import { href, type Route } from "../../lib/router";
import { partnerOf, roomName, roomUnread, useRoomNeeds, useRooms, wantsToConnect } from "../../lib/rooms";
import type { RoomRow } from "../../lib/types";
import { useFolded } from "../../lib/use-folded";
import { Collapse, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { lazyDialog } from "../../ui/LazyOverlay";
import { StatusMark } from "../../ui/StatusMark";
import { MARK, rowClass, type GoFn } from "../SidebarParts";
import { RoomPair } from "./parts";

const ConnectDialog = lazyDialog(() => import("./ConnectDialog").then((m) => m.ConnectDialog));

export function PeopleList({ activeKey, go }: { activeKey: string; go: GoFn }) {
  const { rooms } = useRooms();
  const needs = useRoomNeeds();
  const [folded, toggle] = useFolded("people", false, { holds: activeKey.startsWith("c:") });
  const [connect, setConnect] = useState<{ room?: string } | null>(null);
  const open = useCallback((room: string) => setConnect({ room }), []);
  const listed = useMemo(() => rooms.map((room) => ({ room, needs: needs(room) })).sort((a, b) => Number(b.needs > 0) - Number(a.needs > 0)), [rooms, needs]);
  const waiting = listed.reduce((n, one) => n + one.needs, 0);
  const row = ({ room, needs }: { room: RoomRow; needs: number }) => (
    <ChatRow key={room.id} room={room} needs={needs} active={activeKey === `c:${room.id}`} go={go} onConnect={open} />
  );
  return (
    <section data-people aria-label={t("rooms.people")} className="shrink-0">
      <div className="mt-3 flex h-7 items-center pr-2.5 pl-5 [@media(pointer:coarse)]:h-11">
        <h2 className="flex h-full min-w-0 flex-1">
          <button type="button" aria-expanded={!folded} onClick={toggle} className="group flex min-w-0 flex-1 items-center gap-1 rounded-chip text-left text-label font-medium text-ink-3 focus-ring-inset hover:text-ink">
            <span className="truncate">{t("rooms.people")}</span>
            <Chevron open={!folded} size={11} />
            {folded && waiting > 0 && <NeedsMark count={waiting} />}
          </button>
        </h2>
        <button type="button" aria-label={t("rooms.connect")} title={t("rooms.connect")} onClick={() => setConnect({})}
          className="touch-hit flex h-full w-(--sidebar-row) shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-side-hover hover:text-ink">
          <Icon name="plus" size={15} />
        </button>
      </div>
      {/* many chats scroll here, and leave the Agents their room */}
      <div className="max-h-[35vh] overflow-y-auto overscroll-contain px-2.5 scrollbar-none">
        <Collapse open={!folded} sidebarFold unclipped>
          {/* with nobody yet, the line is how the owner finds the feature; said as the Agents say theirs */}
          {listed.length ? <div className="pt-1">{listed.map(row)}</div> : <p className="px-2.5 pt-2 text-label text-ink-3">{t("rooms.nobody_yet")}</p>}
        </Collapse>
        {folded && listed.filter((one) => activeKey === `c:${one.room.id}`).map(row)}
      </div>
      <ConnectDialog open={connect !== null} room={connect?.room} onClose={() => setConnect(null)} />
    </section>
  );
}

const NeedsMark = ({ count }: { count: number }) => (
  <span title={t("rooms.needs_you", { count })} className="flex shrink-0 items-center gap-1.5 text-label text-attention tabular-nums">
    <StatusMark state="needs_you" label={false} /><span aria-hidden>{count}</span><span className="sr-only">{t("rooms.needs_you", { count })}</span>
  </span>
);

const Word = ({ children }: { children: string }) => <span className="shrink-0 text-label text-ink-3">{children}</span>;

/** A row redraws only when its own chat changes: who is at work and what is unread change often. */
const ChatRow = memo(function ChatRow({ room, needs, active, go, onConnect }: { room: RoomRow; needs: number; active: boolean; go: GoFn; onConnect: (room: string) => void }) {
  const them = partnerOf(room);
  // an invitation nobody took and four words nobody agreed on have no chat yet: the dialog stands for them
  const connecting = room.state === "invited" || room.state === "comparing";
  const waits = room.state === "invited" || room.state === "comparing" && !wantsToConnect(room);
  const unread = !connecting && roomUnread(room);
  const tone = needs || unread ? "text-ink" : room.state === "closed" || room.muted ? "text-ink-3" : "text-ink-2";
  const title = them && wantsToConnect(room) ? t("rooms.wants_to_connect", { person: them.name }) : roomName(room);
  const inside = <>
    <span className="-ml-0.5 flex min-w-0 flex-1">
      {them ? <RoomPair room={room.id} person={them} /> : <span className="flex min-w-0 items-center gap-2"><span className={MARK}><Icon name="link" size={14} /></span><span className="truncate">{roomName(room)}</span></span>}
    </span>
    {needs > 0 ? <NeedsMark count={needs} />
      : waits ? <Word>{t("rooms.row_waiting")}</Word>
      : room.state === "closed" ? <Word>{t("rooms.row_ended")}</Word>
      : room.away_since && room.state === "open" ? <Word>{t("rooms.row_offline")}</Word>
      : unread ? <StatusMark state="unread" /> : null}
  </>;
  if (connecting) return (
    <button type="button" data-chat-row={room.id} title={title} aria-haspopup="dialog" onClick={() => onConnect(room.id)} className={rowClass(false, { tone })}>{inside}</button>
  );
  const to: Route = { name: "chat", id: room.id };
  return (
    <a href={href(to)} data-chat-row={room.id} title={title} onClick={go(to)} aria-current={active ? "page" : undefined}
      // the middle button: a quick look beside the page
      onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); openChatBeside(room.id); } }} className={cx(rowClass(active, { tone }), "select-none [-webkit-touch-callout:none]")}>{inside}</a>
  );
});
