import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { isWorkflowsCommand, latestWorkflowRun, openBackgroundPanel } from "../../lib/background-panel";
import { catalogCommand } from "../../lib/cli-slash-commands";
import { isStoppedAgent, sessionCan, sourceSubtitle, uuid } from "../../lib/format";
import { sessionOffersSlash } from "../../lib/harness-capabilities";
import { clearMainContext, isClearCommand } from "../../lib/main-clear";
import { retryOutbox } from "../../lib/outbox";
import { codedFailure, knownAction, refreshReadiness, type CodedFailure } from "../../lib/readiness";
import { getSession } from "../../lib/store";
import { STOP_LOOP_MESSAGE } from "../../lib/tasks";
import type { Session } from "../../lib/types";
import { toast } from "../../ui/atoms";
import type { ReadinessGate } from "../assistant/Readiness";
import type { useChatTerminal } from "./ChatTerminal";
import type { Outgoing } from "./Composer";
import type { useChatMessages } from "./use-chat-messages";
import type { useChatScroll } from "./use-chat-scroll";
import { useChatSend } from "./use-chat-send";

type DeliveryOptions = {
  mid: string;
  sid: string;
  session?: Session;
  isMain: boolean;
  embedded?: boolean;
  missing: boolean;
  clears: boolean;
  refusedNoRow: boolean;
  blocked: ReadinessGate["blocked"];
  messages: Pick<ReturnType<typeof useChatMessages>, "add" | "accept" | "retire" | "outbox">;
  scroll: Pick<ReturnType<typeof useChatScroll>, "follow" | "isFollowing">;
  terminal: Pick<ReturnType<typeof useChatTerminal>, "captureSendPage" | "afterSend">;
};

export function useChatDelivery({
  mid, sid, session, isMain, embedded, missing, clears, refusedNoRow, blocked, messages, scroll, terminal,
}: DeliveryOptions) {
  const { add, accept, retire, outbox } = messages;
  const { follow, isFollowing } = scroll;
  const { captureSendPage, afterSend } = terminal;
  const [sendFailure, setSendFailure] = useState<{ failure: CodedFailure; entry: string } | null>(null);
  const [draftRefusal, setDraftRefusal] = useState<{ id: string; draft: string; clearable?: string } | null>(null);
  const live = useRef(false);
  useLayoutEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const blockedRef = useRef(blocked);
  blockedRef.current = blocked;
  // ── sending ──
  const { post, deliveredPayloads, internalCompactIds, localSendTimes } = useChatSend(mid, sid, isMain);
  // False keeps the input in the composer. True transfers it to the conversation.
  const deliver = useCallback(
    async (out: Outgoing, id: string): Promise<boolean> => {
      // the main conversation's setup gate holds every path that sends, not only the composer (4.4)
      if (blockedRef.current) {
        blockedRef.current.onClick?.();
        return false;
      }
      const row = getSession(mid, sid);
      if (row && !missing ? !sessionCan(row, "send") : !isMain) {
        toast(isStoppedAgent(row) ? t("chat-chatview.stopped_line") : sourceSubtitle(session) || t("chat-chatview.session_unavailable"), "error");
        return false;
      }
      const command = sessionOffersSlash(row) && !out.edit
        ? catalogCommand({ machine: mid, session: sid, cwd: row?.cwd, launcher: row?.launcher }, out.text, out.images.length) : undefined;
      const sendingPage = captureSendPage();
      const outcome = await post(out, id, {
        applySwitch: !isMain && row?.pending_switch ? true : undefined,
        slashCommand: command?.name,
        onSending: (at) => {
          setSendFailure(null);
          add(id, at, out);
          if (!out.quoteReply || isFollowing()) follow(true);
        },
        onRetired: () => retire(id),
      });
      if (outcome.kind === "accepted") {
        const { acceptedAt, reply } = outcome;
        if (live.current) accept(id, acceptedAt);
        afterSend(sendingPage, reply?.session, command?.execution === "terminal" && !reply?.waits_on_computer);
      } else if (outcome.kind === "refused") {
        toast(errorText(outcome.error), "error");
        return false;
      } else if (outcome.kind === "failed") {
        const error = outcome.error;
        if (live.current && !outcome.inDoubt && error instanceof ApiError && error.code === "input_draft") {
          setDraftRefusal({ id, draft: String(error.body.draft ?? ""), clearable: typeof error.body.clearable === "string" ? error.body.clearable : undefined });
        } else if (isMain && !outcome.inDoubt && !(error instanceof ApiError && error.code === "dialog_open")) {
          // The failure card offers setup actions. The bubble already shows delivery errors and Retry.
          const failure = codedFailure(error);
          if (live.current && (failure.code || knownAction(failure.action))) setSendFailure({ failure, entry: id });
          void refreshReadiness({ force: true });
        }
      }
      return true;
    },
    [post, mid, sid, session, isMain, missing, follow, isFollowing, add, accept, retire, captureSendPage, afterSend],
  );
  const clearFailure = useCallback(() => setSendFailure(null), []);
  const failure = sendFailure && outbox.some((e) => e.id === sendFailure.entry && e.state === "failed") ? sendFailure.failure : null;
  const closeRefusal = useCallback(() => setDraftRefusal(null), []);
  const clearAndSend = () => {
    if (!draftRefusal || draftRefusal.clearable === undefined) return;
    closeRefusal();
    if (!refusedNoRow) void retryOutbox(mid, sid, draftRefusal.id, draftRefusal.clearable);
  };

  const sendMessage = async (out: Outgoing): Promise<boolean> => {
    // /clear in the main conversation clears its context in place, it is not words for Persona; an edit of the
    // last message stays an edit (its rewind already ran)
    if (clears && !out.edit && isClearCommand(out.text, out.images.length)) return clearMainContext(sid);
    // /workflows opens the Agent's Background tasks panel at its latest workflow, as cindy's does: not words for it.
    // Not in a chat drawn inside a panel, whose page shows another session
    if (!isMain && !embedded && !out.edit && isWorkflowsCommand(out.text, out.images.length)) {
      openBackgroundPanel(mid, sid, latestWorkflowRun(session));
      return true;
    }
    // Routed to a task ("Tell "xx""): straight to its agent, not to Persona.
    return deliver(out, uuid());
  };
  const sendMessageNow = useRef(sendMessage);
  sendMessageNow.current = sendMessage;
  const sendCurrent = useCallback((out: Outgoing) => sendMessageNow.current(out), []);
  const stopLoop = useCallback(() => void deliver({ text: STOP_LOOP_MESSAGE, images: [] }, uuid()), [deliver]);
  const compact = useCallback(() => deliver({ text: "/compact", images: [] }, uuid()), [deliver]);
  return {
    deliver, sendCurrent, stopLoop, compact, failure, clearFailure, draftRefusal, closeRefusal, clearAndSend,
    deliveredPayloads, internalCompactIds, localSendTimes,
  };
}
