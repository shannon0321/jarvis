import { api, sessionPath } from "./api";
import { ReadRetry, retryableRead } from "./read-retry";
import { runtimeIdentity } from "./runtime-list";
import { dueMarks, isSupervisorSession, newMark, nextDue, seenCopy, settleMark, unansweredMarks, unreadCompletion, unseen, type ReadPosition, type SeenMark } from "./seen-outbox";
import { sessionFromPatch } from "./session-entity";
import { writeSessionRows } from "./store-sessions";
import { isOpen, send } from "./store-socket";
import { applyPendingSessions, set, state } from "./store-state";
import { timeMs } from "./times";
import type { Session } from "./types";

/** Mark finished sessions seen in one update while their receipts reach the hub. */
export function markSeen(list: Session[]) {
  applyPendingSessions();
  const keys = new Set<string>();
  const retained = new Map(Object.values(state.sessions).flat().map((s) => [runtimeIdentity(s), s]));
  const changedAt = (s: Session) => Math.max(timeMs(s.updated_at), timeMs(s.state_since), timeMs(s.seen_at));
  const now = new Date().toISOString();
  const changed: Session[] = [];
  const marks: Record<string, SeenMark> = {};
  for (const given of list) {
    const id = runtimeIdentity(given);
    if (keys.has(id)) continue;
    keys.add(id);
    // The full-list fallback can supply rows absent from the bounded store. Retain only acted-on rows,
    // and honor a more recent local state (for example, an agent that has started working again).
    const current = retained.get(id);
    const s = current && changedAt(current) >= changedAt(given) ? current : given;
    if (!unseen(s)) continue;
    const mark = newMark(s, Date.now(), now);
    marks[id] = deliverSeen(s.machine_id, s.session_id, mark);
    changed.push({ ...seenCopy(s), seen_at: mark.localSeenAt });
  }
  if (!changed.length) return;
  // one update of the list: the marks and the rows they hold seen together
  writeSessionRows(changed, [], { seen: { ...state.seen, ...marks } }, (previous, row) => sessionFromPatch(previous, row, false));
  scheduleSeenCheck();
}
/** The user saw this finished turn. Hold the same turn seen here while the receipt reaches the manager. */
export function markResultSeen(s: Session, position?: ReadPosition) {
  if (isSupervisorSession(s) || !(unseen(s) || unreadCompletion(s))) return;
  const id = runtimeIdentity(s);
  const now = Date.now(), previous = state.seen[id];
  // A child listed only under its parent can advance without going through the main session list.
  if (previous && settleMark(s, previous, now)) return;
  const pending = newMark(s, now);
  if (position && state.features.includes("session_read_cursor")) pending.position = position;
  // A paged list can move on before the transcript does. Reconcile before publishing or sending a receipt.
  const summary = state.sessionSummaries.find((row) => runtimeIdentity(row) === id);
  const mark = summary ? settleMark(summary, pending, now) : pending;
  if (!mark) return;
  const seen = mark.recordedAt === undefined ? deliverSeen(s.machine_id, s.session_id, mark) : mark;
  set({ seen: { ...state.seen, [id]: seen } });
  scheduleSeenCheck();
}

const seenRetry = new ReadRetry();
/** Watermarked receipts use HTTP. Legacy rows use the socket when open, with HTTP as a fallback. */
function deliverSeen(mid: string, sid: string, mark: SeenMark, overHTTP = false): SeenMark {
  const at = Date.now();
  if (!mark.completedAt && !mark.position && !overHTTP && isOpen()) {
    send({ type: "seen", machine_id: mid, session_id: sid });
    return { ...mark, sentAt: at, route: "socket", answered: false };
  }
  const id = runtimeIdentity({ machine_id: mid, session_id: sid } as Session);
  const query = new URLSearchParams();
  if (mark.completedAt) query.set("completed_at", mark.completedAt);
  if (mark.position) {
    query.set("last_read_seq", String(mark.position.seq));
    if (mark.position.history) query.set("history", mark.position.history);
  }
  void api(`${sessionPath(mid, sid)}/seen${query.size ? `?${query}` : ""}`, { method: "POST" }).then(
    () => {
      const m = state.seen[id];
      if (m && m.sentAt === at) set({ seen: { ...state.seen, [id]: { ...m, answered: true } } });
    },
    (error: unknown) => { // goes again by itself, or once the socket is back (hello)
      if (retryableRead(error) && !seenRetry.waiting) seenRetry.later(sendUnanswered);
    },
  );
  return { ...mark, sentAt: at, route: "http", answered: false };
}

// A socket's seen not taken (no list showing it recorded) within SEEN_CONFIRM_MS goes again over HTTP (#1588).
let seenTimer: ReturnType<typeof setTimeout> | undefined;
function scheduleSeenCheck() {
  if (seenTimer !== undefined) return;
  const at = nextDue(state.seen, Date.now());
  if (at === undefined) return;
  seenTimer = setTimeout(() => {
    seenTimer = undefined;
    const due = dueMarks(state.seen, Date.now());
    if (due.length) {
      const seen = { ...state.seen };
      for (const id of due) {
        const [mid, sid] = JSON.parse(id) as [string, string];
        seen[id] = deliverSeen(mid, sid, seen[id], true);
      }
      set({ seen });
    }
    scheduleSeenCheck();
  }, Math.max(at - Date.now(), 100));
}

/** A new connection's hello: what it has not answered goes again (a socket's seen may have gone with the old one). */
export function resendSeen() {
  seenRetry.reset();
  sendUnanswered();
}

function sendUnanswered() {
  const ids = unansweredMarks(state.seen, Date.now());
  if (!ids.length) return;
  const seen = { ...state.seen };
  for (const id of ids) {
    const [mid, sid] = JSON.parse(id) as [string, string];
    seen[id] = deliverSeen(mid, sid, seen[id]);
  }
  set({ seen });
  scheduleSeenCheck();
}
export function resetSeenDelivery() {
  clearTimeout(seenTimer);
  seenTimer = undefined;
  seenRetry.reset();
}
