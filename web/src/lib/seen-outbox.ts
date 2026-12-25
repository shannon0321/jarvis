// The finished agents this page marked seen that the hub has not recorded yet (the app's SeenOutbox, #1588;
// AGENTS/protocol/agent-states.md "Seen"). A `seen` sent over a socket that is still connecting, or that looks open but is
// gone (a laptop waking up, a tab coming back after its socket went quiet), is lost without a word: the hub kept the
// agent Unread and the page showed it green again with the next list. A mark stays until a list from the hub shows it
// recorded (a later `seen_at`) or the agent moved on; until then the agent is shown seen and the mark goes again
// (over HTTP when the socket's is not taken in time, over the socket again after a reconnect).
//
// Once one of the hub's lists shows it recorded, the mark still holds the rows of the lists that have not read since
// (SEEN_SETTLE_MS): each list reads on its own hints, at most once in two seconds, so the sidebar's list could still
// have the row Unread when the chat's own read already had it seen, and the row went green again until it read. The
// hub's counts read with such rows still count the agent Unread too (heldCounts).
//
// Only the hub's own times are compared with each other (its `seen_at`, the machine's `updated_at`): the page's clock
// only says when to try again and when to give up.
import { stateOf } from "./format";
import { runtimeIdentity } from "./runtime-list";
import type { ListCounts } from "./session-list";
import { timeMs } from "./times";
import type { Session } from "./types";

/** How long a mark sent over the socket gets before it goes again over HTTP, which answers. */
export const SEEN_CONFIRM_MS = 5_000;
/** Given up after this: the hub was out of reach all along. */
export const SEEN_KEEP_MS = 10 * 60_000;
/** The machine touched the finished agent's transcript without a new turn (the hub's own slack is 2 s). */
const SEEN_SAME_TURN_MS = 2_000;
/** How long a mark the hub recorded still holds the rows of lists that have not read since (a list reads at most once
 *  in two seconds, a group's counts once in 1.5 s): well past both. */
export const SEEN_SETTLE_MS = 15_000;

export interface SeenMark {
  /** The hub's `seen_at` and the agent's `updated_at` when it was marked (ms). */
  seenBefore: number;
  updatedBefore: number;
  completedAt?: string;
  /** The `seen_at` this page wrote into its own copy ("Mark all as seen"): not the hub's record. */
  localSeenAt?: string;
  /** On the page's clock. */
  markedAt: number;
  sentAt: number;
  route: "socket" | "http";
  /** The hub answered the HTTP request: nothing more to send, only the list to wait for. */
  answered: boolean;
  /** When a list from the hub first showed it recorded (page clock): nothing more to send; it holds only the rows of
   *  lists that have not read since, for SEEN_SETTLE_MS. */
  recordedAt?: number;
}

/** By the agent's runtimeIdentity (lib/runtime-list.ts). */
export type SeenMarks = Readonly<Record<string, SeenMark>>;

const expired = (m: SeenMark, now: number) => now - m.markedAt > SEEN_KEEP_MS || (m.recordedAt !== undefined && now - m.recordedAt > SEEN_SETTLE_MS);

/** Retain the manager's microsecond ordering when both times fall in one browser millisecond. */
function compareCompletion(a?: string, b?: string): number {
  const fraction = (at?: string) => (at?.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return timeMs(a) - timeMs(b) || Number(fraction(a)) - Number(fraction(b));
}

/** Its last turn ended after anybody last looked at it, by the hub's own Unread rule (agentState in
 *  server/internal/assistant/fleet.go): its host says the turn ended and nobody looked there (`done`), and the hub's
 *  `seen_at` is the zero time or earlier than `updated_at` by more than the hub's slack. A row without `seen_at` (a hub
 *  that does not send it) says nothing. */
export function turnUnseen(s: Session): boolean {
  if (s.completed_at) {
    return (s.status === "idle" || s.status === "done") && compareCompletion(s.seen_at, s.completed_at) < 0;
  }
  if (s.status !== "done" || s.seen_at === undefined) return false;
  const seen = timeMs(s.seen_at);
  return seen <= 0 || seen < timeMs(s.updated_at) - SEEN_SAME_TURN_MS;
}

/** Whether `s` is a to-do supervisor Agent (`todo_role === "leader"`). Its routine inspection turns are never user-facing unread deliverables. */
export function isSupervisorSession(s: Pick<Session, "todo_role">): boolean {
  return s.todo_role === "leader";
}

/** Finished, not opened (#14447): an Agent whose last turn nobody has looked at (turnUnseen), though its state is Seen:
 *  the hub's work-state triage (`work`) took it out of Unread (a turn done, or a wait the hub ends by itself), and past
 *  Just finished's three hours nothing else says so (AGENTS/protocol/agent-states.md "Finished, not opened"). Not the
 *  assistant's conversations, which the triage leaves alone, nor to-do supervisor Agents. */
export function unopened(s: Session): boolean {
  return !s.assistant && !isSupervisorSession(s) && stateOf(s) === "idle" && Boolean(s.work) && turnUnseen(s);
}

/** Finished and not seen yet: Unread, Just finished (seen as far as its state goes, but nobody looked, #9751), or
 *  Finished, not opened (#14447). */
export function unseen(s: Session): boolean {
  if (isSupervisorSession(s)) return false;
  const st = stateOf(s);
  return st === "unread" || (st === "idle" && Boolean(s.work?.just_finished)) || unopened(s);
}

/** `s` as seen: no longer Unread, nor Just finished, and its last turn seen (no longer Finished, not opened). */
export function seenCopy(s: Session, localSeenAt?: string): Session {
  return { ...s, state: "idle", ...(s.work?.just_finished ? { work: { ...s.work, just_finished: false } } : {}), ...(turnUnseen(s) ? { seen_at: localSeenAt ?? s.completed_at ?? s.updated_at } : {}) };
}

/** A mark for `s` as the page has it now; only an unseen one (Unread, Just finished, Finished, not opened) waits for
 *  the hub. */
export function newMark(s: Session, now: number, localSeenAt?: string): SeenMark | undefined {
  if (!unseen(s)) return undefined;
  // The same instant in an alternate UTC representation, distinguishable from the manager's own receipt.
  const optimistic = s.completed_at ? s.completed_at.replace(/Z$/, "+00:00") : localSeenAt;
  return { seenBefore: timeMs(s.seen_at), updatedBefore: timeMs(s.updated_at), completedAt: s.completed_at, localSeenAt: optimistic, markedAt: now, sentAt: now, route: "socket", answered: false };
}

/** The hub's row shows the mark taken: a `seen_at` later than the one it had (not the page's own). */
function markRecorded(s: Session, m: SeenMark): boolean {
  if (m.completedAt) return s.completed_at === m.completedAt && Boolean(s.seen_at) && !turnUnseen(s) && s.seen_at !== m.localSeenAt;
  return timeMs(s.seen_at) > m.seenBefore && s.seen_at !== m.localSeenAt;
}

/** The hub's row says the agent moved on since the look (a new turn ended, it works or needs you again), or the mark is
 *  too old: the mark is done with, whatever any list says. */
function markEnded(s: Session, m: SeenMark, now: number): boolean {
  if (expired(m, now)) return true;
  if (m.completedAt || s.completed_at) {
    const order = compareCompletion(s.completed_at, m.completedAt);
    if (order !== 0) return order > 0;
  } else if (timeMs(s.updated_at) > m.updatedBefore + SEEN_SAME_TURN_MS) {
    return true;
  }
  const st = stateOf(s);
  return st === "working" || st === "needs_you";
}

/** The hub's row says the mark is over for this row: recorded, or the agent moved on (markEnded). */
export function markOver(s: Session, m: SeenMark, now: number): boolean {
  return markRecorded(s, m) || markEnded(s, m, now);
}

/** Reconcile a receipt with a session row from the hub. */
export function settleMark(s: Session, mark: SeenMark, now: number): SeenMark | undefined {
  if (markEnded(s, mark, now)) return undefined;
  return mark.recordedAt === undefined && markRecorded(s, mark) ? { ...mark, recordedAt: now } : mark;
}

/** The row as the page shows it: an unseen one whose mark still holds it is seen. A row read before the hub recorded the
 *  mark is held too while the mark settles (SEEN_SETTLE_MS), however another list already showed it recorded. */
export function heldSeen(s: Session, m: SeenMark | undefined, now: number): Session {
  return m && unseen(s) && !markOver(s, m, now) ? seenCopy(s, m.localSeenAt) : s;
}

/** `marks` after the hub's `rows`: a mark a row shows recorded is settling from now (recordedAt), one a row shows the
 *  agent moved on from goes. The same object when nothing changed. */
export function settleMarks(rows: Iterable<Session>, marks: SeenMarks, now: number): SeenMarks {
  let out: Record<string, SeenMark> | undefined;
  for (const s of rows) {
    const id = runtimeIdentity(s);
    const m = (out ?? marks)[id];
    if (!m) continue;
    const settled = settleMark(s, m, now);
    if (settled === m) continue;
    out ??= { ...marks };
    if (settled) out[id] = settled;
    else delete out[id];
  }
  return out ?? marks;
}

/** `counts` as the page shows them, read with `rows` (as the list read them): an agent those rows still have Unread
 *  (or Just finished) that a mark holds seen is no longer counted so; the same object when none is. */
export function heldCounts(counts: ListCounts, rows: readonly Session[], marks: SeenMarks, now: number): ListCounts {
  let unread = 0, finished = 0;
  for (const s of rows) {
    const m = marks[runtimeIdentity(s)];
    if (!m || heldSeen(s, m, now) === s) continue;
    if (s.state === "unread") unread++;
    else if (s.work?.just_finished) finished++;
  }
  if (!unread && !finished) return counts;
  const state = { ...counts.state };
  if (unread) {
    const was = state.unread ?? 0;
    const held = Math.min(unread, was);
    state.unread = was - held;
    state.idle = (state.idle ?? 0) + held;
  }
  return { ...counts, state, ...(finished && counts.just_finished !== undefined ? { just_finished: Math.max(0, counts.just_finished - finished) } : {}) };
}

/** `rows` as the page shows them; the same array when no mark holds any of them. */
export function heldRows(rows: Session[], marks: SeenMarks, now: number): Session[] {
  let out = rows;
  rows.forEach((s, i) => {
    const shown = heldSeen(s, marks[runtimeIdentity(s)], now);
    if (shown === s) return;
    if (out === rows) out = [...rows];
    out[i] = shown;
  });
  return out;
}

/** The marks still kept: the expired ones go (their agents were never listed again). */
export function liveMarks(marks: SeenMarks, now: number): SeenMarks {
  const gone = Object.keys(marks).filter((key) => expired(marks[key], now));
  if (!gone.length) return marks;
  const out = { ...marks };
  for (const key of gone) delete out[key];
  return out;
}

const waiting = (m: SeenMark, now: number) => m.route === "socket" && !m.answered && m.recordedAt === undefined && !expired(m, now);

/** Marks sent over the socket and not taken within SEEN_CONFIRM_MS: for HTTP now. */
export function dueMarks(marks: SeenMarks, now: number): string[] {
  return Object.keys(marks).filter((key) => waiting(marks[key], now) && now - marks[key].sentAt >= SEEN_CONFIRM_MS);
}

/** When the next mark sent over the socket is due (page clock, ms), if any. */
export function nextDue(marks: SeenMarks, now: number): number | undefined {
  const at = Object.values(marks).filter((m) => waiting(m, now)).map((m) => m.sentAt + SEEN_CONFIRM_MS);
  return at.length ? Math.min(...at) : undefined;
}

/** Not answered yet: sent again once the socket is back (an HTTP request that failed waits for that). */
export function unansweredMarks(marks: SeenMarks, now: number): string[] {
  return Object.keys(marks).filter((key) => !marks[key].answered && marks[key].recordedAt === undefined && !expired(marks[key], now));
}
