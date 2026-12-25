import { foregroundWork } from "../../lib/turn-upcast";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { backgroundTurn } from "../../lib/background-work";
import { COMPOSER_INPUT } from "../../lib/dock-focus";
import { sessionCan, stateOf } from "../../lib/format";
import { composerHolds } from "../../lib/links";
import { stopMessageFeedback } from "../../lib/message-send";
import { composing } from "../../lib/send-history";
import { focusKind } from "../../lib/shortcuts";
import { getSession } from "../../lib/store";
import { presentSegments, type SegmentPresentation } from "../../lib/chat-lines";
import type { Session, Subagent } from "../../lib/types";
import { toast } from "../../ui/atoms";
import { escapeLayerOpen } from "../../ui/overlay";
import { interruptConversation } from "./chat-session-requests";
import { AWAIT_MS, awaitingTurn } from "./dock";
import type { Transcript } from "./useTranscript";

const STOP_SETTLE_MS = 15_000;

export function useChatTurn(mid: string, sid: string, session: Session | undefined,
  tr: Pick<Transcript, "foregroundEnded" | "items" | "loading" | "preview" | "streamEnded">, options: {
  recovering: boolean;
  /** Its computer is offline (use-chat-session.ts). */
  away: boolean;
  outgoing: number;
  subagents: Subagent[] | undefined;
  escape: boolean;
}) {
  const { recovering, away, outgoing, subagents, escape } = options;
  const resumesOnSend = session?.status === "offline" && !session.pane_id && session.capabilities?.terminal && session.capabilities?.send;
  const sessionState = away ? "offline" : recovering || resumesOnSend ? "idle" : session ? stateOf(session) : "unknown";
  const stopScope = JSON.stringify([mid, sid, session?.state_since]);
  const [settledStop, setSettledStop] = useState<string>();
  const state = sessionState === "working" && settledStop === stopScope ? "idle" : sessionState;
  useEffect(() => {
    if (sessionState !== "working") setSettledStop(undefined);
  }, [sessionState]);
  // An idle agy can take a new turn while its background services keep running.
  const turnWorking = state === "working" && !tr.foregroundEnded;
  const foregroundWorking = turnWorking && foregroundWork(session);
  // the message is in, the hub has not said working yet: the live row covers that wait too
  const segmentPresentation = useRef<SegmentPresentation | undefined>(undefined);
  const segs = useMemo(() => {
    const next = presentSegments(tr.items, segmentPresentation.current);
    segmentPresentation.current = next;
    return next.segments;
  }, [tr.items]);
  const lastSeg = segs[segs.length - 1];
  const [awaitNow, setAwaitNow] = useState(() => Date.now());
  const turnFailure = session?.failure_reason || session?.turn_error || lastSeg?.cut ? { since: session?.state_since } : undefined;
  // a message whose wait the hub took a stop for: it is no longer worked on, so Working… and Interrupt go at
  // once instead of after AWAIT_MS; a turn the hub reports later still shows through `state`
  const [stoppedTurn, setStoppedTurn] = useState<string>();
  const latestInput = lastSeg?.user?.id ?? lastSeg?.actionInput?.id;
  const awaitedTurn = awaitingTurn(lastSeg, state, awaitNow, turnFailure, session?.state_since) ? latestInput : undefined;
  const awaiting = awaitedTurn !== undefined && awaitedTurn !== stoppedTurn && !tr.streamEnded && !tr.foregroundEnded;
  const interruptibleTurn = foregroundWorking || awaiting || (state === "needs_you" && session?.status === "blocked");
  const waitStart = awaitedTurn ? (lastSeg?.user?.ts ?? lastSeg?.actionInput?.ts) : undefined;
  useEffect(() => {
    // draw again when the wait runs out, so a message nobody picks up stops looking worked on; once something answers
    // it there is nothing to wait for (and no clock to reset on every streamed item)
    const at = waitStart ? Date.parse(waitStart) : NaN;
    if (Number.isNaN(at)) return;
    setAwaitNow(Date.now());
    const left = at + AWAIT_MS - Date.now();
    if (left <= 0) return;
    const timer = window.setTimeout(() => setAwaitNow(Date.now()), left + 10);
    return () => clearTimeout(timer);
  }, [waitStart]);
  const stopped = Boolean(stoppedTurn && stoppedTurn === (lastSeg?.user?.id ?? lastSeg?.actionInput?.id));
  const canShowPreview = state !== "offline" && state !== "needs_you" && !stopped && !turnFailure;
  const streaming = Boolean(tr.preview) && !tr.streamEnded && !tr.foregroundEnded && (state === "working" || canShowPreview);
  const working = turnWorking || streaming || outgoing > 0 || awaiting;
  // Once the hub says the turn is over, four kinds of background work draw the last exchange finished (its work folded,
  // any run's card inside it) instead of keeping the turn's live clock going: first a workflow, then
  // background subagents, commands that only wait, and finally a real background command or Monitor.
  // A message of yours on its way, streaming, or an answer being written is a turn again.
  const backgroundState = away ? null : backgroundTurn(session, subagents, { streaming, outgoing: outgoing > 0, awaiting });
  const backgroundOnly = backgroundState !== null;
  const lastLive = working && !backgroundOnly && (!tr.loading || tr.items.length > 0);
  // The user's time stays in its row until the finished reply can show its own. An item that lands
  // while the turn is still running otherwise removes a line above the live work and moves it up.
  const latestTime = ((!working || backgroundOnly) && lastSeg?.answer?.ts) || lastSeg?.user?.ts || lastSeg?.actionInput?.ts;
  const [stopping, setStopping] = useState(false);
  const stopInFlight = useRef(false); // the press that comes before `stopping` has drawn
  const stopTimer = useRef(0); // an earlier stop's wait must not end a later stop's block
  const stopDone = useCallback(() => {
    clearTimeout(stopTimer.current);
    stopInFlight.current = false;
    setStopping(false);
  }, []);
  const interrupt = useCallback(async () => {
    if (stopInFlight.current || !sessionCan(getSession(mid, sid), "interrupt")) return;
    stopInFlight.current = true;
    setStopping(true);
    try {
      // the hub gives the computer 90 s: past that the link is dead, and a request that never ends must not hold the block
      const r = await interruptConversation(mid, sid);
      // a repeat after a gap can read as a success: the hub lost track of the first try, so nothing says it stopped
      if (r.state === "unknown") throw new Error(t("lib-new-agent.outcome_unknown"));
      toast(t("chat-chatview.interrupted"));
      stopMessageFeedback(mid, sid);
      setStoppedTurn(latestInput);
      if (r.settled) {
        setSettledStop(stopScope);
        stopDone();
      } else {
        stopTimer.current = window.setTimeout(stopDone, STOP_SETTLE_MS);
      }
    } catch (e) {
      toast(t("chat-chatview.interrupt_failed", { error: errorText(e) }), "error");
      stopDone();
    }
  }, [mid, sid, latestInput, stopScope, stopDone]);
  // the turn ended, and not necessarily by this stop
  useEffect(() => {
    if (!foregroundWorking) stopDone();
  }, [foregroundWorking, stopDone]);

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      // in the terminal view Esc belongs to the program in the terminal; a message still waiting for its turn to start can be
      // stopped as a running turn can, as the Interrupt button shows for both
      // a worker's conversation in a Team panel, and an Agent's in a task's or an Agent's side panel, leave Esc to the
      // panel (it closes it) and to the page beside it
      if (!escape) return;
      if (e.key !== "Escape" || e.repeat || e.defaultPrevented || composing(e) || escapeLayerOpen()) return; // held down, it closed something and stops nothing
      // a field other than the message box has its own use for Esc, or none
      if (focusKind(e.target) === "input" && !(e.target as Element).matches(COMPOSER_INPUT)) return;
      if (e.target instanceof Element && e.target.closest("[data-session-overview]")) return;
      // Send stands where Stop was while something is in the box, and Esc stops only what Stop would
      if (interruptibleTurn && !composerHolds(`${mid}/${sid}`) && !document.querySelector("[role=dialog],[role=menu]")) {
        e.preventDefault();
        void interrupt();
      }
    };
    addEventListener("keydown", key);
    return () => removeEventListener("keydown", key);
  }, [interruptibleTurn, escape, interrupt, mid, sid]);

  useEffect(() => () => clearTimeout(stopTimer.current), []);

  return { state, resumesOnSend, segs, turnWorking, canShowPreview, streaming, working,
    interruptibleTurn, stopping, interrupt, backgroundState, backgroundOnly, lastLive, latestTime };
}
