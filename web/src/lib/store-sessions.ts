import { api, credentialOwner } from "./api";
import { availableConversation, conversationKeyDeleted, deletedConversation, rememberConversationDeleted } from "./conversation-deleted";
import { forgetSentHistory } from "./send-history";
import { onRuntimeChanges, refreshListDisplay, runtimeIdentity, runtimeRemoval, runtimeSessions, SESSIONS_LOOKUP_FEATURE } from "./runtime-list";
import { computerListed, onPushedSessions, pushedSession, sessionsVersion } from "./rows/sessions";
import { rowsLoaded } from "./rows/store";
import { isSessionSummary, sessionFromPatch, sessionFromSnapshot, sessionFromSummary } from "./session-entity";
import { sessionTuple } from "./session-identity";
import { decodeSessionInventory } from "./session-row-decoder";
import { aliasOwners, SessionDelta, sessionRow, SESSIONS_DELTA_FEATURE, sessionRefreshed, sessionSnapshot } from "./sessions-delta";
import { askAboutUnlisted, forgetAssistantConversation, syncAssistant } from "./store-assistant";
import { forgetSessionStream } from "./store-session-streams";
import { send } from "./store-socket";
import { applyPendingSessions, deferSessionDeltas, getState, set, state, type State } from "./store-state";
import { sameValue } from "./stable-lines";
import { makeSessionLookup, type SessionLookup } from "./todos";
import type { AssistantInfo, Session, SessionInventory } from "./types";
import type { OutboxEntry } from "./outbox";

const pendingSessions = new Map<string, SessionDelta>();

function drainSessionDeltas() {
  if (!pendingSessions.size) return;
  let sessions = state.sessions;
  let assistant: Partial<State> = {};
  for (const [mid, changes] of pendingSessions) {
    pendingSessions.delete(mid);
    const list = changes.apply(sessions[mid] ?? []);
    if (list === sessions[mid]) continue;
    if (sessions === state.sessions) sessions = { ...sessions };
    sessions[mid] = list;
    if (state.assistant?.machine_id === mid) assistant = syncAssistant(mid, list, false);
  }
  if (sessions !== state.sessions) return { sessions, ...assistant };
}
let listedFull = new Map<string, Session>();
const rowHints = new Map<string, Session>();
const ROW_HINT_LIMIT = 100;
runtimeSessions.subscribe(() => {
  const { rows, counts } = runtimeSessions.getSnapshot();
  if (rows !== state.sessionSummaries && !runtimeSessions.isSummary()) {
    const next = new Map(rows.map((row) => [runtimeIdentity(row), row]));
    applyCompleteSessions(rows.filter((row) => listedFull.get(runtimeIdentity(row)) !== row));
    listedFull = next;
  }
  if (rows !== state.sessionSummaries || counts !== state.sessionCounts) set({ sessionSummaries: rows, sessionCounts: counts });
});
onRuntimeChanges((upsert, remove) => {
  for (const row of upsert) if (rowHints.has(runtimeIdentity(row))) rowHints.set(runtimeIdentity(row), row);
  // Older paged hubs return complete rows. Update only details already retained; never materialize the delta backlog.
  const known = new Set(Object.values(state.sessions).flat().map(runtimeIdentity));
  const updates = runtimeSessions.isSummary() ? [] : upsert.filter((row) => known.has(runtimeIdentity(row)));
  applyCompleteSessions(updates, remove);
  followConversations(upsert);
  keepTaskRows(upsert, remove.map(runtimeRemoval));
});

onPushedSessions(() => {
  if (!rowsLoaded("session")) return;
  keepTaskRows([]);
  if (sessionsVersion() !== state.pushedSessions) set({ pushedSessions: sessionsVersion() });
});

/** The assistant's conversations follow the list's changed rows (#9049). A socket in list mode (`sessions_list`) gets
 *  hints, never `sessions` / `sessions_delta`, so nothing else moves them: the Persona sidebar and All chats kept the
 *  state of the last /assistant read, and a conversation read mid-turn kept spinning after its turn had ended until a
 *  reload, a send or opening it. Its row in the conversations and the detail kept of it (which those lists lay over
 *  them) both take the change; no other row is made or kept from them. A conversation the held answer does not list
 *  (one another client made) has the answer read again instead (askAboutUnlisted, #10190). */
function followConversations(upsert: Session[]) {
  const a = state.assistant;
  if (!a || !upsert.length) return;
  const changed = new Map<string, Session>();
  for (const row of upsert) if (row.machine_id === a.machine_id) changed.set(row.session_id, row);
  if (!changed.size) return;
  askAboutUnlisted([...changed.values()]);
  const ids = new Set(a.conversations.map((c) => c.session_id));
  let moved = false;
  const conversations = a.conversations.map((c) => {
    const row = changed.get(c.session_id);
    const next = row ? (isSessionSummary(row) ? sessionFromSummary(c, row) : sessionFromSnapshot(c, row)) : c;
    if (next !== c) moved = true;
    return next;
  });
  // A complete list's rows went to the kept details already (applyCompleteSessions above).
  const kept = state.sessions[a.machine_id];
  let keptMoved = false;
  const nextKept = !kept || !runtimeSessions.isSummary() ? kept : kept.map((s) => {
    const row = changed.get(s.session_id);
    if (!row || !(s.assistant || ids.has(s.session_id))) return s;
    const next = sessionFromSummary(s, row);
    if (next !== s) keptMoved = true;
    return next;
  });
  if (!moved && !keptMoved) return;
  set({
    ...(moved ? { assistant: { ...a, conversations } } : {}),
    ...(keptMoved && nextKept ? { sessions: { ...state.sessions, [a.machine_id]: nextKept } } : {}),
  });
}

const sessionAt = (id: string) => JSON.parse(id) as [mid: string, sid: string];

/** The runtime identities of the open tasks' agents. */
function openTaskAgents(): Set<string> {
  const out = new Set<string>();
  for (const todo of state.todos) {
    if (todo.done_at) continue;
    for (const a of todo.agents ?? []) if (!a.released_at) out.add(runtimeIdentity({ machine_id: a.machine_id, session_id: a.session_id } as Session));
  }
  return out;
}

/** Keeps the list's newest rows of open tasks' agents (`taskRows`), whether the Agents window holds them or not. */
export function keepTaskRows(upsert: Session[], remove: string[] = []) {
  const agents = openTaskAgents();
  let rows = state.taskRows;
  const change = () => { if (rows === state.taskRows) rows = { ...rows }; };
  if (rowsLoaded("session")) {
    // The page has every session: a task's Agent is its row there, folded or not. Gone counts once its computer has listed.
    upsert = [...agents].flatMap((id) => pushedSession(...sessionAt(id)) ?? []);
    remove = Object.keys(rows).filter((id) => !pushedSession(...sessionAt(id)) && computerListed(sessionAt(id)[0]));
  }
  for (const row of upsert) {
    const id = runtimeIdentity(row);
    if (agents.has(id) && rows[id] !== row) { change(); rows[id] = row; }
  }
  for (const id of remove) if (id in rows) { change(); delete rows[id]; }
  for (const id of Object.keys(rows)) if (!agents.has(id)) { change(); delete rows[id]; }
  if (rows !== state.taskRows) set({ taskRows: rows });
}

/** `base`, and for an agent it does not have, the list's row of an open task's agent (`taskRows`). */
export function withTaskRows(base: SessionLookup, rows: Record<string, Session>): SessionLookup {
  return (mid, sid) => base(mid, sid) ?? rows[runtimeIdentity({ machine_id: mid, session_id: sid } as Session)];
}

/** How a task's agents are now, for its status, card and pill (#3274): the newest of the list's row (the Agents window or
 *  `taskRows`, which the list's deltas keep current) and the chat's complete row, which stops being refreshed once its
 *  chat closes. The complete row stands while it says the same about the agent's state, for its subagents and steps. */
export function taskSessionLookup(s: Pick<State, "sessions" | "sessionSummaries" | "taskRows">): SessionLookup {
  const full = makeSessionLookup(s.sessions);
  const listed = withTaskRows(s.sessionSummaries.length ? makeSessionLookup(s.sessionSummaries) : () => undefined, s.taskRows);
  return (mid, sid) => {
    const detail = full(mid, sid);
    const row = listed(mid, sid);
    if (!row || !detail || row === detail) return row ?? detail;
    if ((detail.rev ?? 0) > (row.rev ?? 0)) return detail;
    // New summaries carry all the tray's live work metadata. A same-state update can change counts/phase/progress
    // without changing work or pending cards; never let an older open-chat snapshot hide it.
    if (row.background_tasks_count !== undefined) return row;
    const same = row.state === detail.state && !!row.background_working === !!detail.background_working
      && (row.pending_interactions ?? 0) === (detail.pending_interactions ?? 0) && sameValue(row.work, detail.work);
    return same ? detail : row;
  };
}

let taskRowEpoch = 0;
const taskRowsAsked = new Set<string>();
/** An open task's agent that no list row or chat detail has (outside the Agents window and quiet since it loaded): one
 *  exact lookup for it (`sessions_lookup`), then the list's deltas keep it (#3274). */
export async function lookUpTaskAgents() {
  if (!state.features.includes(SESSIONS_LOOKUP_FEATURE)) return;
  const owner = credentialOwner();
  const epoch = taskRowEpoch;
  const current = () => epoch === taskRowEpoch && owner === credentialOwner();
  const listed = new Set(state.sessionSummaries.map(runtimeIdentity));
  const missing = [...openTaskAgents()].filter((id) => !taskRowsAsked.has(id) && !listed.has(id) && !(id in state.taskRows)
    && !computerListed(sessionAt(id)[0])
    && !(state.sessions[sessionAt(id)[0]] ?? []).some((s) => runtimeIdentity(s) === id));
  for (const id of missing.slice(0, 20)) {
    taskRowsAsked.add(id);
    const [mid, sid] = sessionAt(id);
    const params = new URLSearchParams({ summary: "1", limit: "1", machine_id: mid, session_id: sid });
    try {
      const page = await api<{ sessions?: Session[] }>(`/sessions?${params}`);
      if (!current()) return;
      const row = page?.sessions?.[0];
      if (row && runtimeIdentity(row) === id) keepTaskRows([row]);
    } catch {
      if (!current()) return;
      taskRowsAsked.delete(id); // asked again with the next todos or connection
    }
  }
}
/** A clicked filtered row may not belong to the unfiltered first page. Keep a small hint until exact lookup finishes. */
export function rememberSessionRow(row: Session) {
  if (row.deleted) { markConversationDeleted(row.machine_id, row.session_id); return; }
  if (!availableConversation(row)) return;
  const id = runtimeIdentity(row);
  rowHints.delete(id);
  rowHints.set(id, row);
  if (rowHints.size > ROW_HINT_LIMIT) rowHints.delete(rowHints.keys().next().value!);
  if (!state.features.includes(SESSIONS_LOOKUP_FEATURE) && !isSessionSummary(row)) applyCompleteSessions([row]);
}
/** Resolve a session row from the given store snapshot, falling back to cached row hints. */
export function sessionInState(
  s: Pick<State, "sessions" | "assistant" | "sessionSummaries">,
  mid: string,
  sid: string,
): Session | undefined {
  return deletedConversation(mid, sid) ?? sessionRow(s.sessions[mid], sid)
    ?? s.assistant?.conversations.find((row) => row.machine_id === mid && row.session_id === sid)
    ?? s.sessionSummaries.find((row) => row.machine_id === mid && row.session_id === sid)
    ?? pushedSession(mid, sid)
    ?? rowHints.get(runtimeIdentity({ machine_id: mid, session_id: sid } as Session));
}

export function getSession(mid: string, sid: string): Session | undefined {
  return sessionInState(getState(), mid, sid);
}

/** Complete snapshots replace optional fields as well: omitted task arrays must not survive from an older snapshot.
 *  `also` goes in the same update (one render for both). */
export function applyCompleteSessions(rows: Session[], remove: string[] = [], also: Partial<State> = {}) {
  writeSessionRows(rows, remove, also, sessionFromSnapshot);
}

export function writeSessionRows(rows: Session[], remove: string[], also: Partial<State>, merge: typeof sessionFromSnapshot) {
  applyPendingSessions();
  for (const row of rows) if (row.deleted) markConversationDeleted(row.machine_id, row.session_id);
  rows = rows.filter(availableConversation);
  if (!rows.length && !remove.length && !Object.keys(also).length) return;
  const updates = new Map<string, Map<string, Session>>();
  const machine = (mid: string) => {
    if (!updates.has(mid)) updates.set(mid, new Map((state.sessions[mid] ?? []).map((row) => [row.session_id, row])));
    return updates.get(mid)!;
  };
  let sessions = state.sessions;
  remove = remove.map(runtimeRemoval);
  for (const id of remove) {
    rowHints.delete(id);
    const [mid, sid] = JSON.parse(id) as [string, string];
    machine(mid).delete(sid);
  }
  for (const row of rows) {
    const records = machine(row.machine_id);
    records.set(row.session_id, merge(records.get(row.session_id), row));
  }
  for (const [mid, records] of updates) {
    const before = sessions[mid] ?? [];
    const after = [...records.values()];
    if (before.length === after.length && before.every((row, i) => row === after[i])) continue;
    if (sessions === state.sessions) sessions = { ...sessions };
    sessions[mid] = after;
  }

  const assistant = state.assistant;
  let changedAssistant: AssistantInfo | undefined;
  if (assistant) {
    const full = new Map(rows.map((row) => [runtimeIdentity(row), row]));
    const gone = new Set(remove);
    const conversations = assistant.conversations.filter((row) => !gone.has(runtimeIdentity(row))).map((row) => {
      const snapshot = full.get(runtimeIdentity(row));
      return snapshot ? merge(row, snapshot) : row;
    });
    if (conversations.length !== assistant.conversations.length || conversations.some((row, i) => row !== assistant.conversations[i])) {
      changedAssistant = { ...assistant, conversations };
    }
  }
  if (sessions !== state.sessions || changedAssistant || Object.keys(also).length) {
    set({ ...also, sessions, ...(changedAssistant ? { assistant: changedAssistant } : {}) });
  }
}
export function setOutbox(key: string, list: OutboxEntry[]) {
  if (conversationKeyDeleted(key)) list = [];
  const next = { ...state.outbox };
  if (list.length) next[key] = list;
  else delete next[key];
  set({ outbox: next });
}

/** Applies only the hub's successful deletion or its authoritative tombstone/event. */
export function markConversationDeleted(mid: string, sid: string) {
  rememberConversationDeleted(mid, sid);
  forgetSentHistory(`${mid}/${sid}`);
  const id = runtimeIdentity({ machine_id: mid, session_id: sid } as Session);
  rowHints.delete(id);
  const outbox = { ...state.outbox };
  delete outbox[`${mid}/${sid}`];
  const taskRows = { ...state.taskRows };
  delete taskRows[id];
  forgetAssistantConversation();
  send({ type: "unsubscribe", machine_id: mid, session_id: sid });
  forgetSessionStream(mid, sid);
  set({ outbox, taskRows, sessions: state.sessions, sessionSummaries: state.sessionSummaries, assistant: state.assistant });
}

// A deleted conversation leaves the list right away; the hub's next sessions push agrees (AGENTS/protocol/protocol.md DELETE /sessions).
export function dropSession(mid: string, sid: string) {
  applyPendingSessions();
  const list = state.sessions[mid];
  if (!list?.some((x) => x.session_id === sid)) return;
  set({ sessions: { ...state.sessions, [mid]: list.filter((x) => x.session_id !== sid) } });
}

/** Applies a local row update or the fields provided by a Node response. */
export function applySessionPatch(s: Session, opts: { undelivered?: boolean } = {}) {
  writeSessionRows([s], [], {}, (previous, patch) => sessionFromPatch(previous, patch, Boolean(opts.undelivered)));
  if (state.assistant?.machine_id === s.machine_id && availableConversation(s)) askAboutUnlisted([s]);
}

export { applySessionPatch as upsertSession };
// Keep only the IDs that overtook each outstanding inventory read. A full-list
// peer replaces the whole machine, while a delta can change just one history row.
type SessionPushes = Map<string, Set<string>>;
const reading = new Set<SessionPushes>();

function sessionsChanged(mid: string, rows: Session[], remove: string[] = []) {
  for (const pushes of reading) {
    let ids = pushes.get(mid);
    if (!ids) pushes.set(mid, ids = new Set());
    for (const row of rows) ids.add(row.session_id);
    for (const id of remove) ids.add(id);
  }
}
function deltaOn() {
  return state.features.includes(SESSIONS_DELTA_FEATURE);
}

export function replaceMachineSessions(mid: string, rows: Session[]) {
  refreshListDisplay();
  sessionsChanged(mid, rows);
  const list = sessionSnapshot(rows, state.sessions[mid] ?? [], deltaOn());
  set({ sessions: { ...state.sessions, [mid]: list }, ...syncAssistant(mid, list) });
}

export function pushSession(row: Session) {
  sessionsChanged(row.machine_id, [row]);
  const owners = row.aliases && aliasOwners([...(state.sessions[row.machine_id] ?? []), row]);
  const replaced = row.aliases?.filter((id) => owners?.get(id) === row);
  applyCompleteSessions([row], replaced?.map((id) => sessionTuple(row.machine_id, id)));
  if (state.assistant?.machine_id === row.machine_id) askAboutUnlisted([row]);
}

export function pushSessionDelta(mid: string, upsert: Session[], remove: string[]) {
  sessionsChanged(mid, upsert, remove);
  let delta = pendingSessions.get(mid);
  if (!delta) pendingSessions.set(mid, delta = new SessionDelta());
  if (state.assistant?.machine_id === mid) askAboutUnlisted(upsert);
  delta.add(upsert, remove);
  deferSessionDeltas(drainSessionDeltas);
  // A transient working row can settle an optimistic launch or read mark.
  if (Object.keys(state.launches).length || Object.keys(state.seen).length) applyPendingSessions();
}

export function readSessionInventory() {
  const pushes: SessionPushes = new Map();
  reading.add(pushes);
  return {
    answer: api<unknown>("/sessions").then(decodeSessionInventory),
    finish: () => reading.delete(pushes),
    merge: (inventory: SessionInventory) => mergeSessionRefresh(inventory, pushes),
  };
}

function mergeSessionRefresh({ sessions, complete, unlisted_machines }: SessionInventory, pushes: SessionPushes) {
  const by: Record<string, Session[]> = {};
  for (const row of sessions) (by[row.machine_id] ??= []).push(row);
  const delta = deltaOn();
  for (const [mid, old] of Object.entries(state.sessions)) {
    const changed = pushes.get(mid);
    // The query-free endpoint omits coverage for a complete or legacy answer.
    const covered = complete !== false || Boolean(unlisted_machines?.length && !unlisted_machines.includes(mid));
    if (!delta && changed) by[mid] = old;
    else if (delta || !covered) by[mid] = sessionRefreshed(by[mid] ?? [], old, delta, covered, changed);
  }
  return by;
}

export function setSessionListMode(summary: boolean, roots: boolean) {
  if (runtimeSessions.isSummary() !== summary) listedFull.clear();
  runtimeSessions.setSummary(summary);
  runtimeSessions.setRoots(roots);
  resetTaskLookups();
}

function resetTaskLookups() {
  taskRowEpoch++;
  taskRowsAsked.clear();
}

let listHint: object | undefined;

export function invalidateSessionLists() {
  if (listHint) return;
  const hint = listHint = {};
  const owner = credentialOwner();
  // Start reads in this task even when the browser has suspended frame notifications.
  queueMicrotask(() => {
    if (hint !== listHint) return;
    listHint = undefined;
    if (owner !== credentialOwner()) return;
    runtimeSessions.invalidate();
  });
}

export function resetSessionRows() {
  pendingSessions.clear();
  listHint = undefined;
  reading.clear();
  rowHints.clear();
  resetTaskLookups();
  listedFull.clear();
}
