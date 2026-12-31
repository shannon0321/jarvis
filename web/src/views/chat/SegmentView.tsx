import type { FeedRow } from "../../lib/feed-lines";
import { hanLang } from "../../lib/fonts";
import { FeedGroupView, FeedLineView } from "../assistant/Tasks";
import { transcriptProse } from "../../lib/transcript-prose";
import { type CSSProperties, Fragment, memo, type ReactElement, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { clock } from "../../lib/format";
import { getSession, getState, useStore } from "../../lib/store";
import { withChildSessions } from "../../lib/child-cards";
import { nestingKey, withNestedSubagents } from "../../lib/tasks";
import { turnImages } from "../../lib/turn-images";
import { aboutTasks, isOwnMessage, isSupervisionWake, segmentInput, taskOf, type SegmentInput } from "../../lib/turn-input";
import { stepPosition, type Context, type Segment, type UserMessage } from "../../lib/timeline-types";
import { reportStartsWork } from "../../lib/turn-supervision";
import { usageKey } from "../../lib/turn-usage";
import type { Item } from "../../lib/types";
import { ENGINE_SWITCH_KIND } from "../../lib/engine-switch";
import { agentPlanCard, exchangeWorkSteps, failedSubagentSteps, liveSince, shareNodes, tsMs, workBlocks, workDuration, workTime, type WorkGroupNode, type WorkNode } from "../../lib/work-groups";
import { useStableValue } from "../../lib/stable-lines";
import { reconcileDispatchSteps } from "../../lib/work-actions";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { channelOf, useChannels } from "../../lib/channels";
import { splitQuotes } from "../../lib/drafts";
import { cx } from "../../ui/atoms";
import { ChannelMark, OriginMark } from "../../ui/ChannelMark";
import { openerFrom, type ExternalOrigin } from "../../lib/conversation-origins";
import { ResumedDecisions, InjectedHint, LoopTick, MergedBubble, PeerMessage } from "./Messages";
import { ModelChangeDivider } from "./ModelChangeDivider";
import { EngineSwitchDivider } from "./EngineSwitchDivider";
import { SourceMessage } from "./SourceMessage";
import { ContextGroup } from "./ContextGroup";
import { TaskRef } from "./TaskRef";
import { useInFlight } from "../cockpit/pull-out";
import { ForwardBlock, ForwardCards } from "./ForwardCard";
import { AttachedPhotos } from "./AttachedPhotos";
import { useFullText } from "./FullText";
import { FileCards } from "./FileCards";
import { Answer } from "./Answer";
import { MessageActions } from "./MessageActions";
import { composerEditText } from "../../lib/skill-mentions";
import { inlineMentionAt, linkedMentionRanges } from "../../lib/inline-mentions";
import { clickLink, linkHref } from "../../lib/links";
import { useIsLatestMessage } from "./latest-message-time";
import { QuoteStack } from "./Quote";
import { PathText } from "../../ui/PathLinks";
import { Thumb } from "./Steps";
import { useFoldScroll } from "./fold-scroll";
import { useChatContext } from "./chat-context";
import { useFreshWords } from "./fresh-words";
import { localWorkStart, StepView, WorkGroup, WorkPending, type WorkProps } from "./WorkGroup";
import { TurnImages } from "./TurnImages";
import { TurnSources } from "./TurnSources";
import { TurnChanges, turnChangesHeight } from "./TurnChanges";
import { turnChanges } from "../../lib/turn-changes";
import type { Step } from "../../lib/timeline-types";
import { useExpanded } from "./expanded";
import { useCallSeeker } from "./jump";
import { nodeItemIds } from "../../lib/chat-search";
import { useRevealTarget } from "./search-reveal";
import { TranscriptWindow } from "./transcript-window";
import { t } from "../../i18n";
import { useMessageFeedback } from "../../lib/message-send";

/** The words being written, after everything the transcript has. */
const STREAM_ROW = { kind: "stream" } as const;
/** The pictures the agent looked at, before its latest words. */
const IMAGES_ROW = { kind: "images" } as const;
type ExchangeRow = WorkNode | FeedRow | typeof STREAM_ROW | typeof IMAGES_ROW;

/** A message longer than this many lines folds to ten of them (FOLDED), with "Expand" under it (the reference client's UserMessage). */
const BUBBLE_MAX_LINES = 14;
/** Before it is measured: about this many characters to a line of the 488 px bubble. */
const CHARS_PER_LINE = 30;
/** A folded message: ten lines high, scrolling inside (the chat scrolls on at its top and end). */
const FOLDED = "max-h-[10lh] overflow-y-auto";
/** Characters to a line of a bubble narrower than any drawn (a phone's holds about 17 wide ones): a message within
 *  BUBBLE_MAX_LINES even there is short in any bubble, and is not measured. */
const NARROWEST_CHARS = 10;

/** How many lines a message takes in its bubble, by its text (the bubble measures itself once drawn). */
export function bubbleLines(text: string, perLine = CHARS_PER_LINE): number {
  return text.split("\n").reduce((n, l) => n + Math.max(1, Math.ceil([...l].length / perLine)), 0);
}

/** ModelChangeDivider's height as drawn (Chrome, 2026-11-12): its 8 px above and below, the chip's 4 px padding, 1 px
 *  border and 16.5 px line (11 px text, the inherited 1.5). The exchange's 14 px gap comes on top. */
export const MODEL_DIVIDER_HEIGHT = 42.5;
/** EngineSwitchDivider's height folded: the model change divider's row (the same 8 px above and below, and a chip of the
 *  same padding, border and 16.5 px line; its 12 px icons are shorter than the line). The handoff opened adds its own
 *  once drawn. */
export const ENGINE_DIVIDER_HEIGHT = MODEL_DIVIDER_HEIGHT;

/** What a message's address line (TaskRef) adds over its words: 24 px less its margins. */
const ADDRESS_HEIGHT = 22;

/** A finished exchange's height in px before it is first drawn (content-visibility), by
 *  its text the way bubbleLines counts it: its bubble (folded past BUBBLE_MAX_LINES), its words at 2.5 times the
 *  bubble's characters to a line (the column is wider, and Markdown's short and blank lines take less than a line), a
 *  row for each other block, and the model change divider when it has one (`modelChange`), the engine switch divider
 *  folded likewise (`engineSwitch`). Once drawn it keeps its own height. */
export function segmentHeight(user: UserMessage | undefined, nodes: ExchangeRow[], modelChange = false, engineSwitch = false): number {
  // gap: the exchange's blocks stand 14 px apart (`gap-3.5`, cindy's msg-stream-items)
  const line = 24, gap = 14, row = 28;
  const lines = user ? bubbleLines(user.text) : 0;
  let h = user ? (lines > BUBBLE_MAX_LINES ? 10 : lines) * line + 20 + (user.images.length ? 102 : 0) : 0;
  if (user && !user.continuedTask) h += aboutTasks(user).length * ADDRESS_HEIGHT;
  for (const n of nodes) h += n.kind === "step" && n.step.kind === "text" ? bubbleLines(n.step.item.text ?? "", CHARS_PER_LINE * 2.5) * line : row;
  if (modelChange) h += MODEL_DIVIDER_HEIGHT;
  if (engineSwitch) h += ENGINE_DIVIDER_HEIGHT;
  return Math.round(h + gap * Math.max(0, nodes.length + (user ? 1 : 0) + (modelChange ? 1 : 0) + (engineSwitch ? 1 : 0) - 1));
}

/** `sendState`: a message not in the transcript yet (a sending bubble, the outbox's), marked for the sync scenarios
 *  (spec/fixtures/sync); the transcript's own bubbles have none. `starting`: the first message of a conversation still
 *  starting (the new-conversation page, #1697): drawn as it will be once sent, without actions (there is nothing yet to
 *  act on) and without "Sending…" (the page says it is preparing). */
/** `onDelete`: a message only on this device (a failed send): its menu ends in Delete, and it has no Rewind (it is not in
 *  the transcript to go back to). */
export function UserBubble({ msg, mid, sid, pending, sendState, starting, onDelete }: { msg: UserMessage; mid: string; sid: string; pending?: boolean; sendState?: "sending" | "sent" | "waiting" | "failed"; starting?: boolean; onDelete?: () => void }) {
  const own = isOwnMessage(msg);
  const input = msg.client_msg_id ?? msg.id?.replace(/^(pending:|outbox:)/, "") ?? "";
  const feedback = useMessageFeedback(mid, sid, input);
  const inFlight = useInFlight(input);
  const [arrives] = useState(Boolean(pending) && !inFlight);
  // the chat's last message keeps its time on screen under the bubble (#5285); a hover shows the others' beside it
  const pinned = useIsLatestMessage(msg.ts) && !pending && !starting;
  // the message an extension opened the conversation with (#3758)
  const { opening } = useChatContext();
  const openedBy = opening && opening.id === msg.id ? opening : undefined;
  // forwards (#3899) are cards at the top of the bubble (several at once, #3838: ForwardCards), and the tasks it is about
  // its first line; the other contexts fold in the row above it
  const forwards = msg.contexts.filter((c) => c.kind === "forward");
  const contexts = msg.contexts.filter((c) => c.kind !== "forward" && !taskOf(c) && !inlineMentionAt(c, msg.text));
  const about = aboutTasks(msg);
  const words = { id: msg.id, text: msg.text, blocks: msg.contexts, about, continued: msg.continuedTask, mid, sid, own };
  return (
    <div className={cx("ml-auto flex max-w-[min(100%,488px)] min-w-0 flex-col items-end gap-1.5 pl-4 sm:pl-8", arrives && "motion-arrive")} style={inFlight ? { opacity: 0 } : undefined} data-user-bubble data-input={input || undefined} data-send-state={sendState} data-items={pending || starting ? undefined : [msg.id, ...msg.images.map((i) => i.id)].join(" ")}>
      {msg.images.length > 0 && (
        <div className="flex flex-wrap justify-end gap-1.5">
          {msg.images.map((im) => (
            <Thumb key={im.id} item={im} mid={mid} sid={sid} size={96} />
          ))}
        </div>
      )}
      {msg.photos && <AttachedPhotos paths={msg.photos} mid={mid} sid={sid} />}
      {contexts.length > 0 && <ContextGroup contexts={contexts} />}
      {msg.files && <FileCards files={msg.files} mid={mid} />}
      {(msg.text || forwards.length > 0 || about.length > 0) &&
        (starting ? (
          <BubbleText {...words} />
        ) : pending ? (
          <BubbleText {...words} pending />
        ) : (
          <MessageActions text={msg.text} editText={composerEditText(msg.contexts, msg.text)} isUser ts={msg.ts} side messageId={onDelete ? undefined : msg.id} onDelete={onDelete}
            images={msg.images} photos={msg.photos} className="max-w-full">
            <BubbleText {...words} ts={msg.ts} />
          </MessageActions>
        ))}
      {pinned && <span className="text-[11px] text-ink-3 tabular-nums" data-latest-time>{clock(msg.ts)}</span>}
      {/* a message waiting its turn says so under it; one on its way (Sending, Processing, delivery unknown) is said once,
          by the chat's status line under the last message (ChatView's data-message-feedback), not here as well */}
      {msg.queued && !pending && !starting && feedback !== "" && <span className="text-[11px] text-ink-3 whitespace-nowrap">{t("chat-segmentview.queued")}</span>}
      {!pending && !starting && <ChannelSource clientMsgId={msg.client_msg_id} openedBy={openedBy} />}
    </div>
  );
}

/** The bubble's words, folded to ten lines past fourteen; the fold scrolls (the wheel, a trackpad, a finger), with a
 *  fade at its bottom while there is more (fold-scroll.ts). `pending` (still being sent): dimmed, the same fold. A
 *  leading `> ` block ("Quote") is a folded quote card at its top instead of `>` lines (Quote.tsx). `about`: its tasks,
 *  named over the words, or by their marks alone when it is `continued` from the message above. */
function BubbleText({ id, text: full, blocks, about, continued, ts, mid, sid, own, pending }: { id: string; text: string; blocks: Context[]; about: ReturnType<typeof aboutTasks>; continued?: boolean; ts?: string; mid: string; sid: string; own: boolean; pending?: boolean }) {
  const forwards = blocks.filter((c) => c.kind === "forward");
  const fill = own ? "bg-user-bubble" : "bg-neutral-bubble";
  const split = useMemo(() => {
    const quote = splitQuotes(full);
    // A picked link in a typed "> " line belongs to the sentence, outside the folded quote card.
    if (quote && linkedMentionRanges(blocks, full).some(({ start }) => start < full.length - quote.rest.length)) return null;
    return quote;
  }, [blocks, full]);
  const text = split ? split.rest : full;
  const mentions = useMemo(() => linkedMentionRanges(blocks, text, full.length - text.length), [blocks, text, full]);
  const cwd = getSession(mid, sid)?.cwd;
  const ref = useRef<HTMLDivElement>(null);
  const [long, setLong] = useState(() => bubbleLines(text) > BUBBLE_MAX_LINES);
  const [open, setOpen] = useExpanded(`${mid}/${sid}:bubble:${id}`);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || open) return;
    // short however narrow: no layout read (opening a long chat read every bubble's, each a forced layout)
    if (bubbleLines(text, NARROWEST_CHARS) <= BUBBLE_MAX_LINES) {
      setLong(false);
      return;
    }
    // its full height in lines (a fold's scrollHeight is all of it)
    const line = parseFloat(getComputedStyle(el).lineHeight) || 24;
    setLong(el.scrollHeight / line > BUBBLE_MAX_LINES + 0.5);
  }, [text, open]);
  const folded = long && !open;
  const fold = useFoldScroll(ref, folded, [text]);
  const words = text && (
    <div
      ref={ref}
      {...fold}
      className={`text-[length:var(--chat-body)] leading-[1.6] whitespace-pre-wrap [overflow-wrap:anywhere] ${folded ? FOLDED : ""}`}
      data-folded={folded || undefined}
      lang={hanLang(text)}
      data-bubble-text
    >
      {mentions.map(({ start, end, url, task }, i) => (
        <Fragment key={start}>
          <PathText text={text.slice(mentions[i - 1]?.end ?? 0, start)} mid={mid} cwd={cwd} />
          <a href={linkHref(url)} onClick={(event) => clickLink(event, url)} data-session-mention={!task || undefined} data-task-mention={task || undefined}
            className="touch-hit rounded-chip bg-accent/14 px-1 font-medium text-accent-ink hover:underline dark:bg-accent/22">
            {text.slice(start, end)}
          </a>
        </Fragment>
      ))}
      <PathText text={text.slice(mentions.at(-1)?.end ?? 0)} mid={mid} cwd={cwd} />
    </div>
  );
  const address = about.map((task) => <TaskRef key={task.id} {...task} at={ts} short={continued} />);
  const said = continued ? <div className="flex min-w-0">{address}{words}</div> : words;
  return (
    <div className="flex max-w-full flex-col items-end gap-1" data-disclosure-anchor>
      {split || forwards?.length ? (
        <div className={`flex max-w-full flex-col gap-1.5 rounded-[16px] ${fill} px-4 py-2.5 font-sans text-ink transition-opacity duration-200 ease-(--ease-out-strong) motion-reduce:transition-none ${pending ? "opacity-60" : ""}`} title={clock(ts)} data-hit-target>
          {!continued && address}
          {forwards.length > 1 ? <ForwardCards blocks={blocks} count={forwards.length} /> : forwards.map((c, i) => <ForwardBlock key={i} c={c} />)}
          {split && <QuoteStack blocks={split.quotes} mid={mid} sid={sid} />}
          {said}
        </div>
      ) : (
        <div className={`max-w-full rounded-[16px] ${fill} px-4 py-2.5 font-sans text-ink transition-opacity duration-200 ease-(--ease-out-strong) motion-reduce:transition-none ${pending ? "opacity-60" : ""}`} title={clock(ts)} data-hit-target>
          {!continued && address}
          {said}
        </div>
      )}
      {long && (
        <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} className="rounded-[6px] px-1 py-0.5 text-[12px] font-medium whitespace-nowrap text-ink-3 transition-[color,transform] duration-150 ease-(--ease-out-strong) hover:text-ink active:scale-[0.97] motion-reduce:transition-none">
          {open ? t("chat-segmentview.collapse") : t("chat-segmentview.expand")}
        </button>
      )}
    </div>
  );
}

/** "From WeChat" under a message that came from a channel (its client_msg_id is `<channel>-…`);
 *  else, under the message an extension opened the conversation with, "From Lark /agent" / "From an extension" (#3758),
 *  its mark the opening extension's icon as on the conversation's rows and its words that extension's name while the icon
 *  is drawn (#10358). */
function ChannelSource({ clientMsgId, openedBy }: { clientMsgId?: string; openedBy?: { origin: ExternalOrigin; opened_by?: string; manager?: string } }) {
  const via = channelOf(clientMsgId, useChannels());
  // the extension whose own icon the mark draws, which the words then name (#10358)
  const [name, setName] = useState<string>();
  if (!via && openedBy) {
    return (
      <span data-opened-by={openedBy.origin} className="flex items-center gap-1.5 whitespace-nowrap text-[11px] text-ink-3">
        <OriginMark origin={openedBy.origin} size={14} decorative session={openedBy} onName={setName} />
        {openerFrom(openedBy.origin, name)}
      </span>
    );
  }
  if (!via) return null;
  return (
    <span className="flex items-center gap-1.5 whitespace-nowrap text-[11px] text-ink-3">
      <ChannelMark c={via} size={14} />
      {t("chat-segmentview.from", { name: via.name })}
    </span>
  );
}

/** A piece of the agent's words in its exchange. It fades in once when it just came in: it reads its own id
 *  (fresh-words.ts), so a new reply renders these words, not every exchange. `latest`: the exchange's latest words (the
 *  cut-short line and, with `done`, the reply bar: cindy never draws the bar while the turn runs). */
const Words = memo(function Words({ item, streaming, wasStreamed, mid, sid, latest, done, cut, usage, usageMs, ttftMs, entityRefs }: { item?: Item; streaming?: string; wasStreamed?: boolean; mid: string; sid: string; latest?: boolean; done?: boolean; cut?: boolean; usage?: string; usageMs?: number; ttftMs?: number; entityRefs?: boolean }) {
  const persisted = streaming === undefined ? item?.id : undefined;
  const fresh = useFreshWords(mid, sid, persisted);
  const bar = Boolean(done && persisted);
  return <div data-latest-text={latest || undefined} data-words><Answer item={streaming === undefined ? item : undefined} streaming={streaming} mid={mid} sid={sid} fade={persisted && !wasStreamed ? fresh : undefined} bar={bar || undefined} cut={cut} usage={bar ? usage : undefined} usageMs={bar ? usageMs : undefined} ttftMs={bar ? ttftMs : undefined} entityRefs={entityRefs || undefined} /></div>;
});

export const SegmentView = memo(function SegmentView({
  seg,
  unread,
  live,
  mid,
  sid,
  streaming: written,
  thinking,
  expandFold,
  trace,
  offscreen,
  busy,
  compacting,
  isMain,
}: {
  seg: Segment;
  unread?: import("./UnreadBoundary").UnreadMarker;
  live: boolean;
  mid: string;
  sid: string;
  /** The live words as written so far. While they grow they are the exchange's live indicator: nothing goes under them. */
  streaming?: string;
  thinking?: string;
  expandFold: (f: Item) => Promise<boolean | void>;
  /** An opened supervision round shows its original input instead of the injected hint. */
  trace?: boolean;
  /** A finished exchange before the last two: off screen it is not drawn (the `seg-cv` class). */
  offscreen?: boolean;
  /** The chat's last exchange while the chat is still at work (working, a message of yours on its way or being
   *  answered): drawn finished for a moment when a send drops the live line, its words get no reply bar yet, so the
   *  bar does not come and go (#5314). */
  busy?: boolean;
  /** The conversation is compacting its context (ChatView's progress line, the one live line then): nothing of this
   *  exchange spins meanwhile. */
  compacting?: boolean;
  /** True only for the main assistant conversation; enables inline entity references in assistant replies. */
  isMain?: boolean;
}) {
  // live words of nothing but blanks are no words yet: the stretch before them is still the one at work
  const streaming = written?.trim() ? written : undefined;
  const { subagents, tasks, scope, workflowCalls = NO_WORKFLOW_CALLS, lineStyle, children, localSendTimes } = useChatContext();
  const own = useMemo(() => exchangeWorkSteps(seg, tasks.calls), [seg, tasks.calls]);
  // the subagents its subagents launched, each a card of its own by when it started (#5030); a trace shows the calls only.
  // Keyed by what places them, not the list: that changes with every subagent's tokens and steps.
  const nesting = trace ? "" : nestingKey(subagents);
  // the child sessions that started during this exchange, each a card among its steps (#5120, lib/child-cards.ts)
  const placed = trace ? undefined : children?.get(seg.id);
  const recordedSteps = useMemo(
    () => withChildSessions(nesting ? withNestedSubagents(own, subagents) : own, placed),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [own, nesting, placed],
  );
  const steps = useMemo(() => {
    if (!thinking?.trim()) return recordedSteps;
    const tail = recordedSteps.at(-1);
    const id = `${seg.id}#live-thinking`;
    const item: Item = { id, seq: tail ? stepPosition(tail).seq + 1 : 0, kind: "thinking", role: "assistant", text: thinking };
    const step: Step = { kind: "thinking", id, item };
    return [...recordedSteps, step];
  }, [recordedSteps, seg.id, thinking]);
  const turnStart = seg.user?.ts ?? seg.actionInput?.ts ?? seg.start;
  const clientMsgId = seg.user?.client_msg_id ?? seg.actionInput?.client_msg_id;
  const localAt = clientMsgId ? localSendTimes?.get(clientMsgId) : undefined;
  const serverAt = tsMs(turnStart);
  const localClock = useMemo(() => localAt === undefined ? undefined : { localAt, serverAt }, [localAt, serverAt]);
  const agentPlan = useStableValue(useMemo(() => trace ? undefined : agentPlanCard(steps), [steps, trace]));
  // one turn: a retry anywhere in it heals a failed send or plan before it, whichever stretch of work holds either
  const calls = useStableValue(useMemo(() => reconcileDispatchSteps(steps), [steps]));
  const failedAgents = useStableValue(useMemo(() => failedSubagentSteps(steps, subagents, tasks.notes), [steps, subagents, tasks.notes]));
  // Nothing in here changes while the agent works, so the rows already drawn are left alone.
  const p = useMemo<WorkProps>(
    () => ({ mid, sid, scope, expandFold, segment: seg.id, workflowCalls, trace, turnLive: live, agentPlan, localClock, calls, turnStart, failedAgents }),
    [mid, sid, scope, expandFold, live, seg.id, workflowCalls, trace, agentPlan, localClock, calls, turnStart, failedAgents],
  );
  const last = steps.at(-1);
  // live words that are not yet the last persisted words: written after everything here
  const newWords = streaming !== undefined && (last?.kind !== "text" || last.item.text?.trimEnd() !== streaming.trimEnd());
  // at work on this exchange: not while the context is compacted, which is a line of its own
  const working = live && !compacting;
  const shared = useRef<WorkNode[]>([]);
  const input = segmentInput(seg, trace);
  const report = input.kind === "source" && isSupervisionWake(input.message) ? input.message : undefined;
  const reported = useMemo(() => report && reportStartsWork(report, steps) ? `report-${report.id}` : "", [report, steps]);
  const nodes = useMemo(() => {
    const made = workBlocks(steps, { live: working, turnStart, streaming: newWords, agentPlan: trace ? undefined : agentPlan?.todos.length ? agentPlan.id : "" });
    if (reported) {
      if (!made.length && working && !newWords) made.push({ kind: "group", id: reported, children: [], live: true, startedAt: liveSince(steps, turnStart) });
      if (made[0]?.kind === "group") Object.assign(made[0], { id: reported, seq: undefined });
    }
    return shared.current = shareNodes(shared.current, made);
  }, [steps, working, turnStart, newWords, agentPlan, trace, reported]);
  const headed = reported && nodes[0]?.kind === "group" ? nodes[0] : undefined;
  const soughtItem = useRevealTarget(scope);
  const soughtNode = useMemo(() => soughtItem ? nodes.find((n) => nodeItemIds([n]).includes(soughtItem)) : undefined, [soughtItem, nodes]);
  useCallSeeker(scope, nodes);
  // the pictures the agent looked at this turn, before its last words
  const images = useMemo(() => turnImages(seg, getState().machines.find((m) => m.id === mid)?.name), [seg, mid]);
  // One continuous answer: every piece of words stays where it was written, each stretch of work between them a row.
  // Its last words are the answer's (the reply bar once the turn is over, also with a stretch after them: a stopped
  // turn's, a child session's card); words still streaming are drawn after everything, in place of the last persisted
  // words when they are those words.
  const tail = nodes.at(-1);
  const latestWords = newWords ? undefined : lastWords(nodes);
  const rows = useMemo<ExchangeRow[]>(() => {
    const out: ExchangeRow[] = headed ? nodes.slice(1) : [...nodes];
    if (newWords) out.push(STREAM_ROW);
    if (!images.length && !seg.feed) return out;
    const at = newWords ? out.length - 1 : out.findIndex((row) => row.kind === "step" && row.step.kind === "text" && row.step.item === latestWords);
    const details: ExchangeRow[] = [...(seg.feed ?? [])];
    if (images.length) details.push(IMAGES_ROW);
    out.splice(at < 0 ? out.length : at, 0, ...details);
    return out;
  }, [nodes, headed, newWords, images, latestWords, seg.feed]);
  // Streamed words and the item they land as are one element: the item takes the stream's key, and keeps it after.
  const streamKeys = useRef<{ next: number; current?: string; items: Map<string, string> }>({ next: 0, items: new Map() }).current;
  if (newWords) streamKeys.current ??= `streaming-${streamKeys.next++}`;
  else if (streamKeys.current && latestWords) {
    if (!streamKeys.items.has(latestWords.id)) streamKeys.items.set(latestWords.id, streamKeys.current);
    streamKeys.current = undefined;
  }
  const exchangeRowId = useCallback((row: ExchangeRow) =>
    row.kind === "stream" ? streamKeys.current! : row.kind === "images" ? "turn-images" : row.kind !== "step" ? row.id
      : streamKeys.items.get(row.step.id) ?? row.step.id,
  [streamKeys]);
  // The exchange's one live indicator, at its end: its live tail stretch (the spinner in its mark's place, while it
  // works and between its calls); else its words while they are written (nothing under them); else, with its first
  // step on its way or its words just landed, a line of its own where the next stretch will come.
  const settled = useSettledWords(latestWords?.id);
  const pending = working && settled && streaming === undefined && !(tail?.kind === "group" && tail.live);
  const since = useMemo(() => (pending ? liveSince(steps, turnStart, agentPlan?.id) : undefined), [pending, steps, turnStart, agentPlan]);
  // "Sending…" is for a message still on its way in: never for a supervision wake, nor for an exchange already answered
  const applied = Boolean(seg.answer || seg.actionInput || isSupervisionWake(seg.user) || (seg.user?.rawInput?.length && !seg.user.queued));
  const liveRow = pending && <WorkPending mid={mid} sid={sid} turnStart={turnStart} applied={applied} since={since} localSince={localClock && localWorkStart(localClock, since)} />;
  const divided = Boolean(seg.modelChange);
  // the files this finished Agent exchange changed (cindy's TurnChangesCard): its own edits, never a Persona
  // conversation's (super rules 0 and 4), never while it runs, never in a supervision trace, and never when the page
  // starts inside it (no message of the user's): edits before the page would be missing from its counts
  const hasOwnerTurn = Boolean(seg.user || seg.actionInput);
  const counted = !live && !trace && lineStyle === "agents" && hasOwnerTurn;
  // the session's folder from the store, so the card follows it when it comes in after the transcript
  const cwd = useStore(() => (counted ? getSession(mid, sid)?.cwd : undefined));
  const changes = useMemo(() => (counted ? turnChanges(own, cwd) : null), [counted, own, cwd]);
  // the web pages the finished exchange used, in a Persona conversation and an Agent's alike (#9132)
  const sourced = !live && !trace && hasOwnerTurn && own.some(webStep);
  // what the finished exchange used (#5426) and how long it worked, said once under its answer
  const usage = !live && !trace ? usageKey(seg.usage) : undefined;
  const workedMs = useMemo(() => (!live && !trace && steps.some((s) => s.kind !== "text") ? workTime(steps, turnStart).ms : undefined), [live, trace, steps, turnStart]);
  // an exchange of one stretch says it on that stretch's line
  const only = nodes.filter((n) => n.kind === "group");
  const usageMs = only.length === 1 && workedMs !== undefined && only[0].ms !== undefined && workDuration(only[0].ms) === workDuration(workedMs) ? undefined : workedMs;
  const switched = Boolean(seg.engineSwitch);
  const visibleUser = input.kind === "none" || reported ? undefined : seg.user;
  const guess = useMemo(() => (offscreen ? ({ "--seg-est": `${segmentHeight(visibleUser, rows, divided, switched) + (changes ? 12 + turnChangesHeight(changes) : 0) + (sourced ? 14 + SOURCES_HEIGHT : 0)}px` } as CSSProperties) : undefined), [offscreen, visibleUser, rows, divided, switched, changes, sourced]);
  const entityRefs = Boolean(isMain && !trace) || undefined;
  const drawRow = (row: ExchangeRow) => {
    if (row.kind === "group") return <WorkGroup g={row} p={p} />;
    if (row.kind === "feed") return <FeedLineView item={row.item} undone={row.undone} />;
    if (row.kind === "rule_group") return <FeedGroupView receiptKind={row.receiptKind} items={row.items} />;
    if (row.kind === "images") return <TurnImages images={images} mid={mid} sid={sid} cwd={getSession(mid, sid)?.cwd} />;
    if (row.kind === "stream") return <Suspense fallback={null}><Words streaming={streaming} mid={mid} sid={sid} latest entityRefs={entityRefs} /></Suspense>;
    const part = row.step;
    if (part.kind !== "text") return <StepView step={part} p={p} live={live} />;
    const latest = part.item === latestWords;
    return <Suspense fallback={null}><Words
      item={part.item} streaming={latest ? streaming : undefined} wasStreamed={streamKeys.items.has(part.id)} mid={mid} sid={sid} latest={latest}
      done={(latest && !live && !busy && streaming === undefined) || undefined}
      cut={(latest && !live && seg.cut) || undefined} usage={latest ? usage : undefined} usageMs={latest ? usageMs : undefined}
      ttftMs={latest && !live && !trace ? seg.ttftMs : undefined}
      entityRefs={entityRefs}
    /></Suspense>;
  };
  return (
    <section className={offscreen ? "seg-cv flex flex-col gap-3.5" : "flex flex-col gap-3.5"} style={guess} data-segment>
      {/* the first message the conversation's new engine got (#5054): the switch divider above it, the user's words below */}
      {seg.engineSwitch && <EngineSwitchDivider sw={seg.engineSwitch} id={seg.id} item={switchItem(seg)} mid={mid} sid={sid} />}
      <SegmentInputView input={input} seg={seg} mid={mid} sid={sid} work={headed} p={p} />
      {/* the reply below came from another model than the one before it (cindy: after the message that started it) */}
      {seg.modelChange && <ModelChangeDivider from={seg.modelChange.from} to={seg.modelChange.to} />}
      {/* the words and the stretches of work between them, in the order they came; each stretch a collapsed row */}
      {/* one list for the exchange's whole life, so a row keeps its element when newer ones come and when the turn ends */}
      {rows.length > 0 && <TranscriptWindow
        scope={`${scope}rows:${seg.id}`}
        rows={rows}
        idOf={exchangeRowId}
        estimate={exchangeRowHeight}
        kind="work"
        gap={14}
        pin={unread && (streamKeys.items.get(unread.id) ?? unread.id)}
        target={soughtNode && exchangeRowId(soughtNode)}
        whole={live}
        draw={(row) => row.kind === "step" && row.step.id === unread?.id
          ? <><div className="mb-2">{unread.divider}</div>{drawRow(row)}</> : drawRow(row)}
      />}
      {liveRow}
      {sourced && <TurnSources key="turn-sources" openKey={`${scope}sources:${seg.id}`} steps={own} />}
      {changes && <TurnChanges key="turn-changes" openKey={`${scope}changes:${seg.id}`} changes={changes} mid={mid} sid={sid} cwd={cwd} />}
    </section>
  );
});

/** Whether half a second has passed since the exchange's latest words landed: they may have been the last, and a line that
 *  says it goes on would only come to go again. Those that were there when it was opened have settled. */
function useSettledWords(id: string | undefined): boolean {
  const [settled, setSettled] = useState(id);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(id), 500);
    return () => clearTimeout(timer);
  }, [id]);
  return !id || settled === id;
}

function SegmentInputView({ input, seg, mid, sid, work, p }: { input: SegmentInput; seg: Segment; mid: string; sid: string; work?: WorkGroupNode; p: WorkProps }): ReactElement | null {
  switch (input.kind) {
    case "trace":
      return <RawInjectedInput items={input.items} mid={mid} sid={sid} />;
    case "source":
      return <SourceMessage msg={input.message} mid={mid} sid={sid} segment={seg} work={work} p={p} />;
    case "injected":
      if (input.message.injected?.kind === "system" && input.message.injected.state === "decision_resumed") {
        return <ResumedDecisions notice={input.message.injected} />;
      }
      return <InjectedHint msg={input.message} sid={sid} />;
    case "merged":
      return <MergedBubble msg={input.message} mid={mid} sid={sid} />;
    case "peer":
      return <PeerMessage msg={input.message} />;
    case "loop":
      return <LoopTick msg={input.message} />;
    case "bubble": {
      const state = input.message.input?.delivery;
      const sendState = state === "recorded" ? undefined : state;
      return <UserBubble msg={input.message} mid={mid} sid={sid} pending={Boolean(sendState)} sendState={sendState} />;
    }
    case "none":
      return null;
  }
}

function exchangeRowHeight(row: ExchangeRow): number {
  return row.kind === "step" && row.step.kind === "text" ? bubbleLines(row.step.item.text ?? "", CHARS_PER_LINE * 2.5) * 24 : 36;
}

/** The last piece of words among an exchange's nodes. */
function lastWords(nodes: WorkNode[]): Item | undefined {
  for (let i = nodes.length - 1; i >= 0; i--) {
    const n = nodes[i];
    if (n.kind === "step" && n.step.kind === "text") return n.step.item;
  }
  return undefined;
}

/** The Sources row's height as drawn (TurnSources.tsx: one line of chips), for an exchange's estimate. */
const SOURCES_HEIGHT = 28;

/** A step that may name web pages: a web call, or folded work that carries some (lib/turn-sources.ts reads them). */
function webStep(s: Step): boolean {
  return s.kind === "tool" ? s.use.tool_name === "WebSearch" || s.use.tool_name === "WebFetch" : s.kind === "fold" && Boolean(s.item.fold?.sources?.length);
}

/** The message's transcript item that carried the switch's block (its rest is fetched from it when the hub cut it). */
function switchItem(seg: Segment): Item | undefined {
  return seg.user?.rawInput?.find((i) => i.kind === "text" && i.text?.includes(`kind="${ENGINE_SWITCH_KIND}"`));
}

function RawInjectedInput({ items, mid, sid }: { items: Item[]; mid: string; sid: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1" data-supervision-input>
      <span className="text-[length:var(--chat-secondary)] text-ink-3">{t("chat-lines.supervision_input")}</span>
      {items.map((item) => item.kind === "image" ? <Thumb key={item.id} item={item} mid={mid} sid={sid} /> : <RawInjectedText key={item.id} item={item} mid={mid} sid={sid} />)}
    </div>
  );
}

function RawInjectedText({ item, mid, sid }: { item: Item; mid: string; sid: string }) {
  const full = useFullText(item, mid, sid);
  const text = transcriptProse(full.text);
  if (!text) return null;
  return (
    <div data-items={item.id}>
      <pre className="rounded-card bg-inset p-3 text-[length:var(--chat-secondary)] whitespace-pre-wrap text-ink-2 [overflow-wrap:anywhere]">{text}</pre>
      {full.more}
    </div>
  );
}
