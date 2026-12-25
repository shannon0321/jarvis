import { useCallback, useSyncExternalStore } from "react";
import { t } from "../i18n";
import { awaitsReply, finishedUnopened, justFinished } from "../lib/agent-groups";
import { backgroundWaiting } from "../lib/format";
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
import { usageLimitLabel } from "../lib/usage-limit";
import { EndedMark, StatusMark } from "../ui/StatusMark";

export function useSessionListRow(row: Session): Session {
  const answered = useStore((s) => sessionAfterAnswer(row, s.interactions, s.answered));
  const seen = useStore((s) => s.seen[runtimeIdentity(row)]);
  const launch = useStore((s) => launchForSession(s.launches, row));
  const now = Date.now();
  return heldLaunchWorking(heldSeen(answered, seen, now), launch, now);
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

/** How an Agent stands, in one mark. `away`: its computer is out of reach. `alert` (useSessionAlertState): it ended by itself; that
 *  is said until it was looked at, and from then on nothing of how it ended. */
export function SidebarSessionStatus({ session: s, away, alert }: { session: Session; away?: boolean; alert: SessionAlertState }) {
  const state = sessionListState(s), needs = state === "needs_you";
  const ended = !needs && alert === "alert", told = !needs && alert === "interrupted";
  const taskDone = useStore((st) => ended && endedTaskDone(s, st.todos));
  const awaiting = useStore((st) => !told && awaitsReply(s, st.mutes));
  const finished = useStore((st) => !told && justFinished(s, st.mutes));
  const unopened = useStore((st) => !told && finishedUnopened(s, st.mutes));
  if (away) return <><StatusMark state="offline" label={false} /><span className="sr-only">{t("sidebar.offline")}</span></>;
  if (ended) return <EndedMark taskDone={taskDone} />;
  // a usage limit is a wait: its row says when it is over
  const seen = told || Boolean(usageLimitLabel(s));
  return <StatusMark state={seen && state === "unread" ? "idle" : state} awaiting={awaiting} finished={finished} unopened={unopened} waiting={backgroundWaiting(s)} />;
}
