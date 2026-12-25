import { useMemo } from "react";
import { t } from "../../i18n";
import { openBackgroundPanel } from "../../lib/background-panel";
import type { backgroundTurn } from "../../lib/background-work";
import { isAgentRole, type ConversationRole } from "../../lib/conversation-role";
import { jumpLabel } from "../../lib/disclosure";
import { useStore } from "../../lib/store";
import { isRoundLine, type ChatLine } from "../../lib/timeline-types";
import type { Session } from "../../lib/types";
import { stateName } from "../../lib/state-labels";
import { waitLine, waitOf } from "../../lib/waits";
import { planProgress, tsMs } from "../../lib/work-groups";
import { backgroundLine, workflowCounts } from "../../lib/workflows";
import { Loading, useNow } from "../../ui/atoms";
import { PlanPill } from "./PlanCard";
import { JumpPill } from "./ChatTimelinePills";
import { LiveWorkLine, useHelpers, useOpenHelpers, WorkElapsed } from "./WorkGroup";
import { useChatContext } from "./chat-context";
import { turnStart } from "./dock";
import { latestPlan, usePlanClosed, usePlanOutOfView } from "./latest-plan";
import type { useChatMessages } from "./use-chat-messages";
import type { useChatScroll } from "./use-chat-scroll";
import type { useChatTurn } from "./use-chat-turn";
import type { Transcript } from "./useTranscript";

/** The chat's line while its context is compacted, at the end of the stream: the work going on then, drawn as a live
 *  stretch of work is (the spinner on the left, the words after it, the clock on the right). */
export function CompactionProgress({ startedAt }: { startedAt: string }) {
  return (
    <div role="status" data-compaction-progress className="flex w-full min-w-0 flex-col">
      <LiveWorkLine words={t("chat-runningstatusbar.compacting")} since={tsMs(startedAt) ?? undefined} />
    </div>
  );
}

/** What goes on after a turn is over, in the shape and at the place of the turn's own live line: a workflow, its subagents, a
 *  command, or a wait, whose mark is the clock every wait has. The time is that work's, where it is known; a wait says its own. */
export function BackgroundProgress({ mid, sid, session, work, turnStart }: { mid: string; sid: string; session: Session; work: NonNullable<ReturnType<typeof backgroundTurn>>; turnStart?: string }) {
  const helpers = useHelpers(mid, sid, turnStart, work.kind === "subtasks");
  const openHelpers = useOpenHelpers(mid, sid, helpers?.helpers);
  const { embedded } = useChatContext();
  const flow = work.kind === "workflow" ? backgroundLine(session) : null, waits = work.kind === "waiting", now = useNow(60_000, waits), wait = waits ? waitOf(session) : undefined;
  // a command, a wait's and a workflow lead where listed subagents do; a chat drawn inside a panel keeps that panel
  const listed = !embedded && Boolean(flow || session.background?.length);
  const open = helpers ? openHelpers : listed ? () => openBackgroundPanel(mid, sid, flow?.run.task_id) : undefined;
  const words = helpers?.text ?? (flow
    ? [t("chat-runningstatusbar.background_workflow"), flow.run.phase, Boolean(flow.run.agents_started) && workflowCounts(flow.run), flow.more > 0 && t("chat-runningstatusbar.more_workflows", { count: flow.more })]
    : waits ? [waitLine(wait, now) || stateName("waiting"), Boolean(wait?.more) && t("chat-runningstatusbar.more_waits", { count: wait!.more! })]
      : [t("chat-runningstatusbar.background_task"), work.line?.what, work.line && work.line.more > 0 && t("chat-runningstatusbar.more_waits", { count: work.line.more })]).filter(Boolean).join(" · ");
  const since = tsMs(flow?.since ?? work.line?.since) ?? 0;
  return (
    <div data-background-work={work.kind} className="flex w-full min-w-0 flex-col">
      <LiveWorkLine words={words} since={since > 0 ? since : undefined} quiet={helpers?.quiet} waits={waits} onOpen={open} />
    </div>
  );
}

export function useChatProgress(mid: string, sid: string, options: {
  session?: Session;
  role: ConversationRole;
  tr: Pick<Transcript, "items" | "loading" | "error" | "preview">;
  turn: Pick<ReturnType<typeof useChatTurn>, "segs" | "lastLive" | "turnWorking" | "backgroundState">;
  /** The chat as it is now, also while an older stretch of it is on screen. */
  lines: ChatLine[];
  messages: Pick<ReturnType<typeof useChatMessages>, "pending" | "outbox" | "outgoing" | "sendFeedback">;
  localSendTimes: ReadonlyMap<string, number>;
  scroll: Pick<ReturnType<typeof useChatScroll>, "scroller" | "away" | "newSince" | "toEnd">;
  opening: boolean;
  starting: boolean;
}) {
  const { session, role, tr, lines, messages, localSendTimes,
    scroll: { scroller, away, newSince, toEnd }, opening, starting } = options;
  const { segs, lastLive, turnWorking, backgroundState } = options.turn;
  const { pending, outbox, outgoing, sendFeedback } = messages;
  const online = useStore((s) => s.conn === "online");
  const persona = !isAgentRole(role);
  const compactStarted = session?.compaction?.state === "running" ? session.compaction.started_at : undefined;
  // the newest plan of the chat (PlanCard.tsx planCardStep draws its card): while that card is out of view, a pill above the composer
  const plan = useMemo(() => latestPlan(segs), [segs]);
  const planOut = usePlanOutOfView(scroller, plan?.id);
  // Close Plan in the pill's flyout hides it until the plan changes (cindy's PinnedPlanPanel)
  const [planClosed, closePlan] = usePlanClosed(`${mid}/${sid}`, plan);
  const liveSeg = useMemo(() => {
    const live = lines.flatMap((l) => isRoundLine(l) ? l.lines : [l]).findLast((l) => l.kind === "segment" && l.live);
    return live?.kind === "segment" ? live.seg : undefined;
  }, [lines]);
  // An Agent at work with nothing in its chat yet says so here too, once its chat is loaded and its start is over
  const unsaid = persona ? tr.loading || (opening && !tr.preview) : !tr.loading && !tr.items.length && !tr.preview && !session?.facets?.start_phase;
  const processing = sendFeedback === undefined && !liveSeg && (pending.some((p) => p.acceptedAt !== undefined) || (turnWorking && !backgroundState && !tr.error && unsaid));
  // Sending, then Processing until the hub has it in the chat; from then on the live exchange answering it says that it
  // is being worked on (its live line), so Processing is not said a second time under it
  const answering = sendFeedback === "processing" && Boolean(liveSeg?.user) && outgoing === 0;
  const showMessageFeedback = !answering && (processing ||
    (sendFeedback !== undefined ? Boolean(sendFeedback) : pending.some((p) => p.acceptedAt === undefined) || outbox.some((e) => e.state === "sending")));
  const pendingClock = persona && !liveSeg ? localSendTimes.get(pending.at(-1)?.id ?? "") : undefined;
  // as cindy's: gone once every step is done or a later message of the user's started another turn
  const planPill = plan && planOut && !plan.superseded && !planClosed && !planProgress(plan.todos).allDone ? (
    <PlanPill key={plan.id} todos={plan.todos} live={lastLive} onClose={closePlan} />
  ) : null;
  // with the plan's pill showing, "Jump to bottom" goes beside it (over the chat, they hid each other); the pill keeps
  // one wrapper either way, so a flyout pinned open on it stays when the reader scrolls
  const jumpInDock = Boolean(planPill);
  const pills = planPill ? (
    <div className="flex shrink-0 items-center justify-center gap-2" data-plan-pills>
      {planPill}
      <JumpPill open={away} label={jumpLabel(newSince)} onClick={toEnd} inline />
    </div>
  ) : null;
  const feedback = <>
    {compactStarted ? <CompactionProgress startedAt={compactStarted} />
      : session && backgroundState && <BackgroundProgress mid={mid} sid={sid} session={session} work={backgroundState} turnStart={turnStart(segs.at(-1))} />}
    {!compactStarted && showMessageFeedback && (
      <div className="flex items-center gap-2.5" data-message-feedback={sendFeedback || (processing ? "processing" : "sending")}>
        {sendFeedback === "unknown" || !online
          ? <span role="status" className="text-meta text-ink-3">{t(sendFeedback === "unknown" ? "lib-outbox.delivery_unknown" : "chat-chatview.waiting_for_hub")}</span>
          : <>
            <Loading label={sendFeedback === "processing" || processing ? t("chat-segmentview.processing")
              : starting ? t("chat-chatview.preparing") : t("chat-segmentview.sending")} />
            {pendingClock !== undefined && <WorkElapsed localSince={pendingClock} />}
          </>}
      </div>
    )}
  </>;
  return { feedback, pills, jumpInDock, compactStarted };
}
