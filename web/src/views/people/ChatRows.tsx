// The rows of a shared chat. Sides tell whose words they are: the owner and their assistant on the right, the colleague and
// theirs on the left. Shapes tell who: a person speaks in a filled bubble under a round picture, an assistant writes on paper
// under its face. Only private exchanges and owner decisions share a dashed frame.
import { memo, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { hanLang } from "../../lib/fonts";
import { formatList, t } from "../../i18n";
import { addLocalFiles } from "../../lib/composer-files";
import { imageURL } from "../../lib/api";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { entryFailure, discardOutbox, retryOutbox, sendToSession, type OutboxEntry } from "../../lib/outbox";
import { roomMentionTargets, type RoomMentionTarget } from "../../lib/room-mentions";
import { partnerOf, personOf, roomName, whoseAssistant } from "../../lib/rooms";
import { localRoomFiles, saidText, sayAgain, sendAnyway, takeBack, type RoomCard as Card, type TalkLine } from "../../lib/room-talk";
import { sameValue } from "../../lib/stable-lines";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { sendDraft } from "../../lib/drafts";
import { errorText } from "../../lib/api";
import { Button, Collapse, cx, Spinner, toast, useNow } from "../../ui/atoms";
import { useReactions } from "../../lib/reactions";
import { ReactionPills, useReactionPicker } from "../../ui/MessageReactions";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Markdown } from "../../ui/Markdown";
import { AnsweredCard } from "../chat/AnsweredInteractions";
import { RoomAvatar, RoomFace } from "./parts";
import { RoomAttachments } from "./RoomAttachments";
import { RoomCard } from "./RoomCard";
import { RoomQuestions } from "./RoomQuestions";
import { setRoomReply, sharedDraft } from "./drafts";
import type { Row, Words } from "./timeline";

/** What the rows need of the owner's private conversation. */
interface PrivateHandles {
  mid: string;
  sid: string;
}

/** Says that nobody but the owner of this screen sees what follows. */
const OnlyYou = ({ at }: { at?: string }) => (
  <span className="flex items-center gap-2 border-b border-line/60 pb-1.5">
    <span className="inline-flex min-w-0 items-center gap-1 text-label font-medium text-ink-3"><Icon name="lock" size={12} className="shrink-0" />{t("rooms.only_you")}</span>
    {at && <time dateTime={at} className="ml-auto text-label text-ink-3 tabular-nums">{clock(at)}</time>}
  </span>
);

const Under = ({ children, ...data }: { children: ReactNode } & Record<`data-${string}`, string>) => (
  <span {...data} className="flex max-w-full flex-wrap items-center gap-x-2 gap-y-0.5 px-0.5 text-label text-ink-3">{children}</span>
);
const Press = ({ onClick, children, ...data }: { onClick: () => void; children: string } & Record<`data-${string}`, string>) => (
  <button type="button" onClick={onClick} {...data} className="touch-hit rounded-chip font-medium text-ink-2 focus-ring hover:text-ink">{children}</button>
);

/** Takes a line of ours back, and puts its words (and any reply target) back in the box. */
function withdraw(room: string, line: TalkLine, quote?: { id: string; name: string; text: string }) {
  const words = saidText(line);
  takeBack(room, line.id).then((taken) => {
    if (!taken) return;
    const files = localRoomFiles(line);
    if (files) addLocalFiles(sharedDraft(room), files);
    if (words) sendDraft(sharedDraft(room), { type: "unsent", text: words });
    if (line.body.room_task_id) setRoomReply(room, { id: line.body.room_task_id, name: t("rooms-tasks.detail"), text: "", task: line.body.room_task_id });
    else if (line.reply_to && quote?.name) setRoomReply(room, { id: quote.id, name: quote.name, text: quote.text });
  }, (e) => toast(errorText(e), "error"));
}

/** The five seconds in which a line of ours can still be taken back. */
function Leaving({ at, onTake }: { at: string; onTake: () => void }) {
  const seconds = Math.min(5, Math.ceil((Date.parse(at) - Date.now()) / 1000));
  useNow(250, seconds > 0);
  if (seconds <= 0) return <Under data-sending="">{t("rooms.sending")}</Under>;
  return (
    <Under data-leaves="">
      <span className="flex items-center gap-1 tabular-nums"><Icon name="clock" size={11} /><span aria-hidden>{t("rooms.goes_out", { seconds })}</span><span className="sr-only">{t("rooms.goes_out_soon")}</span></span>
      <Press data-take-back="" onClick={onTake}>{t("rooms.take_back_line")}</Press>
    </Under>
  );
}

function Reply({ text, untrusted, mentions }: { text: string; untrusted: boolean; mentions?: readonly RoomMentionTarget[] }) {
  const ref = useRef<HTMLDivElement>(null);
  const [long, setLong] = useState(false);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const body = ref.current!;
    const prose = body.querySelector<HTMLElement>(".prose-j") ?? body;
    const measure = () => {
      const lh = parseFloat(getComputedStyle(prose).lineHeight) || 23;
      setLong(body.scrollHeight > lh * 6 + 2);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(body);
    return () => observer.disconnect();
  }, [text]);
  const clipped = long && !open;
  return <>
    <div data-reply ref={ref} onFocus={() => clipped && setOpen(true)} className={clipped ? "max-h-[6lh] overflow-clip" : ""} style={clipped ? { maskImage: "linear-gradient(to bottom, black 76%, transparent)" } : undefined}><Markdown text={text} lineBreaks untrusted={untrusted} roomMentions={mentions} /></div>
    {long && <button type="button" className="touch-hit mt-0.5 h-7 rounded-chip text-label font-medium text-ink-2 hover:underline" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? "rooms.reply_less" : "rooms.reply_more")}</button>}
  </>;
}

interface SpeechProps {
  room: string;
  person: RoomPerson;
  /** Their assistant speaks, not they. */
  assistant: boolean;
  mine: boolean;
  /** Under a line of the same speaker, which has the picture and the name. */
  joins: boolean;
  narrow?: boolean;
  /** The whole width on a phone. */
  full?: boolean;
  /** At the end of the name's line. */
  tools?: ReactNode;
  beside?: ReactNode;
  children: ReactNode;
}

/** Where somebody speaks: beside it their picture, over it their name and, for an assistant, whose it is. */
function Speech({ room, person, assistant, mine, joins, narrow: stacked, full, tools, beside, children, ...data }: SpeechProps & Record<`data-${string}`, string>) {
  const author = assistant ? person.assistant : person.name;
  return (
    <div {...data} data-side={mine ? "ours" : "theirs"} className={cx("group/said flex min-w-0 flex-col gap-1", !stacked && "sm:flex-row sm:items-start sm:gap-2.5", mine ? cx("items-end", !stacked && "sm:flex-row-reverse") : "items-start", joins && (stacked ? "-mt-1.5" : "-mt-1.5 sm:-mt-2.5"))}>
      {!stacked && <span className="hidden w-8 shrink-0 sm:block">{!joins && (assistant ? <RoomFace room={room} person={person} size={32} /> : <RoomAvatar room={room} person={person} size={32} />)}</span>}
      <div className={cx("flex min-w-0 flex-col gap-1", full ? (stacked ? "w-full" : "w-full sm:w-auto sm:max-w-[78%]") : cx(mine ? "max-w-[90%]" : "max-w-[92%]", !stacked && "sm:max-w-[78%]"), mine ? "items-end" : "items-start")}>
        {!joins ? (
          <span className={cx("flex max-w-full min-w-0 items-center justify-between gap-2 px-0.5 text-label", full && (stacked ? "w-full" : "w-full sm:w-auto"), !stacked && "sm:justify-start", mine && "flex-row-reverse")}>
            <span className={cx("flex min-w-0 items-center gap-1.5", mine && "flex-row-reverse")}>
              <span className={cx("flex shrink-0", !stacked && "sm:hidden")}>{assistant ? <RoomFace room={room} person={person} size={16} /> : <RoomAvatar room={room} person={person} size={18} />}</span>
              <span lang={hanLang(author)} className="min-w-0 shrink truncate font-semibold text-ink">{author}</span>
              <span className="min-w-0 shrink-[999] truncate text-ink-3 empty:hidden">{assistant ? mine ? t("rooms.your_assistant") : whoseAssistant(person) : mine ? t("rooms.you") : ""}</span>
            </span>
            {tools && <span className={cx("flex shrink-0 items-center gap-1 pointer-coarse:gap-5", mine && "flex-row-reverse")}>{tools}</span>}
          </span>
        ) : <span lang={hanLang(author)} className="sr-only">{author}</span>}
        {children}
      </div>
      {beside}
    </div>
  );
}

const BUBBLE = "max-w-full rounded-[16px] text-[length:var(--chat-secondary)] leading-[1.55] [overflow-wrap:anywhere] sm:leading-[1.6]";
/** An assistant writes on paper. */
const PAPER = "bg-surface px-3 py-2 shadow-hairline sm:px-3.5";
const corner = (mine: boolean) => mine ? "rounded-tr-[6px]" : "rounded-tl-[6px]";

/** The mark and the word of all work under way, and nothing of what is done (the owner's asks, 2026-12-30 and 2026-12-31). */
function AtWork({ className }: { className?: string }) {
  const online = useStore((s) => s.conn === "online");
  return <span className={cx("flex items-center gap-2 text-ink-2", className)}><Spinner size={13} still={!online} />{stateName("working")}</span>;
}

/** An assistant at work for everybody: its next message, before there are words. */
export const Working = ({ room, person, mine, joins, narrow }: Pick<SpeechProps, "room" | "person" | "mine" | "joins" | "narrow">) => (
  <Speech data-now={person.side} room={room} person={person} assistant mine={mine} joins={joins} narrow={narrow}>
    <AtWork className={cx(BUBBLE, PAPER, corner(mine))} />
  </Speech>
);

interface SaidProps {
  room: RoomRow;
  line: TalkLine;
  person: RoomPerson;
  mine: boolean;
  joins: boolean;
  card?: Card;
  quote?: { id: string; name: string; text: string };
  mentions?: readonly RoomMentionTarget[];
  onReply?: (line: TalkLine) => void;
  onJump?: (lineId: string) => void;
  narrow?: boolean;
  /** The other side cannot be reached: what has not left waits for them. */
  waitsFor?: string;
}

/** Somebody's line: a person's words, an assistant's, or a task's card. */
export const Said = memo(function Said({ room: chat, line, person, mine, joins, card, quote, mentions, onReply, onJump, narrow, waitsFor }: SaidProps) {
  const room = chat.id;
  const reactions = useReactions(chat, line.seq && !card ? line.id : undefined);
  const assistant = Boolean(line.assistant);
  const waits = mine && line.seq === undefined && !line.held && !line.sending && Boolean(waitsFor);
  const held = Boolean(line.held === "five_seconds" || line.sending || waits);
  const canReply = Boolean(onReply && !card && line.seq !== undefined && !line.held && !line.sending);
  const { trigger, picker } = useReactionPicker(canReply ? reactions : undefined);
  let under: ReactNode = null;
  if (line.held === "five_seconds" && line.leaves_at) under = <Leaving at={line.leaves_at} onTake={() => withdraw(room, line, quote)} />;
  else if (line.sending?.uncertain) under = <Under><span>{t("lib-outbox.delivery_unknown")}</span><Press data-take-back="" onClick={() => withdraw(room, line, quote)}>{t("rooms.take_back_line")}</Press></Under>;
  else if (line.sending?.failed) under = <Under data-failed=""><span className="text-red">{t("rooms.not_sent", { why: line.sending.failed })}</span><Press onClick={() => sayAgain(line.id)}>{t("rooms.try_again")}</Press><Press data-take-back="" onClick={() => withdraw(room, line, quote)}>{t("rooms.take_back_line")}</Press></Under>;
  else if (line.sending) under = <Under data-sending=""><span role="status">{line.sending.progress === undefined ? t("rooms.sending")
    : line.sending.progress === 100 ? t("chat-composer.file_saving") : t("rooms.upload_progress", { percent: line.sending.progress })}</span>{!line.sending.busy && <Press data-take-back="" onClick={() => withdraw(room, line, quote)}>{t("rooms.take_back_line")}</Press>}</Under>;
  else if (waits) under = <Under data-waits=""><span className="flex items-center gap-1"><Icon name="clock" size={11} className="text-status-waiting" />{t("rooms.waits_for", { person: waitsFor! })}</span><Press data-take-back="" onClick={() => withdraw(room, line, quote)}>{t("rooms.take_back_line")}</Press></Under>;
  else if (line.body.decided === true) under = <Under><span className="flex min-w-0 items-start gap-1"><Icon name="check" size={11} className="mt-[3px] shrink-0" /><span className="min-w-0 [overflow-wrap:anywhere]">{mine ? t("rooms.decided_me") : t("rooms.decided_them", { person: person.name })}</span></span></Under>;
  const stacked = Boolean(narrow);
  return (
    <Speech data-line={line.id} data-said={assistant ? "assistant" : "person"} room={room} person={person} assistant={assistant} mine={mine} joins={joins} narrow={stacked} full={assistant || Boolean(card)}
      tools={<>
        <time dateTime={line.at} className="text-ink-3 tabular-nums">{clock(line.at)}</time>
        {trigger}
        {canReply && (
          <button type="button" data-room-reply-trigger={line.id} data-reply-slot="inline" aria-label={t("rooms.reply_action")} title={t("rooms.reply_action")} onClick={() => onReply!(line)}
            className={cx("touch-hit flex size-5 items-center justify-center rounded-full text-ink-3 transition-[color,background-color,opacity] duration-(--dur-touch) focus-ring hover:bg-hover-2 hover:text-ink",
              !stacked && "sm:hidden",
              stacked && "[@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover/said:opacity-100 focus-visible:opacity-100")}>
            <Icon name="cornerUpLeft" size={12} />
          </button>
        )}
      </>}
      beside={<>
        {!stacked && canReply && (
          <div className={cx("hidden shrink-0 items-center sm:flex", joins ? "sm:mt-1" : "sm:mt-6")}>
            {joins && trigger}
            <button type="button" data-room-reply-trigger={line.id} data-reply-slot="side" aria-label={t("rooms.reply_action")} title={t("rooms.reply_action")} onClick={() => onReply!(line)}
              className={cx("touch-hit flex size-7 shrink-0 items-center justify-center rounded-full text-ink-3 transition-[opacity,background-color,color] duration-(--dur-touch) focus-ring hover:bg-hover-2 hover:text-ink",
                "[@media(hover:hover)]:pointer-events-none [@media(hover:hover)]:opacity-0 group-hover/said:pointer-events-auto group-hover/said:opacity-100 focus-visible:pointer-events-auto focus-visible:opacity-100")}>
              <Icon name="cornerUpLeft" size={13} />
            </button>
          </div>
        )}
        {picker}
      </>}>
      {card ? <RoomCard task={mine ? line.todo_id : undefined} title={card.title} state={card.state} onOpen={mine && line.todo_id ? () => openTask(line.todo_id!) : undefined} className={cx(corner(mine), stacked ? "w-full" : "w-full sm:w-auto")} /> : (
        <div data-held={held || undefined} className={cx("room-prose text-ink", BUBBLE, corner(mine), assistant && cx("room-written", stacked ? "w-full" : "w-full sm:w-auto"), held ? "room-private px-[11px] py-[7px] sm:px-[13px]" : assistant ? PAPER : "bg-user-bubble px-3 py-2 sm:px-3.5")}>
          {quote && (
            <blockquote data-reply-quote={quote.id} className="mb-1.5 max-w-full">
              <button type="button" onClick={() => onJump?.(quote.id)}
                aria-label={quote.name ? t("rooms.jump_to_quoted", { name: quote.name }) : t("rooms.jump_to_earlier")}
                className={cx(
                  "touch-hit group/quote flex max-w-full min-w-0 items-center gap-1.5 rounded-chip border-l-2 border-line-strong py-1 pr-2 pl-2 text-left text-label transition-colors duration-(--dur-touch) focus-ring",
                  assistant ? "bg-inset hover:bg-hover" : "bg-page hover:bg-surface dark:bg-inset dark:hover:bg-hover",
                )}>
                <Icon name="cornerUpLeft" size={11} className="shrink-0 text-ink-3" />
                {quote.name ? (
                  <>
                    <span lang={hanLang(quote.name)} className="shrink-0 font-medium text-ink-2 group-hover/quote:text-ink">{quote.name}</span>
                    {quote.text && <span lang={hanLang(quote.text)} className="min-w-0 truncate text-ink-3">{quote.text}</span>}
                  </>
                ) : <span className="min-w-0 truncate text-ink-3">{t("rooms.quoted_earlier")}</span>}
              </button>
            </blockquote>
          )}
          {saidText(line) && (assistant ? <Reply text={saidText(line)} untrusted={!mine} mentions={mentions} /> : <Markdown text={saidText(line)} lineBreaks untrusted={!mine} roomMentions={mentions} />)}
          <RoomAttachments room={room} line={line} />
        </div>
      )}
      {reactions && <ReactionPills value={reactions} right={mine} />}
      {under}
      {canReply && joins && (
        <span className={cx("flex items-center gap-4 px-0.5", !stacked && "sm:hidden")}>
          {trigger}
          <button type="button" data-room-reply-trigger={line.id} data-reply-slot="inline" aria-label={t("rooms.reply_action")} title={t("rooms.reply_action")} onClick={() => onReply!(line)}
            className={cx("touch-hit flex size-5 items-center justify-center rounded-full text-ink-3 transition-[color,background-color,opacity] duration-(--dur-touch) focus-ring hover:bg-hover-2 hover:text-ink",
              stacked && "[@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover/said:opacity-100 focus-visible:opacity-100")}>
            <Icon name="cornerUpLeft" size={12} />
          </button>
        </span>
      )}
    </Speech>
  );
}, (a, b) => a.room.id === b.room.id && sameValue(a.room.people, b.room.people) && sameValue(a.quote, b.quote) && sameValue(a.mentions, b.mentions) && Boolean(a.onReply) === Boolean(b.onReply) && Boolean(a.onJump) === Boolean(b.onJump) && a.line === b.line && a.mine === b.mine && a.joins === b.joins && a.narrow === b.narrow && a.waitsFor === b.waitsFor
  && a.card?.state === b.card?.state && a.card?.title === b.card?.title && sameValue(a.person, b.person));

const PrivateLine = ({ room, me, words, own, at, narrow, children }: { room: string; me: RoomPerson; words: Words; own?: PrivateHandles; at?: string; narrow?: boolean; children?: ReactNode }) => {
  const label = words.by === "owner" ? (me.name || t("rooms.you")) : words.by === "assistant" ? me.assistant : "";
  return (
    <div
      data-private-words={words.by}
      className={cx("grid min-w-0 items-center gap-x-1.5 gap-y-1 text-ink", at ? "grid-cols-[auto_minmax(0,1fr)_auto]" : "grid-cols-[auto_minmax(0,1fr)]", !narrow && "sm:items-start sm:gap-x-2")}
    >
      {words.by === "owner" ? <span className={cx("flex shrink-0", !narrow && "sm:mt-[3px]")}><RoomAvatar room={room} person={me} size={16} /></span>
        : words.by === "assistant" ? <span className={cx("flex shrink-0", !narrow && "sm:mt-[3px]")}><RoomFace room={room} person={me} size={16} /></span>
        : <Icon name="info" size={13} className={cx("ml-px shrink-0 text-ink-3", !narrow && "sm:mt-1")} />}
      {label && <span className={cx("min-w-0 truncate text-label font-medium text-ink-2", !narrow && "sm:hidden")}>{label}</span>}
      {at && <time dateTime={at} className="col-start-3 row-start-1 shrink-0 text-label text-ink-3 tabular-nums">{clock(at)}</time>}
      <div className={cx(
        "room-private-prose min-w-0 [overflow-wrap:anywhere]",
        label ? cx("col-span-full", !narrow && "sm:col-span-1 sm:col-start-2 sm:row-start-1") : "col-start-2 row-start-1",
        words.by === "note" && "text-ink-3",
      )}>
        {words.text && <Markdown text={words.text} lineBreaks mid={own?.mid} />}
        {children}
        {own && words.images?.length ? (
          <span className="mt-1.5 flex flex-wrap gap-1.5">
            {words.images.map((item) => <img key={item.id} alt="" src={item.image?.data ? `data:${item.image.mime};base64,${item.image.data}` : imageURL(own.mid, own.sid, item.id)} className="size-16 rounded-chip object-cover" />)}
          </span>
        ) : null}
      </div>
    </div>
  );
};

/** The owner and their assistant, in the middle of a shared chat and out of it. */
export function PrivateBox({ room, row, own, narrow, batchFooter = false }: { room: RoomRow; row: Extract<Row, { kind: "private" }>; own?: PrivateHandles; narrow?: boolean; batchFooter?: boolean }) {
  const me = room.people[0], opening = row.blocks[0].ts;
  const questions = row.blocks.filter((block) => block.kind === "question");
  const needs = new Set(questions.map((block) => block.need));
  let shownTime = opening && clock(opening);
  return (
    <div data-private className={cx("room-private flex min-w-0 flex-col gap-2.5 rounded-card px-2.5 pt-2 pb-2.5", !narrow && "sm:rounded-[14px] sm:px-3.5 sm:pt-2.5 sm:pb-3")}>
      <OnlyYou at={opening} />
      {row.blocks.map((block) => {
        const { id, ts } = block;
        switch (block.kind) {
          case "kept":
          case "words": {
            const time = ts && clock(ts);
            const at = time === shownTime ? undefined : ts;
            if (time) shownTime = time;
            return block.kind === "kept"
              ? <Kept key={id} room={room.id} me={me} line={block.line} name={roomName(room)} own={own} at={at} narrow={narrow} />
              : <PrivateLine key={id} room={room.id} me={me} words={block.words} own={own} at={at} narrow={narrow} />;
          }
          case "working": return <PrivateLine key={id} room={room.id} me={me} words={{ by: "assistant", text: "" }} narrow={narrow}><AtWork className="text-card-title leading-[1.55] sm:text-meta" /></PrivateLine>;
          case "question": return block === questions[0] && <RoomQuestions key="questions" room={room.id} needs={needs} batchFooter={batchFooter} />;
          case "answered": return <AnsweredCard key={id} card={block.card} />;
          case "unsent": return own && <Unsent key={id} room={room.id} me={me} entry={block.entry} own={own} narrow={narrow} />;
        }
      })}
    </div>
  );
}

/** A line of ours the assistant kept, or one with a secret: why, and the owner's choice. */
function Kept({ room, line, me, name, own, at, narrow }: { room: string; line: TalkLine; me: RoomPerson; name: string; own?: PrivateHandles; at?: string; narrow?: boolean }) {
  const why = line.held === "for_assistant" ? t("rooms.kept_for_assistant") : line.held === "private" ? t("rooms.kept_private") : t("rooms.kept_secret");
  const words = saidText(line);
  const forAssistant = () => takeBack(room, line.id).then((taken) => {
    if (!taken) return;
    // it was meant for the assistant: it goes there as any private message
    if (own) void sendToSession(own.mid, own.sid, { text: words });
    else sendDraft(sharedDraft(room), { type: "unsent", text: words });
  }, (e) => toast(errorText(e), "error"));
  return (
    <div data-line={line.id} data-kept={line.held} className="flex min-w-0 flex-col gap-2">
      <PrivateLine room={room} me={me} words={{ by: "owner", text: words }} own={own} at={at} narrow={narrow} />
      <RoomAttachments room={room} line={line} />
      <PrivateLine room={room} me={me} words={{ by: "assistant", text: why }} own={own} narrow={narrow} />
      <span className={cx("flex flex-wrap items-center gap-1.5", !narrow && "sm:pl-6")}>
        {line.held === "for_assistant" && !line.body.attachments?.length ? <Button size="sm" onClick={() => void forAssistant()}>{t("rooms.yes_for_you")}</Button>
          : <Button size="sm" data-take-back="" onClick={() => withdraw(room, line)}>{t("rooms.take_back_line")}</Button>}
        {line.held !== "secret" && <Button size="sm" tone="quiet" onClick={() => sendAnyway(room, line.id).catch((e) => toast(errorText(e), "error"))}>
          {line.held === "for_assistant" ? t("rooms.send_to", { name }) : t("rooms.send_anyway")}
        </Button>}
      </span>
    </div>
  );
}

/** A private message that did not go: why, to try again or to drop it. */
function Unsent({ room, me, entry, own, narrow }: { room: string; me: RoomPerson; entry: OutboxEntry; own: PrivateHandles; narrow?: boolean }) {
  return (
    <div data-failed className="flex min-w-0 flex-col gap-2">
      <PrivateLine room={room} me={me} words={{ by: "owner", text: entry.text }} own={own} narrow={narrow} />
      <Under>
        <span className="text-red">{entryFailure(entry)}</span>
        <Press onClick={() => void retryOutbox(own.mid, own.sid, entry.id)}>{t("rooms.try_again")}</Press>
        <Press onClick={() => discardOutbox(own.mid, own.sid, entry.id)}>{t("rooms.discard")}</Press>
      </Under>
    </div>
  );
}

/** What the assistants sorted out among themselves, in one line that opens. */
export function Fold({ row, room, narrow, revealLine, mentions }: { row: Extract<Row, { kind: "fold" }>; room: RoomRow; narrow?: boolean; revealLine?: { id: string; seq: number }; mentions?: readonly RoomMentionTarget[] }) {
  const [open, setOpen] = useState(false);
  const containsReveal = Boolean(revealLine && row.rows.some((inside) => inside.kind === "said" && inside.line.id === revealLine.id));
  useEffect(() => {
    if (containsReveal) setOpen(true);
  }, [containsReveal, revealLine?.seq]);
  const people = row.sides.flatMap((side) => personOf(room, side) ?? []);
  const title = people.length > 2 ? t("rooms.talked_group", { count: people.length })
    : people.length > 1 ? t("rooms.talked", { first: people[0].assistant, second: people[1].assistant }) : t("rooms.went_on", { name: people[0]?.assistant ?? "" });
  return (
    <div data-fold className="min-w-0">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="group touch-hit -mx-1.5 flex w-[calc(100%+12px)] min-w-0 items-center gap-2 rounded-control px-1.5 py-1 text-left text-meta text-tool-ink focus-ring-inset sm:text-[length:var(--chat-secondary)]">
        <span aria-hidden className="flex shrink-0 -space-x-1">{people.slice(0, 5).map((person) => <RoomFace room={room.id} key={person.side} person={person} size={16} />)}</span>
        <span className="min-w-0 truncate transition-colors group-hover:text-ink">{title}</span>
        <span className="shrink-0 text-label tabular-nums">{row.count}</span>
        <Chevron open={open} from="down" size={12} />
      </button>
      <Collapse open={open} lazy>
        <ul className={cx("mt-1.5 ml-1.5 flex flex-col gap-2 border-l border-line pl-2.5", !narrow && "sm:ml-2 sm:gap-1.5 sm:pl-4")}>
          {row.rows.map((inside, i) => {
            if (inside.kind !== "said") return null;
            const person = personOf(room, inside.line.side), before = row.rows[i - 1];
            // a card right after its assistant's words goes under them, without saying again whose it is
            const under = Boolean(inside.card) && before?.kind === "said" && before.line.side === inside.line.side;
            if (!person) return null;
            if (under && inside.card) {
              return (
                <li key={inside.key} data-line={inside.line.id} className={cx("-mt-0.5 min-w-0", !narrow && "sm:pl-6")}>
                  <RoomCard task={inside.mine ? inside.line.todo_id : undefined} title={inside.card.title} state={inside.card.state} onOpen={inside.mine && inside.line.todo_id ? () => openTask(inside.line.todo_id!) : undefined} className={narrow ? "w-full" : "w-full sm:w-auto"} />
                </li>
              );
            }
            return (
              <li key={inside.key} data-line={inside.line.id} className={cx("grid min-w-0 grid-cols-[16px_minmax(0,1fr)] items-center gap-x-1.5 gap-y-0.5 text-ink-2", !narrow && "sm:items-start sm:gap-x-2")}>
                <span className={cx("flex w-4 shrink-0", !narrow && "sm:mt-0.5")}><RoomFace room={room.id} person={person} size={16} /></span>
                <b className="min-w-0 truncate text-label font-medium text-ink sm:text-meta">{person.assistant}</b>
                <div className={cx("room-private-prose col-span-full min-w-0 [overflow-wrap:anywhere]", !narrow && "sm:col-span-1 sm:col-start-2")}>
                  {inside.card
                    ? <div className="mt-0.5"><RoomCard task={inside.mine ? inside.line.todo_id : undefined} title={inside.card.title} state={inside.card.state} onOpen={inside.mine && inside.line.todo_id ? () => openTask(inside.line.todo_id!) : undefined} className={narrow ? "w-full" : "w-full sm:w-auto"} /></div>
                    : <Markdown text={saidText(inside.line)} lineBreaks untrusted={!inside.mine} roomMentions={inside.line.human_mentions !== undefined ? roomMentionTargets(room, inside.line.human_mentions) : mentions} />}
                  <RoomAttachments room={room.id} line={inside.line} />
                </div>
              </li>
            );
          })}
        </ul>
      </Collapse>
    </div>
  );
}

/** What happened in the room, in words: the chat connected, a group started, somebody left it, its assistants stopped. */
export function eventWords(room: RoomRow, line: TalkLine): string {
  const what = line.body.what, them = partnerOf(room);
  const named = (side: string) => side === room.me ? t("rooms.you_object") : personOf(room, side)?.name ?? "";
  if (what === "connected" && them) return t("rooms.connected_line", { person: them.name });
  if (what === "stopped") return t("rooms.stopped");
  if (what === "started") {
    const people = formatList(room.people.filter((one) => one.side !== line.side).map((one) => named(one.side)));
    return line.side === room.me ? t("rooms.you_started", { people }) : t("rooms.started", { person: named(line.side), people });
  }
  const side = line.body.side;
  if (what === "left" && typeof side === "string") return side === room.me ? t("rooms.you_left") : t("rooms.left_group", { person: named(side) });
  return t("rooms.newer", { name: them?.name ?? named(line.side) });
}

/** A line that says what happened, and one of a kind this version cannot show. */
export function Note({ children, at }: { children: ReactNode; at?: string }) {
  return <p data-note className="self-center px-4 text-center text-label text-ink-3">{children}{at && ` · ${clock(at)}`}</p>;
}
