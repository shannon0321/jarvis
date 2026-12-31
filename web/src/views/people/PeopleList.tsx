// The sidebar's People: the chats shared with colleagues and their assistants and the groups, between Main chat and the Agents,
// folding like their groups. Five at most: what waits for the owner first, then what moved last, the open one always among
// them; the rest is on the People page. A colleague who wants to connect is a row too, and so is an invitation nobody took
// yet. "+" starts a group or connects with somebody.
import { memo, useCallback, useMemo, useState } from "react";
import { hanLang } from "../../lib/fonts";
import { t } from "../../i18n";
import { openChatBeside } from "../../lib/panel";
import { href, type Route } from "../../lib/router";
import { groupsHere, isGroup, partnerOf, readersOf, roomName, useRoomNeeds, useRooms, useRoomUnread, wantsToConnect } from "../../lib/rooms";
import type { RoomRow } from "../../lib/types";
import { useFolded } from "../../lib/use-folded";
import { Collapse, cx, Menu, useMenu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { lazyDialog } from "../../ui/LazyOverlay";
import { StatusMark } from "../../ui/StatusMark";
import { MARK, rowClass, type GoFn } from "../SidebarParts";
import { GroupMark } from "./GroupMark";
import { RoomPair } from "./parts";

const ConnectDialog = lazyDialog(() => import("./ConnectDialog").then((m) => m.ConnectDialog));
const NewGroup = lazyDialog(() => import("./NewGroup").then((m) => m.NewGroup));

/** How many rows the sidebar lists; the People page has the rest. */
const SHOWN = 5;

/** The first rows, with the open one in place of the last where it is further down. */
function listedRows<Row extends { room: RoomRow }>(rows: readonly Row[], open: string): Row[] {
  const first = rows.slice(0, SHOWN), shown = first.some((one) => one.room.id === open) ? undefined : rows.find((one) => one.room.id === open);
  return shown ? [...first.slice(0, SHOWN - 1), shown] : first;
}

export function PeopleList({ activeKey, go }: { activeKey: string; go: GoFn }) {
  const { rooms } = useRooms();
  const needs = useRoomNeeds();
  const [folded, toggle] = useFolded("people", false, { holds: activeKey.startsWith("c:") });
  const [connect, setConnect] = useState<{ room?: string } | null>(null), [starting, setStarting] = useState(false);
  const add = useMenu(), groups = groupsHere(rooms);
  const open = useCallback((room: string) => setConnect({ room }), []);
  const listed = useMemo(() => rooms.map((room) => ({ room, needs: needs(room) })).sort((a, b) => Number(b.needs > 0) - Number(a.needs > 0)), [rooms, needs]);
  const shown = listedRows(listed, activeKey.startsWith("c:") ? activeKey.slice(2) : "");
  const waiting = listed.reduce((n, one) => n + one.needs, 0);
  const row = ({ room, needs }: { room: RoomRow; needs: number }) => (
    <ChatRow key={room.id} room={room} needs={needs} active={activeKey === `c:${room.id}`} go={go} onConnect={open} />
  );
  const people: Route = { name: "people" };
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
        {/* where the server knows groups, "+" offers both ways in */}
        <button type="button" data-people-add="" aria-label={t(groups ? "rooms-people.add" : "rooms.connect")} title={t(groups ? "rooms-people.add" : "rooms.connect")}
          aria-haspopup={groups ? "menu" : "dialog"} aria-expanded={groups ? add.anchor !== null : undefined} onClick={(e) => groups ? add.open(e) : setConnect({})}
          className="touch-hit flex h-full w-(--sidebar-row) shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-side-hover hover:text-ink">
          <Icon name="plus" size={15} />
        </button>
        {add.anchor && <Menu anchor={add.anchor} align="right" width={220} onClose={add.close} items={[
          { key: "group", label: t("rooms-people.new_group"), icon: "person", onSelect: () => setStarting(true) },
          { key: "connect", label: t("rooms.connect"), icon: "link", onSelect: () => setConnect({}) },
        ]} />}
      </div>
      <div className="px-2.5">
        <Collapse open={!folded} sidebarFold unclipped>
          {/* with nobody yet, the line is how the owner finds the feature; said as the Agents say theirs */}
          {listed.length ? <div className="pt-1">
            {shown.map(row)}
            {listed.length > shown.length && (
              <a href={href(people)} data-all-people="" onClick={go(people)} aria-current={activeKey === "people" ? "page" : undefined} className={rowClass(activeKey === "people", { tone: "text-ink-2" })}>
                <span className={MARK}><Icon name="chevronRight" size={13} /></span>
                <span className="min-w-0 flex-1 truncate">{t("rooms-people.all_of_them")}</span>
                <span className="shrink-0 text-label text-ink-3 tabular-nums">{listed.length}</span>
              </a>
            )}
          </div> : <p className="px-2.5 pt-2 text-label text-ink-3">{t("rooms.nobody_yet")}</p>}
        </Collapse>
        {folded && listed.filter((one) => activeKey === `c:${one.room.id}`).map(row)}
      </div>
      <ConnectDialog open={connect !== null} room={connect?.room} onClose={() => setConnect(null)} />
      <NewGroup open={starting} onClose={() => setStarting(false)} />
    </section>
  );
}

export const NeedsMark = ({ count }: { count: number }) => (
  <span title={t("rooms.needs_you", { count })} className="flex shrink-0 items-center gap-1.5 text-label text-attention tabular-nums">
    <StatusMark state="needs_you" label={false} /><span aria-hidden>{count}</span><span className="sr-only">{t("rooms.needs_you", { count })}</span>
  </span>
);

const Word = ({ children }: { children: string }) => <span className="shrink-0 text-label text-ink-3">{children}</span>;

/** A row redraws only when its own chat changes: who is at work and what is unread change often. */
const ChatRow = memo(function ChatRow({ room, needs, active, go, onConnect }: { room: RoomRow; needs: number; active: boolean; go: GoFn; onConnect: (room: string) => void }) {
  const them = partnerOf(room), group = isGroup(room), readers = group ? readersOf(room) : [];
  // an invitation nobody took and four words nobody agreed on have no chat yet: the dialog stands for them
  const connecting = room.state === "invited" || room.state === "comparing";
  const waits = room.state === "invited" || room.state === "comparing" && !wantsToConnect(room);
  const unread = useRoomUnread(room) && !connecting;
  const tone = needs || unread ? "text-ink" : room.state === "closed" || room.muted ? "text-ink-3" : "text-ink-2";
  const title = them && wantsToConnect(room) ? t("rooms.wants_to_connect", { person: them.name }) : roomName(room);
  const inside = <>
    <span lang={hanLang(title)} className="-ml-0.5 flex min-w-0 flex-1">
      {them ? <RoomPair room={room.id} person={them} />
        // a group's two faces stand where a colleague's picture does, so that the names line up
        : group ? <span className="flex min-w-0 items-center gap-1.5"><GroupMark room={room.id} people={readers} size={18} ring="ring-canvas" /><span className="truncate">{room.name}</span></span>
        : <span className="flex min-w-0 items-center gap-2"><span className={MARK}><Icon name="link" size={14} /></span><span className="truncate">{roomName(room)}</span></span>}
    </span>
    {needs > 0 ? <NeedsMark count={needs} />
      : waits ? <Word>{t("rooms.row_waiting")}</Word>
      : room.state === "closed" ? <Word>{t("rooms.row_ended")}</Word>
      : room.away_since && room.state === "open" ? <Word>{t("rooms.row_offline")}</Word>
      : unread ? <StatusMark state="unread" />
      // a group says how many people are in it, the owner among them
      : group ? <span title={t("rooms-people.members", { count: readers.length + 1 })} className="shrink-0 text-label text-ink-3 tabular-nums">
        <span aria-hidden>{readers.length + 1}</span><span className="sr-only">{t("rooms-people.members", { count: readers.length + 1 })}</span>
      </span> : null}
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
