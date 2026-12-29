// The lines of a shared chat without its box, for the chat's page and for the quick look beside another page. It reads them
// itself, with the owner's private conversation about the chat merged in by time, fills the height it is given, scrolls, and
// marks what is on screen as read.
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { markSeen, useRoomTalk, type TalkLine } from "../../lib/room-talk";
import { isGroup, partnerOf, personOf, roomName, useRoom } from "../../lib/rooms";
import { emptyTaskIndex } from "../../lib/tasks";
import type { RoomRow } from "../../lib/types";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { ChatContext, type ChatContextValue } from "../chat/chat-context";
import { eventWords, Fold, Kept, Note, Now, PrivateBox, Said, Unsent, Work, type PrivateHandles } from "./ChatRows";
import { PrivateFeed, type PrivateChat } from "./PrivateFeed";
import { RollCall } from "./RollCall";
import { Strip } from "./Strip";
import { timeline, type Block, type Row } from "./timeline";
import { useFollow } from "./use-follow";
import "./people.css";

export interface RoomTranscriptProps {
  /** The room's id. */
  id: string;
  /** In a column beside a page: tighter edges. */
  narrow?: boolean;
}

export function RoomTranscript({ id, narrow }: RoomTranscriptProps) {
  const { room, here } = useRoom(id);
  const [own, setOwn] = useState<PrivateChat>();
  if (!room) return <p className="flex flex-1 items-center justify-center px-6 text-center text-meta text-ink-3">{here ? t("rooms.gone") : <Spinner size={16} />}</p>;
  return (
    <>
      {room.session && <PrivateFeed key={room.session.session_id} mid={room.session.machine_id} sid={room.session.session_id} report={setOwn} />}
      <Lines key={room.id} room={room} own={room.session ? own : undefined} narrow={narrow} />
    </>
  );
}

const NO_BLOCKS: Block[] = [];
const onVisibility = (listener: () => void) => {
  document.addEventListener("visibilitychange", listener);
  return () => document.removeEventListener("visibilitychange", listener);
};
const useVisible = () => useSyncExternalStore(onVisibility, () => document.visibilityState === "visible");

function Lines({ room, own, narrow }: { room: RoomRow; own?: PrivateChat; narrow?: boolean }) {
  const talk = useRoomTalk(room);
  const scroller = useRef<HTMLDivElement>(null), content = useRef<HTMLDivElement>(null);
  const them = partnerOf(room), me = room.people[0];
  // who keeps the chat moving, when it is not this side: the colleague of a chat of two, a group's host
  const keeper = them ?? (room.host && room.host !== room.me ? personOf(room, room.host) : undefined);
  const session = room.session;
  const handles = useMemo((): PrivateHandles | undefined => own && session ? { mid: session.machine_id, sid: session.session_id, expandFold: own.expandFold } : undefined, [own?.expandFold, session?.machine_id, session?.session_id, Boolean(own)]);
  // my assistant's steps now are said by the line that says it is at work
  const last = own?.working ? own.blocks.at(-1) : undefined;
  const doing = room.now?.some((one) => one.side === room.me);
  const live = doing && last?.kind === "work" && last.group.live ? last : undefined;
  const blocks = own ? live ? own.blocks.slice(0, -1) : own.blocks : NO_BLOCKS;
  const group = isGroup(room);
  const rows = useMemo(() => timeline(talk.lines, blocks, room.me, talk.more, group), [talk.lines, own?.blocks, live, room.me, talk.more, group]);
  // what an open question's card already says of those it waits for is not said again under the lines: that they ask their
  // person, and while the question is the latest thing said, whatever else they are at
  const waited = new Set(rows.flatMap((row) => row.kind === "ask" && row.line.ask && !row.line.ask.over ? row.line.ask.missing : []));
  const latest = rows.findLast((row) => row.kind === "ask" || row.kind === "said");
  const shownByCard = (one: { side: string; doing: string }) => waited.has(one.side) && (one.doing === "asking" || latest?.kind === "ask") && !(one.side === room.me && live);

  // what of others is on screen is read, once the reader is at the end and looking
  const newest = useMemo(() => talk.lines.reduce((seq, line) => line.side !== room.me && line.seq ? Math.max(seq, line.seq) : seq, 0), [talk.lines, room.me]);
  const visible = useVisible();
  const seen = useRef({ room, newest, visible });
  seen.current = { room, newest, visible };
  const onEnd = useCallback(() => {
    const { room, newest, visible } = seen.current;
    if (visible && newest && room.unread > 0) markSeen(room.id, newest);
  }, []);
  const { onScroll, atEnd } = useFollow({ scroller, content, first: rows[0]?.key ?? "", older: talk.older, more: talk.more, onEnd });
  useEffect(() => { if (atEnd.current) onEnd(); }, [newest, visible, room.unread, onEnd, atEnd]);

  // the private side goes back as far as the lines on screen do
  const oldest = talk.lines[0]?.at, oldestOwn = own?.blocks[0];
  useEffect(() => {
    if (!own?.more || !oldest) return;
    const at = oldestOwn && (oldestOwn.kind === "words" ? oldestOwn.words.ts : oldestOwn.ts);
    if (!at || Date.parse(at) > Date.parse(oldest)) own.older();
  }, [own?.more, oldest, oldestOwn]);

  const away = room.state === "open" ? room.away_since : undefined;
  const context = useMemo((): ChatContextValue => ({ tasks: emptyTaskIndex(), subagents: [], scope: `room:${room.id}`, workflowCalls: NO_WORKFLOW_CALLS, lineStyle: "assistant" }), [room.id]);
  const draw = (row: Row) => {
    switch (row.kind) {
      case "event": {
        const what = row.line.body.what;
        return <Note key={row.key} at={what === "connected" || what === "started" ? row.line.at : undefined}>{eventWords(room, row.line)}</Note>;
      }
      case "ask": return <RollCall key={row.key} room={room} line={row.line} />;
      case "said": {
        const person = personOf(room, row.line.side);
        return person && <Said key={row.key} room={room.id} line={row.line as TalkLine} person={person} mine={row.mine} joins={row.joins} card={row.card} narrow={narrow} waitsFor={away && keeper?.name} />;
      }
      case "newer": {
        const person = personOf(room, row.line.side);
        return <Note key={row.key}>{t("rooms.newer", { name: (row.line.assistant ? person?.assistant : person?.name) ?? "" })}</Note>;
      }
      case "kept": return <Kept key={row.key} room={room.id} line={row.line} me={me} name={roomName(room)} own={handles} />;
      case "fold": return <Fold key={row.key} row={row} room={room} own={handles} />;
      case "private": return handles && <PrivateBox key={row.key} room={room.id} me={me} words={row.words} own={handles} />;
      case "work": return handles && <Work key={row.key} group={row.group} room={room.id} own={handles} />;
    }
  };

  return (
    <>
      {away && keeper && (
        <p data-away role="status" className="flex shrink-0 items-center justify-center gap-1.5 border-b border-line bg-canvas px-4 py-1.5 text-center text-label text-ink-2">
          <Icon name="clock" size={12} className="shrink-0 text-ink-3" />{t("rooms.away", { person: keeper.name, time: clock(away) })}
        </p>
      )}
      {talk.top && <Strip room={room} top={talk.top} narrow={narrow} />}
      <ChatContext.Provider value={context}>
        <div ref={scroller} onScroll={onScroll} data-room-scroll className="min-h-0 flex-1 overflow-y-auto overscroll-contain [overflow-anchor:none]">
          <div ref={content} role="log" aria-label={t("rooms.lines")} aria-busy={talk.loading || undefined} className={cx(narrow ? "px-3.5" : "chat-column", "relative flex min-h-full flex-col justify-end gap-4 pt-5 pb-4")}>
            {/* over the content: taking room of its own would push what is read down */}
            {talk.loadingOlder && <span className="pointer-events-none absolute inset-x-0 top-0.5 flex justify-center"><Spinner size={14} /></span>}
            {talk.error && (
              <p role="alert" className="flex flex-wrap items-center justify-center gap-2 text-label text-ink-2">
                {talk.error}<button type="button" onClick={talk.retry} className="touch-hit font-medium text-ink hover:underline">{t("rooms.try_again")}</button>
              </p>
            )}
            {!talk.lines.length && talk.loading && <span className="self-center"><Spinner size={16} /></span>}
            {rows.map(draw)}
            {handles && own?.failed.map((entry) => <Unsent key={entry.id} room={room.id} me={me} entry={entry} own={handles} />)}
            {room.now?.filter((one) => !shownByCard(one)).map((one) => <Now key={one.side} room={room} side={one.side} doing={one.doing} live={one.side === room.me ? live?.group : undefined} own={handles} />)}
          </div>
        </div>
      </ChatContext.Provider>
    </>
  );
}
