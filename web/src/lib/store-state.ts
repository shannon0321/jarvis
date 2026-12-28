import { useRef, useSyncExternalStore } from "react";
import { availableConversation, hasDeletedConversations } from "./conversation-deleted";
import { NO_LINK, type ConnLink } from "./connection";
import { unreachable } from "./shell";
import { nextLaunchExpiry, registerLaunchRowObserver, settledLaunches } from "./launch-handoff";
import { heldRows, liveMarks, settleMarks, type SeenMarks } from "./seen-outbox";
import { releaseAttachments } from "./attachments";
import { UNREAD_PINS, type AgentPins } from "./pins";
import type { AgentMutes } from "./agent-groups";
import type { AgentLaunch } from "./new-agent";
import type { OutboxEntry } from "./outbox";
import type { Todo } from "./todos";
import type { AnsweredCard } from "./store-interactions";
import type { ListCounts } from "./session-list";
import type { AssistantInfo, Interaction, Machine, MeshHub, Session } from "./types";

export type Conn = "connecting" | "online" | "offline";
export interface State {
  conn: Conn;
  /** What is behind `conn` once it dropped: since when, the next try, a restart, the network (lib/connection.ts). */
  link: ConnLink;
  version: string;
  /** What the hub can do (hello `features`): terminal_stream, terminal_control… */
  features: string[];
  /** Whether the hub's push grading switch is enabled (`hello.push_grading` / `push_grading` event). */
  pushGrading: boolean;
  /** The user's language as the hub keeps it (`hello.locale` / `locale` event); "" before a hello says one. */
  userLocale: string;
  /** This hub's name and its interconnected group; empty on older hubs. */
  hubName: string;
  mesh: MeshHub[];
  machines: Machine[];
  sessions: Record<string, Session[]>;
  /** Compact list rows never overwrite a chat's complete details in sessions. */
  sessionSummaries: Session[];
  sessionCounts: ListCounts | null;
  /** List rows of open tasks' agents the Agents window does not hold, by runtimeIdentity (#3274): the list's deltas
   *  for them and an exact lookup for one no list has, so a task's state never reads a missing agent as stopped. */
  taskRows: Record<string, Session>;
  /** Counts the changes of the sessions the hub pushed (lib/rows/sessions.ts), so what looks one up there looks again. */
  pushedSessions: number;
  /** Finished agents this page marked seen that the hub has not recorded yet, by runtimeIdentity (lib/seen-outbox.ts):
   *  the rows in `sessions` and `sessionSummaries` are held seen meanwhile, the paged list's rows by the row itself. */
  seen: SeenMarks;
  interactions: Interaction[];
  /** Cards this page just answered, by interaction id: shown answered (with the picks) for a moment, not clickable. */
  answered: Record<string, AnsweredCard>;
  assistant: AssistantInfo | null;
  /** Manager of the assistant snapshot restored from disk, or null when no snapshot is in use. */
  assistantSnapshotManager: string | null;
  assistantError: string | null;
  mutes: AgentMutes;
  /** Pinned spaces / agents (GET /pins): the top of the Agents list. */
  pins: AgentPins;
  loaded: boolean;
  launches: Record<string, AgentLaunch>;
  /** Messages other pages sent for a conversation (`mid/sid`), shown there until the transcript has them (lib/outbox.ts). */
  outbox: Record<string, OutboxEntry[]>;
  todos: Todo[];
  todosSupported: boolean;
  todosLoaded: boolean;
  todosError: string | null;
  spacesSupported: boolean;
}
const initialState = (): State => ({
  conn: "connecting",
  link: { ...NO_LINK, networkUp: networkUp() },
  version: "",
  features: [],
  pushGrading: false,
  userLocale: "",
  hubName: "",
  mesh: [],
  machines: [],
  sessions: {},
  sessionSummaries: [],
  sessionCounts: null,
  taskRows: {},
  pushedSessions: 0,
  seen: {},
  interactions: [],
  answered: {},
  assistant: null,
  assistantSnapshotManager: null,
  assistantError: null,
  mutes: { spaces: [], sessions: [], allowed: [] },
  pins: UNREAD_PINS,
  loaded: false,
  launches: {},
  outbox: {},
  todos: [],
  todosSupported: true,
  todosLoaded: false,
  todosError: null,
  spacesSupported: true,
});
export let state = initialState();
const listeners = new Set<() => void>();

// What a hub push changes is in `state` at once (getState, the code after it), but the views hear of it once per
// animation frame: a busy hub sends a burst of frames each tick (machines, every machine's sessions, each pending
// card), and telling the views after each one rendered the page that many times. Everything else (a click, an answer
// coming back) still tells them at once: an optimistic update is on screen before the code after it reads the page.
let pushing = false;
let notifyFrame: number | undefined;
let notifyTimer: ReturnType<typeof setTimeout> | undefined;
// a hidden tab runs no animation frames: the timer tells the views in the end anyway
const NOTIFY_FALLBACK_MS = 100;
// Session deltas merge once before the next read, immediate update, or frame notification.
type SessionDeltaCommit = () => Partial<State> | undefined;
let pending: SessionDeltaCommit | undefined;

export function deferSessionDeltas(apply: SessionDeltaCommit) {
  pending = apply;
  notifySoon();
}

export function applyPendingSessions() {
  if (!pending) return;
  const apply = pending;
  pending = undefined;
  const patch = apply();
  if (patch) applyPatch(patch);
}

export function batchPush(apply: () => void) {
  const wasPushing = pushing;
  pushing = true;
  try {
    apply();
  } finally {
    pushing = wasPushing;
  }
}
export function notify() {
  applyPendingSessions();
  if (notifyFrame !== undefined) cancelAnimationFrame(notifyFrame);
  clearTimeout(notifyTimer);
  notifyFrame = notifyTimer = undefined;
  listeners.forEach((l) => l());
}

function notifySoon() {
  if (notifyTimer !== undefined) return;
  notifyTimer = setTimeout(notify, NOTIFY_FALLBACK_MS);
  if (typeof requestAnimationFrame === "function") notifyFrame = requestAnimationFrame(notify);
}

function applyPatch(patch: Partial<State>) {
  const next = { ...state, ...patch };
  // Most sessions never encounter a deletion: only filter affected collections once one is known.
  if (hasDeletedConversations()) {
    for (const [mid, list] of Object.entries(patch.sessions ?? {})) {
      if (!list.every(availableConversation)) next.sessions = { ...next.sessions, [mid]: list.filter(availableConversation) };
    }
    if (patch.sessionSummaries?.every(availableConversation) === false) next.sessionSummaries = next.sessionSummaries.filter(availableConversation);
    if (patch.assistant?.conversations.every(availableConversation) === false) next.assistant = { ...patch.assistant, conversations: patch.assistant.conversations.filter(availableConversation) };
  }
  state = holdSeen(next, patch);
  state = settleLaunchState(state, patch);
}

export function set(patch: Partial<State>) {
  applyPendingSessions();
  applyPatch(patch);
  if (pushing) notifySoon();
  else notify();
}

let handoffTimer: ReturnType<typeof setTimeout> | undefined;

function scheduleLaunchExpiry(launches: Record<string, AgentLaunch>, now: number) {
  clearTimeout(handoffTimer);
  handoffTimer = undefined;
  const delay = nextLaunchExpiry(launches, now);
  if (delay === undefined) return;
  handoffTimer = setTimeout(() => {
    handoffTimer = undefined;
    const rows = [...Object.values(state.sessions).flat(), ...state.sessionSummaries];
    const next = settledLaunches(state.launches, rows, Date.now());
    if (next !== state.launches) set({ launches: next });
  }, delay + 10);
}

/** Settles ready launch handoffs once hub session rows confirm working / terminal state or the handoff window expires (#12380). */
function settleLaunchState(next: State, patch: Partial<State>): State {
  if (!Object.keys(next.launches).length || !("sessions" in patch || "sessionSummaries" in patch || "launches" in patch)) return next;
  const now = Date.now();
  const rows = [...Object.values(next.sessions).flat(), ...next.sessionSummaries];
  const launches = settledLaunches(next.launches, rows, now);
  scheduleLaunchExpiry(launches, now);
  return launches === next.launches ? next : { ...next, launches };
}

registerLaunchRowObserver((rows) => {
  if (!Object.keys(state.launches).length) return;
  const launches = settledLaunches(state.launches, rows, Date.now());
  if (launches !== state.launches) set({ launches });
});

/** Rows whose seen mark still holds them are shown seen, whichever way they came in (a push, a page of the list, an
 *  HTTP answer). A mark the hub's rows show recorded settles (it holds only rows read before, for SEEN_SETTLE_MS: the
 *  sidebar's own list may not have read since); one whose agent moved on (a new turn, work, a question) goes
 *  (lib/seen-outbox.ts). */
function holdSeen(next: State, patch: Partial<State>): State {
  if (!Object.keys(next.seen).length || !("sessions" in patch || "sessionSummaries" in patch || "assistant" in patch || "seen" in patch)) return next;
  const now = Date.now();
  let marks = liveMarks(next.seen, now);
  for (const rows of Object.values(next.sessions)) marks = settleMarks(rows, marks, now);
  marks = settleMarks(next.sessionSummaries, marks, now);
  const sessions: Record<string, Session[]> = {};
  let changed = false;
  for (const [mid, rows] of Object.entries(next.sessions)) {
    sessions[mid] = heldRows(rows, marks, now);
    changed ||= sessions[mid] !== rows;
  }
  const summaries = heldRows(next.sessionSummaries, marks, now);
  const assistant = next.assistant;
  const conversations = assistant ? heldRows(assistant.conversations, marks, now) : undefined;
  return {
    ...next,
    seen: marks,
    ...(changed ? { sessions } : {}),
    ...(summaries !== next.sessionSummaries ? { sessionSummaries: summaries } : {}),
    ...(assistant && conversations && conversations !== assistant.conversations ? { assistant: { ...assistant, conversations } } : {}),
  };
}
/** Tells the views now of the pushes still waiting for the next frame, if any: for code that keeps something tied to
 *  the session the page draws, read from the state right after a request returns (lib/ultracode.ts setUltracode), so
 *  the page draws that same session with it rather than an older one for a frame. */
export function flushPushes() {
  if (notifyTimer !== undefined) notify();
}

export function getState() {
  applyPendingSessions();
  return state;
}
// Selectors may build new arrays / plain objects: a result shallow-equal to the last one is the last one, so
// useSyncExternalStore sees a stable snapshot and only re-renders on a real change. Non-plain objects (Map, Set,
// Date, RegExp, class instances) compare by Object.is so empty Object.keys never alias distinct instances.
export function shallowEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((x, i) => Object.is(x, b[i]));
  const pa = Object.getPrototypeOf(a);
  if ((pa !== Object.prototype && pa !== null) || pa !== Object.getPrototypeOf(b)) return false;
  const ka = Object.keys(a);
  return ka.length === Object.keys(b).length && ka.every((k) => Object.hasOwn(b, k) && Object.is((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]));
}

/** Called after every change of the state (lib/error-reports-start.ts watches the hello's features). */
export const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
};
/** What `read` picks out of something that changes: the same value while what it picks is shallowly equal. */
export function usePicked<T>(subscribe: (listener: () => void) => () => void, read: () => T): T {
  const last = useRef<{ v: T } | null>(null);
  const get = () => {
    const v = read();
    if (last.current && shallowEqual(last.current.v, v)) return last.current.v;
    last.current = { v };
    return v;
  };
  return useSyncExternalStore(subscribe, get, get); // the third: static rendering (tests)
}
export const useStore = <T,>(select: (s: State) => T): T => usePicked(subscribe, () => select(state));

// The page's Offline (lib/shell.ts unreachable) as one flag, followed from every change of the state whatever is drawn:
// a list drawn while the socket retries says Offline as the page does, not Loading… (audit item 36).
let hubAway = false;
const readHubAway = () => (hubAway = unreachable(hubAway, state.conn, state.loaded));
subscribe(() => void readHubAway());

/** Whether the hub has not been reached since the page opened and the socket has given up for now (lib/shell.ts
 *  unreachable): App.tsx's Offline page and the Agents list read this one flag, so they always agree. */
export function useHubUnreachable(): boolean {
  return useSyncExternalStore(subscribe, readHubAway, readHubAway);
}
export function networkUp(): boolean {
  return typeof navigator === "undefined" || navigator.onLine !== false;
}
export function resetState() {
  pending = undefined;
  hubAway = false;
  clearTimeout(handoffTimer);
  handoffTimer = undefined;
  Object.values(state.launches).forEach((launch) => releaseAttachments(launch.attachments));
  const { version, hubName, mesh } = state;
  set({ ...initialState(), version, hubName, mesh });
}
