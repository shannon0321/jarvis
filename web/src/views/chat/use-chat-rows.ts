import { useEffect, useMemo, useRef, useState } from "react";
import { isAgentRole, type ConversationRole } from "../../lib/conversation-role";
import { displayLines, FEED_WINDOW_FEATURE, loadedFrom, loadFeed, loadOlderFeed, useFeed, type DisplayLine, type FeedItem } from "../../lib/feed";
import { useStore } from "../../lib/store";
import { withHandoffs, type HandoffRow } from "../../lib/rollover";
import { stabilizeLines, stableValue } from "../../lib/stable-lines";
import { pendingID, projectInputs, type LocalInput } from "../../lib/timeline-inputs";
import { projectTasks, type TaskProjection } from "../../lib/tasks";
import { presentChat, type ChatPresentation } from "../../lib/chat-lines";
import { isRoundLine, type ChatLine } from "../../lib/timeline-types";
import type { Item, Session } from "../../lib/types";
import { dayRowKey, withDayDividers } from "./day-dividers";
import { watchModeChanges, withModeChanges, type ChatRowWithModes, type ModeChanges } from "./mode-changes";
import type { useChatTurn } from "./use-chat-turn";
import type { Stitched } from "./useEarlierStretches";
import type { Transcript } from "./useTranscript";

const NO_FEED: FeedItem[] = [];
const NO_DISPLAY_LINES: DisplayLine[] = [];
export type TimelineRow = DisplayLine | ChatRowWithModes | HandoffRow;
export type TranscriptRow = TimelineRow;

type RowOptions = {
  mid: string;
  sid: string;
  role: ConversationRole;
  session?: Session;
  tr: Transcript;
  earlier: Stitched;
  turn: Pick<ReturnType<typeof useChatTurn>, "streaming" | "lastLive" | "canShowPreview">;
  outgoing: number;
  inputs: LocalInput[];
};

/** Whether the round a conversation is at work on is one its transcript leaves out: no line of it says so. */
const leftOut = (lines: ChatLine[], items: readonly Item[]) => items.length > 0 &&
  !lines.some((line) => (line.kind === "segment" || isRoundLine(line)) && line.live);

export function useChatRows({ mid, sid, role, session,
  tr, earlier, turn: { streaming, lastLive, canShowPreview }, outgoing, inputs }: RowOptions) {
  const isMain = role === "main";
  // Main's tasks: the conversation's feed.
  const feed = useFeed((s) => (isMain ? (s.feeds[sid] ?? NO_FEED) : NO_FEED));
  const feedPlans = useFeed((s) => isMain ? s.plans : undefined);
  const feedUnread = useFeed((s) => isMain && !s.feeds[sid]);
  const feedWindowOn = useStore((s) => s.features.includes(FEED_WINDOW_FEATURE));
  const wsConnecting = useStore((s) => !s.loaded && s.conn === "connecting");
  const feedStartedFor = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!isMain) {
      feedStartedFor.current = undefined;
      return;
    }
    if (feedStartedFor.current === sid) return;
    // When Main opens from feedCache before hello delivers hub features, give the socket 250 ms (matching coldStart)
    // so we issue one slim feed_window_v1 request instead of starting a legacy full-history download.
    if (wsConnecting && !feedWindowOn) {
      const timer = setTimeout(() => {
        feedStartedFor.current = sid;
        void loadFeed(sid);
      }, 250);
      return () => clearTimeout(timer);
    }
    feedStartedFor.current = sid;
    void loadFeed(sid);
  }, [isMain, sid, wsConnecting, feedWindowOn]);
  // a line that comes out the same as last time keeps its object, so a push re-renders only the lines it changed
  // (lib/stable-lines.ts); the task index likewise, or every row reading the context would render again
  const chatPresentation = useRef<ChatPresentation | undefined>(undefined);
  // An Agent without any transcript input or streamed text uses the progress fallback. A Persona chat owns its
  // early feedback in the transcript even before its first actual row.
  const anchored = !tr.previewInput || earlier.liveItems.some((item) => item.id === tr.previewInput)
    || inputs.some((input) => pendingID(input.clientMessageID) === tr.previewInput);
  const activePreview = anchored && !tr.hasLater && Boolean(tr.preview) && (streaming || (tr.streamEnded || tr.foregroundEnded) && canShowPreview);
  const liveInTranscript = activePreview || !tr.hasLater && lastLive && !outgoing && (!isAgentRole(role) || earlier.liveItems.length > 0);
  const liveInput = activePreview ? tr.previewInput ?? (tr.streamEnded ? earlier.liveItems.at(-1)?.id : undefined) : undefined;
  const lines = useMemo(() => {
    const timeline = tr.hasLater ? earlier.liveItems : projectInputs(earlier.liveItems, inputs);
    const next = presentChat(timeline, { live: liveInTranscript, liveInput, role }, chatPresentation.current);
    const lines = stabilizeLines(chatPresentation.current?.lines, next.lines);
    chatPresentation.current = { ...next, lines };
    return lines;
  }, [earlier.liveItems, tr.hasLater, inputs, liveInTranscript, liveInput, role]);
  const quiet = liveInTranscript && leftOut(lines, earlier.liveItems);
  // a DayLine over the first line of each new calendar day; day-only keys keep them stable as pages and
  // midnight arrivals land. Days the earlier stretches already open with a divider are not repeated here.
  const dayTaken = useMemo(() => new Set(earlier.stretchDays), [earlier.stretchDays]);
  const dayRows = useMemo(
    () => isMain ? [] : withDayDividers(lines).filter((row) => {
      const d = dayRowKey(row);
      return d === undefined || !dayTaken.has(d);
    }),
    [isMain, lines, dayTaken],
  );
  // the permission mode changes the hub recorded, each among the rows at its time, read when the chat opens and
  // when its mode or a waiting restart changes. While older history is
  // still to load (or sits in an earlier engine's stretch), a change from before the first loaded item waits for it.
  const [modes, setModes] = useState<ModeChanges>();
  const modeKey = `${session?.permission_mode}|${session?.bypass_pending}`;
  useEffect(() => {
    if (isMain) return;
    const ctl = new AbortController();
    watchModeChanges(mid, sid, modeKey, ctl.signal, setModes);
    return () => ctl.abort();
  }, [mid, sid, isMain, modeKey]);
  const chatRows: ChatRowWithModes[] = useMemo(
    () => (modes?.scope === `${mid}/${sid}` ? withModeChanges(dayRows, modes.changes, tr.hasMore || earlier.stretches.length > 0 ? earlier.liveItems : undefined) : dayRows),
    [modes, mid, sid, dayRows, tr.hasMore, earlier.stretches.length, earlier.liveItems],
  );
  const feedFrom = useMemo(() => isMain ? loadedFrom(earlier.liveItems) : undefined, [isMain, earlier.liveItems]);
  const feedFromSeq = earlier.liveItems[0]?.seq;
  useEffect(() => {
    if (!isMain) return;
    if (tr.authoritative && !tr.hasMore) {
      void loadOlderFeed(sid, Number.NEGATIVE_INFINITY);
    } else if (feedFrom !== undefined) {
      void loadOlderFeed(sid, feedFrom);
    }
  }, [isMain, sid, feedFrom, tr.authoritative, tr.hasMore, feedWindowOn]);
  const windowFeed = useMemo(() => {
    if (!earlier.liveItems.length) return NO_FEED;
    if (!tr.hasLater) return feed;
    const last = tr.items.at(-1);
    if (!last) return NO_FEED;
    const through = last.fold?.through_seq ?? last.seq;
    const until = Date.parse(last.fold?.until ?? last.ts ?? "");
    return feed.filter((entry) => entry.after_seq === undefined
      ? Date.parse(entry.at) <= until : entry.after_seq <= through);
  }, [feed, tr.hasLater, tr.items, earlier.liveItems]);
  const assistantLines = useMemo(
    () => (isMain ? withHandoffs(displayLines(lines, windowFeed, feedFrom, feedFromSeq, feedPlans, tr.authoritative && !tr.hasMore), tr.hasLater ? undefined : tr.rollover?.handoff) : NO_DISPLAY_LINES),
    [isMain, lines, windowFeed, feedFrom, feedFromSeq, feedPlans, tr.authoritative, tr.hasMore, tr.hasLater, tr.rollover],
  );
  // the last exchange while the chat is at work, even while a message of yours on its way draws it finished (live needs
  // !outgoing above): its words get no reply bar until the work is over (#5314, SegmentView `busy`)
  const busySegment = useMemo(() => (lastLive && !quiet && !tr.hasLater ? lines.findLast((line) => line.kind === "segment" && (!line.seg.user?.input || line.seg.user.input.delivery === "recorded" || line.seg.answer))?.id : undefined), [lastLive, quiet, lines, tr.hasLater]);
  const taskProjection = useRef<TaskProjection | undefined>(undefined);
  const tasks = useMemo(() => {
    const next = projectTasks(tr.items, taskProjection.current);
    const index = stableValue(taskProjection.current?.index, next.index);
    taskProjection.current = { ...next, index };
    return index;
  }, [tr.items]);
  const transcriptRows = isMain ? assistantLines : chatRows;
  const lastLine = lines.at(-1);
  const latestLines = useMemo(() => tr.latestItems ? presentChat(tr.latestItems, { live: lastLive, liveInput: tr.previewInput, role }).lines : lines,
    [tr.latestItems, tr.previewInput, lastLive, role, lines]);
  return { lines, lastLine, latestLines, rows: transcriptRows, partial: feedUnread, dayTaken, activePreview, busySegment, tasks };
}
