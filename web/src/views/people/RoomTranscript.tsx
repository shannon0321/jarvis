// The lines of a shared chat without its box, for the chat's page and for the quick look beside another page. It reads them
// itself, with the owner's private conversation about the chat merged in by time, fills the height it is given, scrolls, and
// marks what is on screen as read.
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { useAway } from "../../lib/decision-echo";
import { clock } from "../../lib/format";
import { useMissionPart } from "../../lib/mission-store";
import { plainMarkdown } from "../../lib/plain-markdown";
import { roomMentionTargets } from "../../lib/room-mentions";
import { questionOf, readOlder, saidText, markSeen, useRoomTalk, type TalkLine } from "../../lib/room-talk";
import { isGroup, partnerOf, personOf, useRoom } from "../../lib/rooms";
import { emptyTaskIndex } from "../../lib/tasks";
import type { RoomRow } from "../../lib/types";
import { documentPage } from "../../lib/visible-poll";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { Button, cx, Spinner, toast } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { ScrollFade } from "../../ui/ScrollFade";
import { scrollBehavior } from "../../ui/stream/motion";
import { ChatContext, type ChatContextValue } from "../chat/chat-context";
import { Activity, eventWords, Fold, Note, Now, PrivateBox, Said } from "./ChatRows";
import { setRoomReply } from "./drafts";
import { PrivateFeed, type PrivateChat } from "./PrivateFeed";
import { RoomAnswer } from "./RoomAnswer";
import { SharedGoal } from "./SharedGoal";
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
      <Lines key={room.id} room={room} own={own && own.sid === room.session?.session_id && own.mid === room.session.machine_id ? own : undefined} narrow={narrow} />
    </>
  );
}

function quoteText(line: TalkLine): string {
  const text = line.room_task?.title ?? questionOf(line)?.question ?? saidText(line);
  return plainMarkdown(text).replace(/\s+/g, " ").trim() || line.body.attachments?.[0]?.name || "";
}

const NO_BLOCKS: Block[] = [];
/** Upper bound on older-page fetches when jumping to a quoted message outside the loaded window. */
const MAX_JUMP_PAGES = 5;
const HIT_MS = 3000;

function escapeSelector(value: string): string {
  return typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(value) : value.replace(/["\\]/g, "\\$&");
}

function Lines({ room, own, narrow }: { room: RoomRow; own?: PrivateChat; narrow?: boolean }) {
  const talk = useRoomTalk(room);
  const scroller = useRef<HTMLDivElement>(null), content = useRef<HTMLDivElement>(null);
  const highlight = useRef<{ el: HTMLElement; timer: number } | null>(null);
  const jumpGen = useRef(0);
  const [revealLine, setRevealLine] = useState<{ id: string; seq: number }>();
  const talkNow = useRef({ lines: talk.lines, more: talk.more });
  talkNow.current = { lines: talk.lines, more: talk.more };
  const them = partnerOf(room);
  // who keeps the chat moving, when it is not this side: the colleague of a chat of two, a group's host
  const keeper = them ?? (room.host && room.host !== room.me ? personOf(room, room.host) : undefined);
  const awayFromTray = useAway();
  const needs = useMissionPart((mission) => mission.needs.filter((need) => room.state === "open" && need.chat === room.id && need.action.kind !== "room_question" && !awayFromTray(need.action)));
  const blocks = own?.blocks ?? NO_BLOCKS;
  const group = isGroup(room);
  const rows = useMemo(() => {
    const cards = needs.map((need): Block => ({
      kind: "question", id: `question:${need.action.id}`, need: need.key, ts: need.at ? new Date(need.at).toISOString() : undefined,
    }));
    return timeline(talk.lines, [...blocks, ...cards], room.me, talk.more, group);
  }, [talk.lines, blocks, needs, room.me, talk.more, group]);
  // what an open question's card already says of those it waits for is not said again under the lines: that they ask their
  // person, and while the question is the latest thing said, whatever else they are at
  const waited = new Set(rows.flatMap((row) => row.kind === "ask" && row.line.ask && !row.line.ask.over ? row.line.ask.missing : []));
  const latest = rows.findLast((row) => row.kind === "ask" || row.kind === "said");
  const latestQuestions = rows.findLast((row) => row.kind === "private" && row.blocks.some((block) => block.kind === "question"));
  const active = blocks.find((block) => block.kind === "activity" && block.turn.live);
  const turn = active?.kind === "activity" ? active.turn : undefined;
  const busy = rows.some((row) => row.kind === "activity" && row.group.live);
  // A returned check shares the original call address but has its own delivery (rooms.DeliveryID).
  // Only the original execution can be covered by the public answer to that call.
  const call = turn?.id.split(":").at(-1);
  const answering = call && turn?.id === `room:${room.id}:${call}` && turn.steps.at(-1)?.kind === "text" &&
    talk.lines.some((line) => line.side === room.me && line.assistant && !line.held && line.kind === "said" && line.body.answers === call);
  const shownInTimeline = (one: { side: string; doing: string; answers?: string }) =>
    (one.side === room.me && (latestQuestions && one.doing === "asking" || (!one.answers || one.answers === call) && (busy || answering)))
    || waited.has(one.side) && (one.doing === "asking" || latest?.kind === "ask");

  // what of others is on screen is read, once the reader is at the end and looking
  const newest = useMemo(() => talk.lines.reduce((seq, line) => line.side !== room.me && line.seq ? Math.max(seq, line.seq) : seq, 0), [talk.lines, room.me]);
  const visible = useSyncExternalStore(documentPage.subscribe, documentPage.visible);
  const onEnd = useCallback(() => {
    if (visible && newest && room.unread > 0 && !scroller.current?.closest("[inert]")) markSeen(room.id, newest);
  }, [visible, newest, room.id, room.unread]);
  const { onScroll, atEnd, hold } = useFollow({ scroller, content, first: rows[0]?.key ?? "", older: talk.older, more: talk.more, onEnd });
  // The shell can uncover a mounted conversation without changing the room.
  useEffect(() => { if (atEnd.current) onEnd(); });

  // the private side goes back as far as the lines on screen do
  const oldest = talk.lines[0]?.at, oldestOwn = own?.blocks[0];
  useEffect(() => {
    if (!own?.more || !oldest) return;
    const at = oldestOwn?.ts;
    if (!at || Date.parse(at) > Date.parse(oldest)) own.older();
  }, [own?.more, oldest, oldestOwn]);

  const away = room.state === "open" ? room.away_since : undefined;
  const context = useMemo((): ChatContextValue => ({ tasks: emptyTaskIndex(), subagents: [], scope: `room:${room.id}`, workflowCalls: NO_WORKFLOW_CALLS, lineStyle: "assistant" }), [room.id]);
  const baseMentions = useMemo(() => roomMentionTargets(room), [room]);
  const lineById = useMemo(() => new Map(talk.lines.map((line) => [line.id, line])), [talk.lines]);

  useEffect(() => () => {
    jumpGen.current++;
    if (highlight.current) {
      clearTimeout(highlight.current.timer);
      highlight.current.el.removeAttribute("data-search-hit");
      highlight.current = null;
    }
  }, []);

  const focusQuotedElement = useCallback((target: HTMLElement) => {
    atEnd.current = false;
    target.scrollIntoView?.({ block: "center", behavior: scrollBehavior() });
    const ring = target.querySelector<HTMLElement>(".room-prose") ?? target;
    if (highlight.current) {
      clearTimeout(highlight.current.timer);
      highlight.current.el.removeAttribute("data-search-hit");
    }
    void ring.getBoundingClientRect();
    ring.setAttribute("data-search-hit", "");
    const timer = window.setTimeout(() => {
      ring.removeAttribute("data-search-hit");
      if (highlight.current?.timer === timer) highlight.current = null;
    }, HIT_MS);
    highlight.current = { el: ring, timer };
  }, [atEnd]);

  const jumpToLine = useCallback((lineId: string) => {
    const gen = ++jumpGen.current;
    const findDom = () => {
      const escaped = escapeSelector(lineId);
      return scroller.current?.querySelector<HTMLElement>(`[data-line="${escaped}"], [data-ask="${escaped}"]`) ?? null;
    };
    const nextFrame = () => new Promise<void>((resolve) => {
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    });
    const direct = findDom();
    if (direct) {
      focusQuotedElement(direct);
      return;
    }
    void (async () => {
      if (talkNow.current.lines.some((line) => line.id === lineId)) {
        setRevealLine({ id: lineId, seq: gen });
        await nextFrame();
        if (gen !== jumpGen.current) return;
        const expanded = findDom();
        if (expanded) {
          focusQuotedElement(expanded);
          return;
        }
      }
      for (let page = 0; page < MAX_JUMP_PAGES && talkNow.current.more; page++) {
        const loadedMore = await readOlder(room.id);
        if (gen !== jumpGen.current) return;
        await nextFrame();
        if (gen !== jumpGen.current) return;
        if (talkNow.current.lines.some((line) => line.id === lineId)) {
          setRevealLine({ id: lineId, seq: gen });
          await nextFrame();
          if (gen !== jumpGen.current) return;
          const loaded = findDom();
          if (loaded) {
            focusQuotedElement(loaded);
            return;
          }
          break;
        }
        if (!loadedMore) break;
      }
      if (gen === jumpGen.current) toast(t("rooms.quoted_unavailable"), "info");
    })();
  }, [room.id, focusQuotedElement]);

  const onReply = useCallback((target: TalkLine) => {
    const who = personOf(room, target.side);
    if (!who) return;
    const name = target.assistant ? who.assistant : who.name;
    const text = quoteText(target);
    setRoomReply(room.id, { id: target.id, name, text });
  }, [room]);
  const replyHandler = room.state === "open" ? onReply : undefined;

  // Peers report activity on the call. Our own steps appear where the work happens.
  const peerActivity = (id: string) => room.now?.filter((one) => one.side !== room.me && one.answers === id).map((one) =>
    <Now key={one.side} room={room} side={one.side} doing={one.doing} />);
  const draw = (row: Row) => {
    switch (row.kind) {
      case "event": {
        const what = row.line.body.what;
        return <Note key={row.key} at={what === "connected" || what === "started" ? row.line.at : undefined}>{eventWords(room, row.line)}{room.paused === row.line.id && <RoomAnswer room={room.id} line={row.line.id} resume />}</Note>;
      }
      case "goal": return <SharedGoal key={row.key} room={room} task={row.task} />;
      case "ask": return <Fragment key={row.key}><RollCall room={room} line={row.line} />{peerActivity(row.line.id)}</Fragment>;
      case "said": {
        const person = personOf(room, row.line.side);
        const line = row.line;
        const replyTargetId = line.reply_to;
        const answerTargetId = !replyTargetId && line.body.answers ? line.body.answers : undefined;
        const targetId = replyTargetId ?? answerTargetId;
        const quoted = targetId ? lineById.get(targetId) : undefined;
        const caller = quoted && personOf(room, quoted.side);
        const showQuote = Boolean(replyTargetId) || Boolean(quoted && caller && quoted.seq && line.seq && quoted.seq + 1 < line.seq);
        const quote = showQuote && targetId
          ? quoted && caller
            ? { id: quoted.id, name: quoted.assistant ? caller.assistant : caller.name, text: quoteText(quoted) }
            : { id: targetId, name: "", text: "" }
          : undefined;
        const mentions = line.human_mentions !== undefined ? roomMentionTargets(room, line.human_mentions) : baseMentions;
        return person && <Fragment key={row.key}>
          <Said room={room.id} line={line} person={person} mine={row.mine} joins={row.joins} card={row.card} quote={quote} mentions={mentions} onReply={replyHandler} onJump={jumpToLine} narrow={narrow} waitsFor={away && keeper?.name} />
          {peerActivity(line.id)}
        </Fragment>;
      }
      case "newer": {
        const person = personOf(room, row.line.side);
        return <Note key={row.key}>{t("rooms.newer", { name: (row.line.assistant ? person?.assistant : person?.name) ?? "" })}</Note>;
      }
      case "activity": return own && <Activity key={`${own.mid}/${own.sid}:${row.key}`} row={row} room={room} own={own} narrow={narrow} />;
      case "fold": return <Fold key={row.key} row={row} room={room} own={own} narrow={narrow} revealLine={revealLine} mentions={baseMentions} />;
      case "private": return <PrivateBox key={row.key} room={room} row={row} own={own} narrow={narrow} batchFooter={row === latestQuestions} />;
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
        <div className="relative min-h-0 flex-1">
          <div ref={scroller} onScroll={onScroll} data-room-scroll
            onClickCapture={(event) => {
              const trigger = (event.target as Element).closest("[data-activity] [aria-expanded]");
              if (trigger) hold(trigger);
            }}
            className="h-full overflow-y-auto overscroll-contain scroll-pt-ring scroll-pb-fade-end [overflow-anchor:none]">
            <div ref={content} role="log" aria-label={t("rooms.lines")} aria-busy={talk.loading || undefined} className={cx(narrow ? "px-3" : "chat-column", "relative flex flex-col gap-3 pt-3.5 pb-fade-end sm:gap-4 sm:pt-5",
              !rows.some((row) => row.kind === "goal" || row.kind === "activity") && "min-h-full justify-end")}>
              {!talk.lines.length && talk.loading && <span className="self-center"><Spinner size={16} /></span>}
              {rows.map(draw)}
              {room.now?.filter((one) => (one.side === room.me || !one.answers) && !shownInTimeline(one)).map((one) => <Now key={one.side} room={room} side={one.side} doing={one.doing} />)}
              {/* over the content: taking room of its own would push what is read down */}
              {talk.loadingOlder && <span className="pointer-events-none absolute inset-x-0 top-0.5 flex justify-center"><Spinner size={14} /></span>}
            </div>
          </div>
          <ScrollFade surface={narrow ? "canvas" : "page"} />
        </div>
      </ChatContext.Provider>
      {talk.error && <ErrorNotice compact role="alert" className="mx-3 mb-2 shrink-0" message={talk.error}
        actions={<Button tone="quiet" size="sm" onClick={talk.retry}>{t("rooms.try_again")}</Button>} />}
    </>
  );
}
