import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { compareCompletion, isSupervisorSession, unreadCompletion, unseen } from "../../lib/seen-outbox";
import { timeMs } from "../../lib/times";
import { exchangeSteps } from "../../lib/turn-segments";
import { useUnreadBoundary, useUnreadPages, useUnreadRange, type UnreadStart } from "./UnreadBoundary";
import type { TimelineRow } from "./use-chat-rows";
import { peekJump } from "../../lib/forward";
import { listenSession, markResultSeen } from "../../lib/store";
import { freshWords } from "../../lib/transcript-items";
import { usePageVisible } from "../../lib/use-page-visible";
import type { Item, Session } from "../../lib/types";
import { addFreshWords, resetFreshWords } from "./fresh-words";
import { viewSession } from "./result-seen";
import { publishTranscript, unpublishTranscript } from "./transcript-share";
import { useChatScroll } from "./use-chat-scroll";
import { useEarlierStretches } from "./useEarlierStretches";
import type { Transcript, TranscriptCache } from "./useTranscript";
import { useTranscript } from "./useTranscript";
import { useRevealedInputSeq } from "./useUserInputs";

export function useChatTranscript(mid: string, sid: string, session: Session | undefined, options: {
  launching?: boolean;
  embedded?: boolean;
  mainCache?: TranscriptCache;
}) {
  const { launching, embedded, mainCache } = options;
  const completion = session?.completed_at;
  const tr = useTranscript(mid, sid, { starting: Boolean(launching), updatedAt: session?.updated_at, rev: session?.rev, completion, cache: mainCache });
  // The visible historical window owns selection. Live controls and receipts always follow the tail.
  const latest = tr.latestItems ? { ...tr, items: tr.latestItems } : tr;
  const transcriptOwner = useRef<object>({});
  useEffect(() => {
    if (!embedded) publishTranscript(transcriptOwner.current, mid, sid, latest);
  }, [embedded, mid, sid, latest]);
  useEffect(() => {
    if (embedded) return;
    return () => unpublishTranscript(transcriptOwner.current, mid, sid);
  }, [embedded, mid, sid]);
  const tailItems = useRef(latest.items);
  tailItems.current = latest.items;
  const items = useRef(tr.items);
  items.current = tr.items;
  // what came in over the WebSocket after the chat subscribed: the agent's words among it fade in (contract §3); the
  // first page, older pages and unfolded ranges come over HTTP and do not. Outside React (fresh-words.ts): a new reply
  // renders its own words, not every exchange; added before the transcript renders it, so its words mount fading.
  useEffect(() => {
    resetFreshWords(mid, sid);
    const off = listenSession(mid, sid, { items: (e) => addFreshWords(mid, sid, freshWords(tailItems.current, e.items ?? [])) });
    return () => {
      off();
      resetFreshWords(mid, sid);
    };
  }, [mid, sid]);
  return { tr, items, latest, tailItems };
}

export function useChatHistory(mid: string, sid: string, tr: Transcript, options: {
  isMain: boolean;
  embedded?: boolean;
  landAt?: string;
  engines?: Session["engine_history"];
  pending: readonly object[];
  outbox: readonly object[];
  interactionCount: number;
}) {
  const { isMain, embedded, landAt, engines, pending, outbox, interactionCount } = options;
  const [historyWindow, setHistoryWindow] = useState(0);
  const earlier = useEarlierStretches(mid, sid, engines, tr, historyWindow);
  const trNow = useRef(tr);
  trNow.current = { ...tr, hasMore: earlier.liveHasMore };
  const { seq: revealedSeq, reveal: revealLoadedInputs } = useRevealedInputSeq(`${mid}/${sid}/${tr.history ?? ""}`, tr.loading ? undefined : tr.items[0]?.seq);
  const scroll = useChatScroll({
    sid: embedded ? undefined : sid, skipRestore: Boolean(landAt ?? peekJump(mid, sid)), isMain, tr, earlier, pending, outbox, interactionCount,
    revealLoadedInputs, setHistoryWindow,
  });
  return { earlier, scroll, revealedSeq, trNow, historyWindow };
}

/** Only replies projected into the transcript can start a divider. */
function displayedReplies(rows?: TimelineRow[]) {
  return rows?.flatMap((row) => {
    if (!("line" in row) || row.line.kind !== "segment") return [];
    return exchangeSteps(row.line.seg).flatMap((step) =>
      step.kind === "text" && step.item.text?.trim() ? [{ row: row.id, id: step.id, item: step.item }] : []);
  });
}

export function useChatResultSeen(mid: string, sid: string, session: Session | undefined, tr: Transcript,
  scroll: Pick<ReturnType<typeof useChatScroll>, "away" | "isFollowing" | "scroller" | "landRow">,
  visible: boolean, working: boolean, rows?: TimelineRow[]) {
  const { away, isFollowing, scroller } = scroll;
  const pageVisible = usePageVisible();
  const completion = session?.completed_at;
  const resultVersion = completion ?? session?.updated_at;
  const scope = JSON.stringify([tr.history, tr.replaceEpoch]);
  const [dismissed, setDismissed] = useState<{ scope: string; version?: string; through: number }>();
  const localRead = dismissed?.scope === scope ? dismissed : undefined;
  const dismissedHere = Boolean(localRead && localRead.version === resultVersion);
  const ready = Boolean(session && !tr.hasLater && tr.firstRead && tr.authoritative && !tr.error);
  const hasUnread = Boolean(session && !isSupervisorSession(session) && (unseen(session) || unreadCompletion(session)));
  const read = (session?.last_read_history ?? "") === (tr.history ?? "") ? session?.last_read_seq : undefined;
  const onScreen = () => {
    const el = scroller.current;
    return visible && pageVisible && Boolean(el?.getClientRects().length) && !el?.closest("[inert]");
  };

  const replies = useMemo(() => displayedReplies(rows), [rows]);
  const tail = tr.items.at(-1);
  const newest = ready && replies ? replies.at(-1)?.item.seq ?? (hasUnread && tr.hasMore ? tail?.seq : 0) : undefined;
  const range = useUnreadRange(scope, newest, Math.max(read ?? 0, localRead?.through ?? 0),
    hasUnread, () => onScreen() && isFollowing());
  const open = hasUnread && !dismissedHere && range.after !== undefined;
  const seen = timeMs(session?.seen_at);
  const { start, before } = useMemo<{ start?: UnreadStart; before?: number }>(() => {
    if (!ready || !open || !replies || range.after === undefined) return {};
    const after = range.after;
    // Timestamp-only receipts predate transcript cursors and are still written by bulk mark-as-seen.
    const newer = (item: Item) => item.seq > after && (read !== undefined || !item.ts || timeMs(item.ts) > seen);
    const first = tr.items[0];
    if (tr.hasMore && first && first.seq > after + 1 && newer(first)) return { before: first.seq };
    const pending = replies.filter(({ item }) => newer(item));
    const firstReply = pending[0];
    return firstReply ? { start: { id: firstReply.id, row: firstReply.row, count: pending.length } } : {};
  }, [ready, open, replies, range.after, read, seen, tr.items, tr.hasMore]);
  useLayoutEffect(() => {
    tr.pinUnread?.(open);
  }, [tr.pinUnread, open]);
  const resume = useUnreadPages(open, before, tr.loadingEarlier, tr.loadEarlier);

  const position = (item?: Item) => item ? { seq: item.fold?.through_seq ?? item.seq, history: tr.history } : undefined;
  const dismiss = () => {
    if (!session) return;
    const completedTail = completion && (working || tr.readCompletion !== completion)
      ? tr.items.findLast((item) => item.ts && compareCompletion(item.ts, completion) <= 0)
      : tail;
    const receipt = position(completedTail);
    setDismissed({ scope, version: resultVersion,
      through: Math.max(receipt?.seq ?? 0, onScreen() && isFollowing() ? newest ?? 0 : 0) });
    if (!working || completion) markResultSeen(session, receipt);
  };
  const unread = useUnreadBoundary(scroller, start, (marker) => scroll.landRow(marker, -16), dismiss, resume);
  const seq = rows && tail ? tail.fold?.through_seq ?? tail.seq : undefined;
  const canReadResult = ready && visible && !!tail && (!rows || range.observed)
    && before === undefined && !working && (!completion || tr.readCompletion === completion)
    && !dismissedHere && !away && unread.canRead;
  useEffect(() => {
    if (!canReadResult) return;
    return viewSession(mid, sid, (row) => {
      const el = scroller.current;
      return isFollowing() && Boolean(el?.getClientRects().length) && !el?.closest("[inert]")
        && (row.completed_at ?? row.updated_at) === resultVersion;
    }, seq ? { seq, history: tr.history } : undefined);
  }, [mid, sid, resultVersion, canReadResult, isFollowing, scroller, seq, tr.history]);
  return unread;
}
