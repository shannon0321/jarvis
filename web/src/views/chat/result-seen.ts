import { markSessionAlertViewed, sessionAbnormallyEnded } from "../../lib/session-list-state";
import { getSession, markResultSeen, subscribe } from "../../lib/store";
import type { ReadPosition } from "../../lib/seen-outbox";
import type { Session } from "../../lib/types";

/** Acknowledge the result when this transcript can show it in a visible tab. */
export function viewSession(mid: string, sid: string, reads: (session: Session) => boolean, position?: ReadPosition): () => void {
  const read = () => {
    if (document.visibilityState !== "visible") return;
    const session = getSession(mid, sid);
    if (!session) return;
    if (sessionAbnormallyEnded(session)) markSessionAlertViewed(session);
    if (reads(session)) markResultSeen(session, position);
  };
  const unsubscribe = subscribe(read);
  document.addEventListener("visibilitychange", read);
  read();
  return () => {
    unsubscribe();
    document.removeEventListener("visibilitychange", read);
  };
}
