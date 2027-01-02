// The lines of a shared chat without its box, for the chat's page and for the quick look beside another page. It reads them
// itself, with the owner's private conversation about the chat merged in by time, fills the height it is given, scrolls, and
// marks what is on screen as read.
import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { useAway } from "../../lib/decision-echo";
import { clock } from "../../lib/format";
import { useMissionPart } from "../../lib/mission-store";
import { openChatBeside } from "../../lib/panel";
import { plainMarkdown } from "../../lib/plain-markdown";
import { roomMentionTargets } from "../../lib/room-mentions";
import { questionOf, readOlder, saidText, useRoomTalk, type TalkLine } from "../../lib/room-talk";
import { isGroup, markSeen, partnerOf, personOf, useRoom, useRoomReadSeq } from "../../lib/rooms";
import { emptyTaskIndex } from "../../lib/tasks";
import type { RoomRow } from "../../lib/types";
import { usePageVisible } from "../../lib/use-page-visible";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { Button, Collapse, cx, Spinner, toast } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { useAnimatedPresence } from "../../ui/motion";
import { ScrollFade } from "../../ui/ScrollFade";
import { scrollBehavior } from "../../ui/stream/motion";
import { ChatContext, type ChatContextValue } from "../chat/chat-context";
import { useUnreadBoundary, useUnreadPages, useUnreadRange } from "../chat/UnreadBoundary";
import { eventWords, Fold, Note, PrivateBox, Said, Working, type HeldLine } from "./ChatRows";
import { setRoomReply } from "./drafts";
import { LineCard } from "./LineCard";
import { PrivateFeed, type PrivateChat } from "./PrivateFeed";
import { RoomAnswer } from "./RoomAnswer";
import { asksMe } from "./GoalParts";
import { RoomCard } from "./RoomCard";
import { RollCall } from "./RollCall";
import { Strip } from "./Strip";
import { timeline, underItsOwn, type Block, type Row } from "./timeline";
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
  const atEnd = useRef(true);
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
  const group = isGroup(room);
  // A row says that an assistant is done before the words it ended with are read. Until then it stands where they will.
  const now = useRef(room.now);
  if (!talk.behind) now.current = room.now;
  // one that asks its owner waits for them, and its question says so
  const atWork = new Set(now.current?.flatMap((one) => one.doing === "asking" ? [] : one.side));
  // what everybody sees of our assistant is not said once more in private
  const publicly = atWork.has(room.me);
  const blocks = useMemo(() => own?.blocks.filter((block) => !publicly || block.kind !== "working") ?? NO_BLOCKS, [own?.blocks, publicly]);
  // Only numbered public messages and questions count. The owner's assistant is another sender.
  const read = useRoomReadSeq(room);
  const incoming = useMemo(() => talk.lines.filter((line) =>
    (line.kind === "said" || line.kind === "ask") && (line.side !== room.me || line.assistant)
    && line.seq && line.seq > read), [talk.lines, room.me, read]);
  const newest = incoming.at(-1)?.seq;
  const visible = usePageVisible();
  const onScreen = () => visible && !scroller.current?.closest("[inert], [hidden]");
  const range = useUnreadRange(room.id, talk.current ? newest ?? read : undefined,
    read, room.unread > 0, () => atEnd.current && onScreen());
  const after = range.after;
  const open = room.last_read_seq !== undefined && room.unread > 0 && after !== undefined;
  const firstSeq = talk.lines.find((line) => line.seq !== undefined)?.seq;
  const before = after !== undefined && open && talk.more && firstSeq !== undefined && firstSeq > after + 1
    && incoming.length < room.unread ? firstSeq : undefined;
  const resume = useUnreadPages(open, talk.current ? before : undefined, talk.loadingOlder, talk.older);
  const start = useMemo(() => {
    if (!open || after === undefined || before !== undefined) return undefined;
    const pending = incoming.filter((line) => line.seq! > after);
    const first = pending[0]?.id;
    return first ? { id: first, row: first, count: pending.length } : undefined;
  }, [open, after, before, incoming]);
  const unread = useUnreadBoundary(scroller, start, (marker) => {
    atEnd.current = false;
    marker.scrollIntoView({ block: "start", behavior: scrollBehavior() });
  }, resume);
  const boundary = unread.anchor?.id;
  const rows = useMemo(() => {
    const cards = needs.map((need): Block => ({
      kind: "question", id: `question:${need.action.id}`, need: need.key, ts: need.at ? new Date(need.at).toISOString() : undefined,
    }));
    return timeline(talk.lines, [...blocks, ...cards], room.me, talk.more, group, boundary);
  }, [talk.lines, blocks, needs, room.me, talk.more, group, boundary]);
  /** The last message of each assistant. */
  const saidLast = useMemo(() => new Map(talk.lines.flatMap((line) => line.assistant ? [[line.side, line.id]] : [])), [talk.lines]);
  const latestQuestions = rows.findLast((row) => row.kind === "private" && row.blocks.some((block) => block.kind === "question"));

  const onEnd = useCallback(() => {
    if (visible && talk.current && range.observed && before === undefined && unread.canRead
      && newest && room.unread > 0 && !scroller.current?.closest("[inert], [hidden]")) markSeen(room, newest);
  }, [visible, talk.current, range.observed, before, unread.canRead, newest, room]);
  const { onScroll } = useFollow({ scroller, content, first: rows[0]?.key ?? "", older: talk.older, more: talk.more, onEnd, atEnd });
  // The shell can uncover a mounted conversation without changing the room.
  useEffect(() => { if (atEnd.current) onEnd(); });

  // A page of public turns can contain no private messages. Page by transcript coverage.
  const oldest = talk.lines[0]?.at, oldestOwn = own?.oldest;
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

  // Keep the column above the veil until the last frame of its exit.
  const [held, setHeld] = useState<HeldLine & { closing?: boolean }>();
  const target = held && !held.closing && replyHandler ? lineById.get(held.id) : undefined;
  const veil = useAnimatedPresence(Boolean(target));
  useLayoutEffect(() => { if (!veil.mounted) setHeld(undefined); }, [veil.mounted]);
  const dismiss = useCallback(() => setHeld((line) => line && { ...line, closing: true }), []);

  const draw = (row: Row) => {
    switch (row.kind) {
      case "unread": return <Fragment key={row.key}>{unread.divider}</Fragment>;
      case "event": {
        const what = row.line.body.what;
        return <Note key={row.key} at={what === "connected" || what === "started" ? row.line.at : undefined}>{eventWords(room, row.line)}{room.paused === row.line.id && <RoomAnswer room={room.id} line={row.line.id} resume />}</Note>;
      }
      case "goal": return <RoomCard key={row.key} goal={{ room, task: row.task }} title={row.task.title} state={row.task.state}
        needsYou={asksMe({ room, task: row.task })} onOpen={() => openChatBeside(room.id, "tasks", row.key)}
        className={cx("w-full", !narrow && "sm:mr-10.5 sm:w-fit sm:max-w-[78%] sm:self-end")} />;
      case "ask": return <RollCall key={row.key} room={room} line={row.line} />;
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
        return person && <Said key={row.key} room={room} line={line} person={person} mine={row.mine} joins={row.joins} card={row.card} quote={quote} mentions={mentions} onReply={replyHandler} onHold={setHeld} lifted={held?.id === line.id} onJump={jumpToLine} narrow={narrow} waitsFor={away && keeper?.name} />;
      }
      case "newer": {
        const person = personOf(room, row.line.side);
        return <Note key={row.key}>{t("rooms.newer", { name: (row.line.assistant ? person?.assistant : person?.name) ?? "" })}</Note>;
      }
      case "fold": return <Fold key={row.key} row={row} room={room} narrow={narrow} revealLine={revealLine} mentions={baseMentions} />;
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
          <div ref={scroller} onScroll={onScroll} data-room-scroll className="h-full overflow-y-auto overscroll-contain scroll-pt-ring scroll-pb-fade-end [overflow-anchor:none]">
            <div ref={content} role="log" aria-label={t("rooms.lines")} aria-busy={talk.loading || undefined} className={cx(narrow ? "px-3" : "chat-column", "room-log relative flex min-h-full flex-col justify-end pt-3.5 pb-fade-end sm:pt-5")}>
              {!talk.lines.length && talk.loading && <span className={cx("self-center", !rows.length && "my-auto")}><Spinner size={16} /></span>}
              {rows.map(draw)}
              {/* the room over each folds with it. A message of its own takes its place at once, as another key */}
              {rows.length > 0 && (
                <div className="-mt-(--between)">
                  {room.people.map((person, i) => (
                    <Collapse key={`${person.side}:${saidLast.get(person.side) ?? ""}`} open={atWork.has(person.side)} lazy>
                      <div className="pt-(--between)">
                        <Working room={room.id} person={person} mine={person.side === room.me} narrow={narrow}
                          joins={underItsOwn(rows.at(-1), person.side) && !room.people.slice(0, i).some((before) => atWork.has(before.side))} />
                      </div>
                    </Collapse>
                  ))}
                </div>
              )}
              {/* over the content: taking room of its own would push what is read down */}
              {talk.loadingOlder && <span className="pointer-events-none absolute inset-x-0 top-0.5 flex justify-center"><Spinner size={14} /></span>}
            </div>
          </div>
          {unread.pill}
          <ScrollFade surface={narrow ? "canvas" : "page"} />
          {veil.mounted && <div ref={veil.ref} className={cx("room-veil", narrow && "[--ground:var(--canvas)]")}
            onMouseDown={(event) => event.preventDefault()} onClick={dismiss} />}
          <LineCard room={room} target={held && target && { ...held, line: target }} stage={scroller} onClose={dismiss} onReply={onReply} />
        </div>
      </ChatContext.Provider>
      {talk.error && <ErrorNotice compact role="alert" className="mx-3 mb-2 shrink-0" message={talk.error}
        actions={<Button tone="quiet" size="sm" onClick={talk.retry}>{t("rooms.try_again")}</Button>} />}
    </>
  );
}
