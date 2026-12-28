import { api, credentialOwner } from "./api";
import { refreshAgentsDisplay } from "./agents-display";
import { pinsOf, UNREAD_PINS, type AgentPins } from "./pins";
import { runtimeSessions } from "./runtime-list";
import { SESSIONS_LIST_FEATURE } from "./session-list";
import { ReadRetry, retryableRead } from "./read-retry";
import { sameValue, stableValue } from "./stable-lines";
import { numbered } from "./store-read";
import { refreshAssistant } from "./store-assistant";
import { interactionRevision, mergeInteractions } from "./store-interactions";
import { mergeSessionRefresh, sessionRevision } from "./store-sessions";
import { applyPendingSessions, set, state, type State } from "./store-state";
import { refreshTodos } from "./store-todos";
import type { AgentMutes } from "./agent-groups";
import type { Interaction, Machine, Session } from "./types";

// Each preference save sends a whole PUT. Refreshes and rollbacks apply only when their save revision still matches.
const mutesSaves = { rev: 0, out: 0 };
const pinsSaves = { rev: 0, out: 0 };

/** Shows `next` at once and PUTs it; on failure puts back what was before, unless a later change came, and throws. */
async function save<K extends "mutes" | "pins">(key: K, path: string, next: State[K], saves: { rev: number; out: number }, beforeRollback?: () => void) {
  const owner = credentialOwner();
  const before = state[key];
  const change = ++saves.rev;
  saves.out++;
  set({ [key]: next } as Partial<State>);
  try {
    await api(path, { method: "PUT", json: next });
  } catch (e) {
    if (change === saves.rev && owner === credentialOwner()) {
      beforeRollback?.();
      set({ [key]: before } as Partial<State>);
    }
    throw e;
  } finally {
    saves.out--;
  }
}

/** "Mute" (optimistic): PUT /mutes; throws when the hub refuses, with the mutes put back. */
export function saveMutes(mutes: AgentMutes): Promise<void> {
  return save("mutes", "/mutes", mutes, mutesSaves);
}

/** One machine's new state over what the list has: the hub's next \`machines\` push says the same, this only does not
 * wait for it (iOS AppModel.applyMachine). */
export function applyMachine(m: Machine) {
  if (!state.machines.some((x) => x.id === m.id)) return;
  machinesRev++;
  set({ machines: stableMachines(state.machines, state.machines.map((x) => (x.id === m.id ? { ...x, ...m } : x))) });
}

/** `next`, with each machine that is the same as `prev`'s of that id (sameValue) kept as `prev`'s object, and `prev`
 *  itself when nothing changed: the hub sends its whole list again on events that often leave this page's as it was
 *  (an extension's features, a device report), and a new array of new rows redrew every view that reads the list. */
function stableMachines(prev: Machine[], next: Machine[]): Machine[] {
  const before = new Map(prev.map((m) => [m.id, m]));
  let same = prev.length === next.length;
  const out = next.map((m, i) => {
    const old = before.get(m.id);
    const kept = old && sameValue(old, m) ? old : m;
    same &&= kept === prev[i];
    return kept;
  });
  return same ? prev : out;
}

/** "Pin" (optimistic): PUT /pins; throws when the hub refuses, with the pins put back. */
export function savePins(pins: AgentPins, beforeRollback?: () => void): Promise<void> {
  return save("pins", "/pins", pins, pinsSaves, beforeRollback);
}

// refresh() calls, numbered the same way: one that started before the last one applied, or before reset(), is older
// than what the page shows and is dropped whole.
const refreshes = { asked: 0, applied: 0 };
// Bumped by every machines push and applyMachine(): a GET /machines answer asked for before one of them is older.
let machinesRev = 0;
export function receiveMachines(machines: Machine[]) {
  machinesRev++;
  set({ machines: stableMachines(state.machines, machines) });
}

const interactionsAsked = numbered<{ interactions: Interaction[] }>("/interactions");
const interactionsRetry = new ReadRetry();
/** What waits for the owner: shown as soon as it is known, whatever else is being read, and asked for again by itself. */
async function refreshInteractions(): Promise<void> {
  const before = interactionRevision();
  const { answer, fresh } = interactionsAsked.ask();
  try {
    const { interactions } = await answer;
    if (!fresh()) return;
    interactionsRetry.reset();
    set({ interactions: mergeInteractions(interactions ?? [], before) });
  } catch (e) {
    if (fresh() && retryableRead(e)) interactionsRetry.later(() => void refreshInteractions());
  }
}

const marksRetry = new ReadRetry();
const marksAsked = numbered("/pins", () => Promise.allSettled([api<AgentMutes>("/mutes"), api<Partial<AgentPins>>("/pins")]));
/** The mutes and pins. The hub tells no other tab or device of a change and each save sends the whole list, so a window
 *  that comes to the front reads them again: a save on an old list would undo what another one changed. */
async function refreshMarks() {
  // the answers count only if this page changes nothing while they are on their way, and had no change out when they left
  const mutesAt = mutesSaves.out ? -1 : mutesSaves.rev;
  const pinsAt = pinsSaves.out ? -1 : pinsSaves.rev;
  const { answer, fresh } = marksAsked.ask();
  const [mutes, pins] = await answer;
  if (!fresh()) return;
  const patch: Partial<State> = {};
  if (mutes.status === "fulfilled" && mutesAt === mutesSaves.rev) patch.mutes = stableValue(state.mutes, { spaces: mutes.value.spaces ?? [], sessions: mutes.value.sessions ?? [], allowed: mutes.value.allowed ?? [] });
  if (pins.status === "fulfilled" && pinsAt === pinsSaves.rev) patch.pins = stableValue(state.pins === UNREAD_PINS ? undefined : state.pins, pinsOf(pins.value));
  set(patch);
  if ([mutes, pins].some((read) => read.status === "rejected" && retryableRead(read.reason))) marksRetry.later(() => void refreshMarks());
  else marksRetry.reset();
}
if (typeof window !== "undefined") window.addEventListener("focus", () => { if (state.loaded) void refreshMarks(); });

export async function refresh() {
  void refreshAgentsDisplay();
  const gen = ++refreshes.asked;
  const owner = credentialOwner();
  const machinesAt = machinesRev;
  const sessionsAt = sessionRevision();
  interactionsRetry.reset();
  marksRetry.reset();
  const interactionsDone = refreshInteractions();
  // The main conversation must not wait for the slowest sidebar request. refreshAssistant also guards
  // against an earlier login or manager's answer and invalidates a superseded cached main conversation.
  const assistantDone = refreshAssistant().catch(() => {});
  // By to-do (the default, #2812) can use the to-dos as soon as they answer.
  const todosDone = refreshTodos();
  const [sessions, machines] = await Promise.allSettled([
    state.features.includes(SESSIONS_LIST_FEATURE)
      ? runtimeSessions.load().then(() => null)
      : state.loaded ? Promise.resolve(null) : api<{ sessions: Session[] }>("/sessions"),
    api<{ machines: Machine[] }>("/machines"),
    refreshMarks(),
    // keep the cold-start loaded gate until the main reference, or its error, and what waits for the owner are known
    assistantDone,
    interactionsDone,
  ]);
  if (gen < refreshes.applied || owner !== credentialOwner()) return todosDone;
  refreshes.applied = gen;

  applyPendingSessions();
  const patch: Partial<State> = { loaded: true };
  if (sessions.status === "fulfilled" && sessions.value) {
    patch.sessions = mergeSessionRefresh(sessions.value.sessions ?? [], sessionsAt);
  }
  if (machines.status === "fulfilled" && machinesAt === machinesRev) patch.machines = stableMachines(state.machines, machines.value.machines ?? []);
  set(patch);
  await Promise.all([todosDone, assistantDone]);
}

export function resetRefresh() {
  mutesSaves.rev++;
  pinsSaves.rev++;
  refreshes.applied = ++refreshes.asked;
  interactionsAsked.forget();
  marksAsked.forget();
  interactionsRetry.reset();
  marksRetry.reset();
}
