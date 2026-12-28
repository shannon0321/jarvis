import { useEffect, useRef, useState } from "react";
import { peekJump } from "../../lib/forward";
import { listenSession } from "../../lib/store";
import { freshWords } from "../../lib/transcript-items";
import type { Session } from "../../lib/types";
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

export function useChatResultSeen(mid: string, sid: string, session: Session | undefined,
  tr: Pick<Transcript, "hasLater" | "firstRead" | "items" | "error" | "readCompletion">,
  scroll: Pick<ReturnType<typeof useChatScroll>, "away" | "isFollowing" | "scroller">, visible: boolean, working: boolean) {
  const { away, isFollowing, scroller } = scroll;
  const completion = session?.completed_at;
  const resultVersion = completion ?? session?.updated_at;
  const canReadResult = visible && !away && !tr.hasLater && tr.firstRead && tr.items.length > 0 && !tr.error && !working
    && (!completion || tr.readCompletion === completion);
  useEffect(() => {
    if (!canReadResult) return;
    return viewSession(mid, sid, (row) => {
      const el = scroller.current;
      return isFollowing() && Boolean(el?.getClientRects().length)
        && (row.completed_at ?? row.updated_at) === resultVersion;
    });
  }, [mid, sid, resultVersion, canReadResult, isFollowing, scroller]);
}
