import { useEffect, useMemo, useRef, useState } from "react";
import { unreadCompletion, unseen } from "../../lib/seen-outbox";
import { timeMs } from "../../lib/times";
import { exchangeSteps } from "../../lib/turn-segments";
import { useUnreadBoundary, useUnreadPages, type UnreadStart } from "./UnreadBoundary";
import type { TimelineRow } from "./use-chat-rows";
import { peekJump } from "../../lib/forward";
import { listenSession } from "../../lib/store";
import { freshWords } from "../../lib/transcript-items";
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

/** Count displayed replies, excluding the owner's inputs, background rounds and work steps.
 * Timestamp-only receipts predate transcript cursors and are still written by bulk mark-as-seen. */
function unreadReplies(session: Session, tr: Pick<Transcript, "history" | "items" | "hasMore">, rows: TimelineRow[]) {
  const seq = (session.last_read_history ?? "") === (tr.history ?? "") ? session.last_read_seq : undefined;
  const seen = timeMs(session.seen_at);
  const newer = (item: Item) => seq !== undefined ? item.seq > seq : !item.ts || timeMs(item.ts) > seen;
  const first = tr.items[0];
  if (tr.hasMore && first && (seq !== undefined ? first.seq > seq + 1 : newer(first))) return { before: first.seq };
  let start: UnreadStart | undefined;
  for (const row of rows) {
    if (!("line" in row) || row.line.kind !== "segment") continue;
    for (const step of exchangeSteps(row.line.seg)) {
      if (step.kind !== "text" || !step.item.text?.trim() || !newer(step.item)) continue;
      if (!start) start = { row: row.id, id: step.id, count: 0 };
      start.count++;
    }
  }
  return { start };
}

export function useChatResultSeen(mid: string, sid: string, session: Session | undefined, tr: Transcript,
  scroll: Pick<ReturnType<typeof useChatScroll>, "away" | "isFollowing" | "scroller" | "landRow">,
  visible: boolean, working: boolean, rows?: TimelineRow[]) {
  const { away, isFollowing, scroller } = scroll;
  const completion = session?.completed_at;
  const resultVersion = completion ?? session?.updated_at;
  const ready = visible && !tr.hasLater && tr.firstRead && tr.authoritative && !tr.error && tr.items.length > 0;
  const { start, before } = useMemo<{ start?: UnreadStart; before?: number }>(() => {
    if (!rows || !session || !ready || !(unseen(session) || unreadCompletion(session))) return {};
    return unreadReplies(session, tr, rows);
  }, [rows, session, ready, tr.items, tr.hasMore, tr.history]);
  const resume = useUnreadPages(before, tr.loadingEarlier, tr.loadEarlier);
  const unread = useUnreadBoundary(scroller, start, (marker) => scroll.landRow(marker, -16), resume);
  const tail = tr.items.at(-1);
  const seq = rows && tail ? tail.fold?.through_seq ?? tail.seq : undefined;
  const canReadResult = ready && before === undefined && !working && (!completion || tr.readCompletion === completion)
    && (unread.dismissed || (!away && unread.canRead));
  useEffect(() => {
    if (!canReadResult) return;
    return viewSession(mid, sid, (row) => {
      const el = scroller.current;
      return (unread.dismissed || isFollowing()) && Boolean(el?.getClientRects().length) && !el?.closest("[inert]")
        && (row.completed_at ?? row.updated_at) === resultVersion;
    }, seq ? { seq, history: tr.history } : undefined);
  }, [mid, sid, resultVersion, canReadResult, unread.dismissed, isFollowing, scroller, seq, tr.history]);
  return unread;
}
