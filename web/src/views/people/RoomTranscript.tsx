// The lines of a shared chat without its box, for the chat's page and for the quick look beside another page. It reads them
// itself, with the owner's private conversation about the chat merged in by time, fills the height it is given, scrolls, and
// marks what is on screen as read.
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { useAway, useEchoes } from "../../lib/decision-echo";
import { useDecisions } from "../../lib/decisions";
import { clock } from "../../lib/format";
import { useShownManager } from "../../lib/manager-choice";
import { useMissionPart } from "../../lib/mission-store";
import { questionOf, saidText, markSeen, useRoomTalk } from "../../lib/room-talk";
import { isGroup, partnerOf, personOf, useRoom } from "../../lib/rooms";
import { emptyTaskIndex } from "../../lib/tasks";
import type { RoomRow } from "../../lib/types";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { WorkGroup } from "../chat/WorkGroup";
import { ChatContext, type ChatContextValue } from "../chat/chat-context";
import { eventWords, Fold, Note, Now, PrivateBox, Said, type PrivateHandles } from "./ChatRows";
import { PrivateFeed, type PrivateChat } from "./PrivateFeed";
import { RoomAnswer } from "./RoomAnswer";
import { RollCall } from "./RollCall";
import { Strip } from "./Strip";
import { releaseReceipts, timeline, type Block, type Row } from "./timeline";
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
  const them = partnerOf(room);
  // who keeps the chat moving, when it is not this side: the colleague of a chat of two, a group's host
  const keeper = them ?? (room.host && room.host !== room.me ? personOf(room, room.host) : undefined);
  const session = room.session;
  const handles = useMemo((): PrivateHandles | undefined => own && session ? { mid: session.machine_id, sid: session.session_id, expandFold: own.expandFold } : undefined, [own?.expandFold, session?.machine_id, session?.session_id, Boolean(own)]);
  const awayFromTray = useAway();
  const echoes = useEchoes();
  const { list: decisions } = useDecisions(useShownManager());
  const needs = useMissionPart((mission) => mission.needs.filter((need) => room.state === "open" && need.chat === room.id && need.action.kind !== "room_question" && !awayFromTray(need.action)));
  const blocks = own?.blocks ?? NO_BLOCKS;
  const group = isGroup(room);
  const rows = useMemo(() => {
    const cards = new Map(needs.map((need): [string, Block] => {
      const id = `question:${need.action.id}`;
      return [id, { kind: "question", id, need: need.key, ts: need.at ? new Date(need.at).toISOString() : undefined }];
    }));
    for (const receipt of releaseReceipts(room.id, decisions, echoes, awayFromTray)) cards.set(receipt.id, receipt);
    return timeline(talk.lines, [...blocks, ...cards.values()], room.me, talk.more, group);
  }, [talk.lines, blocks, needs, room.id, room.me, talk.more, group, decisions, echoes, awayFromTray]);
  // what an open question's card already says of those it waits for is not said again under the lines: that they ask their
  // person, and while the question is the latest thing said, whatever else they are at
  const waited = new Set(rows.flatMap((row) => row.kind === "ask" && row.line.ask && !row.line.ask.over ? row.line.ask.missing : []));
  const latest = rows.findLast((row) => row.kind === "ask" || row.kind === "said");
  const latestQuestions = rows.findLast((row) => row.kind === "private" && row.blocks.some((block) => block.kind === "question"));
  const tail = rows.at(-1);
  const tailBlocks = tail?.kind === "private" ? tail.blocks : NO_BLOCKS;
  const shownInTimeline = (one: { side: string; doing: string }) =>
    (one.side === room.me && tailBlocks.some((block) => block.kind === "work" && block.group.live || block.kind === "question" && one.doing === "asking"))
    || waited.has(one.side) && (one.doing === "asking" || latest?.kind === "ask");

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
    const at = oldestOwn?.ts;
    if (!at || Date.parse(at) > Date.parse(oldest)) own.older();
  }, [own?.more, oldest, oldestOwn]);

  const away = room.state === "open" ? room.away_since : undefined;
  const context = useMemo((): ChatContextValue => ({ tasks: emptyTaskIndex(), subagents: [], scope: `room:${room.id}`, workflowCalls: NO_WORKFLOW_CALLS, lineStyle: "assistant" }), [room.id]);
  const work = (id: string) => {
    const groups = own?.work.get(id);
    return <>
      {room.now?.filter((one) => one.answers === id && !(one.side === room.me && groups?.length)).map((one) =>
        <Now key={one.side} room={room} side={one.side} doing={one.doing} />)}
      {handles && groups?.map((g) => <div key={g.id} data-call-work={id} className="mx-10 min-w-0 text-tool-ink">
        <WorkGroup g={g} p={{ mid: handles.mid, sid: handles.sid, scope: "room:" + room.id + ":", expandFold: handles.expandFold }} />
      </div>)}
    </>;
  };
  const draw = (row: Row) => {
    switch (row.kind) {
      case "event": {
        const what = row.line.body.what;
        return <Note key={row.key} at={what === "connected" || what === "started" ? row.line.at : undefined}>{eventWords(room, row.line)}{room.paused === row.line.id && <RoomAnswer room={room.id} line={row.line.id} resume />}</Note>;
      }
      case "ask": return <Fragment key={row.key}><RollCall room={room} line={row.line} />{work(row.line.id)}</Fragment>;
      case "said": {
        const person = personOf(room, row.line.side);
        const line = row.line;
        const quoted = line.body.answers && talk.lines.find((other) => other.id === line.body.answers);
        const caller = quoted && personOf(room, quoted.side);
        const quote = quoted && caller && quoted.seq && line.seq && quoted.seq + 1 < line.seq
          ? { name: quoted.assistant ? caller.assistant : caller.name, text: questionOf(quoted)?.question ?? saidText(quoted) } : undefined;
        return person && <Fragment key={row.key}>
          <Said room={room.id} line={line} person={person} mine={row.mine} joins={row.joins} card={row.card} quote={quote} narrow={narrow} waitsFor={away && keeper?.name} />
          {work(line.id)}
        </Fragment>;
      }
      case "newer": {
        const person = personOf(room, row.line.side);
        return <Note key={row.key}>{t("rooms.newer", { name: (row.line.assistant ? person?.assistant : person?.name) ?? "" })}</Note>;
      }
      case "fold": return <Fold key={row.key} row={row} room={room} own={handles} />;
      case "private": return <PrivateBox key={row.key} room={room} row={row} own={handles} batchFooter={row === latestQuestions} />;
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
            {room.now?.filter((one) => !one.answers && !shownInTimeline(one)).map((one) => <Now key={one.side} room={room} side={one.side} doing={one.doing} />)}
          </div>
        </div>
      </ChatContext.Provider>
    </>
  );
}
