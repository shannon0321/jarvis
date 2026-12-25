import { markSessionAlertViewed, sessionAbnormallyEnded } from "../../lib/session-list-state";
import { getSession, markResultSeen, subscribe } from "../../lib/store";
import type { Session } from "../../lib/types";

/** Acknowledge the result when this transcript can show it in a visible tab. */
export function viewSession(mid: string, sid: string, reads: (session: Session) => boolean): () => void {
  const read = () => {
    if (document.visibilityState !== "visible") return;
    const session = getSession(mid, sid);
    if (!session) return;
    if (sessionAbnormallyEnded(session)) markSessionAlertViewed(session);
    if (reads(session)) markResultSeen(session);
  };
  const unsubscribe = subscribe(read);
  document.addEventListener("visibilitychange", read);
  read();
  return () => {
    unsubscribe();
    document.removeEventListener("visibilitychange", read);
  };
}
