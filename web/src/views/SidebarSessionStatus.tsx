import { useCallback, useSyncExternalStore } from "react";
import { t } from "../i18n";
import { awaitsReply, finishedUnopened, justFinished } from "../lib/agent-groups";
import { agentWorkMark, type AgentLook } from "../lib/agent-look";
import { heldLaunchWorking, launchForSession } from "../lib/launch-handoff";
import { runtimeIdentity } from "../lib/runtime-list";
import { heldSeen } from "../lib/seen-outbox";
import {
  endedTaskDone,
  sessionAbnormallyEnded,
  sessionAlertState,
  sessionAlertViewedStamp,
  sessionListState,
  subscribeSessionAlertViews,
  type SessionAlertState,
} from "../lib/session-list-state";
import { sessionAfterAnswer } from "../lib/session-answers";
import { stateName } from "../lib/state-labels";
import { useStore } from "../lib/store";
import type { Session } from "../lib/types";
import { EndedMark, StatusMark } from "../ui/StatusMark";

export function useSessionListRow(row: Session): Session;
export function useSessionListRow(row?: Session): Session | undefined;
export function useSessionListRow(row?: Session) {
  const answered = useStore((s) => row && sessionAfterAnswer(row, s.interactions, s.answered));
  const seen = useStore((s) => row && s.seen[runtimeIdentity(row)]);
  const launch = useStore((s) => row && launchForSession(s.launches, row));
  const now = Date.now();
  return answered && heldLaunchWorking(heldSeen(answered, seen, now), launch, now);
}

/**
 * Computes the strict 5-gate alert state for one session row while keeping memoized rows insulated from
 * unrelated store pushes: returns a primitive ("none" | "alert" | "interrupted") and subscribes only to
 * this session's local viewed stamp.
 */
export function useSessionAlertState(session: Session, active = false): SessionAlertState {
  const abnormal = sessionAbnormallyEnded(session);
  const readViewed = useCallback(
    () => (abnormal ? sessionAlertViewedStamp(session.machine_id, session.session_id) : 0),
    [abnormal, session.machine_id, session.session_id],
  );
  const viewedStamp = useSyncExternalStore(subscribeSessionAlertViews, readViewed, readViewed);
  return useStore((st) => {
    if (!abnormal) return "none";
    return sessionAlertState(session, {
      todos: st.todos,
      sessions: st.sessions,
      sessionSummaries: st.sessionSummaries,
      taskRows: st.taskRows,
      seenHeld: Boolean(st.seen[runtimeIdentity(session)]),
      viewedStamp,
      active,
    });
  });
}

/** Returns the muted second-line label for a demoted interrupted session, distinguishing completed tasks. */
export function useInterruptedLabel(session: Session, demoted: boolean): string {
  const taskDone = useStore((st) => demoted && endedTaskDone(session, st.todos));
  if (!demoted) return "";
  return taskDone ? stateName("ended_unexpectedly_done") : t("sidebar.interrupted_muted");
}

/** How an Agent stands, in one mark. `look`: by itself and by its task (lib/agent-look.ts). `away`: its computer is out of reach. `alert`
 *  (useSessionAlertState): it ended by itself; that is said until it was looked at, and from then on nothing of how it ended. */
export function SidebarSessionStatus({ session: s, look, away, alert }: { session: Session; look: AgentLook["state"]; away?: boolean; alert: SessionAlertState }) {
  const state = sessionListState(s), needs = state === "needs_you";
  const ended = !needs && alert === "alert", told = !needs && alert === "interrupted";
  const taskDone = useStore((st) => ended && endedTaskDone(s, st.todos));
  const awaiting = useStore((st) => awaitsReply(s, st.mutes));
  const finished = useStore((st) => justFinished(s, st.mutes));
  const unopened = useStore((st) => finishedUnopened(s, st.mutes));
  if (away) return <><StatusMark state="offline" label={false} /><span className="sr-only">{t("sidebar.offline")}</span></>;
  if (ended) return <EndedMark taskDone={taskDone} />;
  const mark = agentWorkMark(s, look);
  if (mark === "away") return <StatusMark state="offline" />;
  if (mark === "waits" || mark === "live") return <StatusMark state="working" waiting={mark === "waits"} />;
  if (mark === "not_started") return <StatusMark state="not_started" />;
  if (told) return <StatusMark state="idle" />;
  const shown = state === "idle" && mark === "agent" ? "turn_finished" : state;
  return <StatusMark state={shown} awaiting={awaiting} finished={finished} unopened={unopened} />;
}
