// Derived lists the sidebar, the home page and the palette share.
import { useEffect, useMemo, useSyncExternalStore } from "react";
import { credentialOwner, errorText } from "./api";
import { documentPage } from "./visible-poll";
import { CompleteSessions } from "./complete-sessions";
import { foldRows } from "./folded-rows";
import { heldLaunchRows, observeLaunchRows } from "./launch-handoff";
import { cardSessionRow, getState, onHubEvent, subscribe, useStore } from "./store";
import { isAgentListRow } from "./session-list-state";
import { onPushedSessions, pushedSessions, sessionChanges, sessionsVersion } from "./rows/sessions";
import { rowsCold, rowsLoaded, rowsOn } from "./rows/store";
import { SESSIONS_LIST_FEATURE } from "./session-list";
import { runtimeSessions } from "./runtime-list";
import { heldRows } from "./seen-outbox";
import type { Interaction, Session } from "./types";

/** #8578: a directory-hidden session's pending cards leave the card lists and counts (Needs you, the sidebar, the Inbox,
 *  the assistants' badges) as its row leaves the lists; they stay answerable on that session's own page. The row comes
 *  from the lists or from the card's exact lookup (store.ts cardSessionRow), which returns hidden rows too. */
export function directoryVisibleCards(cards: Interaction[]): Interaction[] {
  const visible = cards.filter((ix) => !ix.supervisor_pending && !cardSessionRow(ix.machine_id, ix.session_id)?.hidden_by_directory);
  return visible.length === cards.length ? cards : visible;
}

// Filter before folding: a hidden parent must not swallow a visible child, or a hidden child raise its parent’s state.
const directoryVisible = (rows: Session[]) => rows.some((s) => s.hidden_by_directory) ? rows.filter((s) => !s.hidden_by_directory) : rows;

/** The agents the lists show and count: without the child sessions folded under one of them, each parent in its folded
 *  state (lib/folded-rows.ts, #5120). A child's own row is in the store (`sessions`, `sessionSummaries`) for its card. */
export function useAgentSessions(): Session[] {
  const by = useStore((s) => s.sessions);
  const summaries = useStore((s) => s.sessionSummaries);
  const bounded = useStore((s) => s.features.includes(SESSIONS_LIST_FEATURE));
  const launches = useStore((s) => s.launches);
  // folded before the assistant's conversations go: a child folded under one of them is no Agent of its own either
  return useMemo(() => heldLaunchRows(foldRows(directoryVisible(bounded ? summaries : Object.values(by).flat())).filter(isAgentListRow), launches, Date.now()), [by, summaries, bounded, launches]);
}

/** The complete list as its readers get it: `error` says why it has not loaded (its read failed; it is read again in a
 *  few seconds, or now with retryFullAgentSessions), "" while it loads or once it has. */
export interface FullAgentSessions { sessions: Session[]; loaded: boolean; error: string }
const EMPTY_FULL_LIST = { sessions: [] as Session[], loaded: false, error: "", base: {} as Record<string, Session[]> };
const FULL_LIST_RETRY_MS = 5_000;
// Working agents emit list hints for every display update. Space reads from their completion so hints that keep
// arriving share one read. The complete list is read once; later reads ask only for what changed (complete-sessions.ts).
const FULL_LIST_REFRESH_MS = 3_000;

// A short handoff window covers Sidebar → Terminal history and StrictMode remounts, not a permanent
// full-list cache. Only the active credential partition can own this one shared transport.
const FULL_LIST_GRACE_MS = 1_000;
let fullSnapshot = { ...EMPTY_FULL_LIST, epoch: 0 };
const fullListeners = new Set<() => void>();
const subscribeFull = (listener: () => void) => {
  fullListeners.add(listener);
  return () => { fullListeners.delete(listener); };
};
const fullChanged = () => fullListeners.forEach((listener) => listener());
const getFullSnapshot = () => fullSnapshot;

// While the hub pushes the rows (lib/rows) the complete list is the page's own copy of them: one derivation for every
// reader, no request. Summaries leave out a session's subagents and jobs; only a reader of those asks for complete rows.
let pushedFull: typeof EMPTY_FULL_LIST & { epoch: number; at: number } = { ...EMPTY_FULL_LIST, epoch: 0, at: -1 };
const NOTHING_PUSHED = { ...EMPTY_FULL_LIST, epoch: 0 };
/** Undefined: the complete list is read by request. */
function getPushedFull(): typeof NOTHING_PUSHED | undefined {
  if (!rowsLoaded("session")) return rowsOn("session") && !rowsCold("session") ? NOTHING_PUSHED : undefined;
  if (pushedFull.at !== sessionsVersion() || !pushedFull.loaded) {
    pushedFull = { sessions: foldRows(directoryVisible([...pushedSessions()])).filter(isAgentListRow), loaded: true, error: "", base: getState().sessions, epoch: 0, at: sessionsVersion() };
  }
  return pushedFull;
}
onPushedSessions(() => { if (rowsLoaded("session")) observeLaunchRows(pushedSessions()); });
let fullCache: ReturnType<typeof createFullCache> | undefined;

function createFullCache(owner: string) {
  let stopped = false, consumers = 0, pending = false, dirty = false, urgent = false;
  let nextReadAt = 0;
  let controller: AbortController | undefined;
  const complete = new CompleteSessions();
  let retry: ReturnType<typeof setTimeout> | undefined;
  let trailing: ReturnType<typeof setTimeout> | undefined;
  let expiry: ReturnType<typeof setTimeout> | undefined;
  const valid = () => !stopped && credentialOwner() === owner && getState().features.includes(SESSIONS_LIST_FEATURE);
  const read = async (immediate = false) => {
    if (!valid()) return;
    if (!consumers || pending || !documentPage.visible()) { dirty = true; urgent ||= immediate; return; }
    const delay = nextReadAt - Date.now();
    if (!immediate && delay > 0) {
      // Hints share one fixed trailing deadline, even across consumer handoffs.
      trailing ??= setTimeout(() => { trailing = undefined; void read(); }, delay);
      return;
    }
    clearTimeout(trailing);
    trailing = undefined;
    clearTimeout(retry);
    retry = undefined;
    dirty = urgent = false;
    pending = true;
    controller = new AbortController();
    const base = getState().sessions;
    try {
      const result = await complete.read(controller.signal);
      if (valid()) observeLaunchRows(result.sessions);
      // An unchanged delta leaves the published snapshot (and its older base, which only widens the overlay) as it is.
      if (valid() && (result.changed || !fullSnapshot.loaded)) {
        fullSnapshot = { sessions: foldRows(directoryVisible(result.sessions)).filter(isAgentListRow), loaded: true, error: "", base, epoch: fullSnapshot.epoch };
        fullChanged();
      }
    } catch (e) {
      // An initial failure or quiet disconnected hub still needs a retry. During grace, retain
      // the retry intent but do not download data without a consumer.
      if (valid()) {
        // with nothing loaded yet the list says why (audit item 4: it stayed blank); a loaded list keeps its rows
        const error = errorText(e);
        if (!fullSnapshot.loaded && fullSnapshot.error !== error) {
          fullSnapshot = { ...fullSnapshot, error };
          fullChanged();
        }
        dirty = true;
        if (consumers) retry = setTimeout(() => { retry = undefined; void read(true); }, FULL_LIST_RETRY_MS);
      }
    } finally {
      pending = false;
      nextReadAt = Date.now() + FULL_LIST_REFRESH_MS;
      if (valid() && consumers && dirty && retry === undefined) void read(urgent);
    }
  };
  // Rows of agents that work change all the time: complete rows are asked for again when one changed, no faster than hints.
  let pushedAt = sessionsVersion();
  const off = ["sessions_list", "session", "sessions", "sessions_delta", "hello"].map((event) => onHubEvent(event, (msg) => {
    // A hint for the revision this copy already holds (the one on connect, a burst's repeat) needs no read.
    if (event === "sessions_list" && complete.holds(msg?.revision)) return;
    void read(event === "hello");
  }));
  off.push(onPushedSessions(() => {
    const changes = sessionChanges(pushedAt);
    pushedAt = sessionsVersion();
    if (rowsLoaded("session") && (!changes || changes.size)) void read();
  }));
  off.push(documentPage.subscribe(() => {
    if (dirty && documentPage.visible()) void read(true);
  }));
  const dispose = () => {
    if (stopped) return;
    stopped = true;
    controller?.abort();
    clearTimeout(retry);
    clearTimeout(trailing);
    clearTimeout(expiry);
    off.forEach((unsubscribe) => unsubscribe());
    fullCache = undefined;
    fullSnapshot = { ...EMPTY_FULL_LIST, epoch: fullSnapshot.epoch + 1 };
    fullChanged();
  };
  // Keep this fence subscribed through grace: a reset followed by the same login must not
  // revive an old snapshot, even when React batches both store publications into one commit.
  off.push(subscribe(() => { if (!valid()) dispose(); }));
  return {
    owner,
    retain() {
      consumers++;
      clearTimeout(expiry);
      expiry = undefined;
      if (!pending && (dirty || !fullSnapshot.loaded) && retry === undefined) void read(urgent || !fullSnapshot.loaded);
      return () => {
        if (stopped || --consumers) return;
        clearTimeout(retry);
        retry = undefined;
        if (trailing !== undefined) dirty = true;
        clearTimeout(trailing);
        trailing = undefined;
        expiry = setTimeout(dispose, FULL_LIST_GRACE_MS);
      };
    },
    dispose,
    /** Retry: read now, the list loading again (its error gone) until the answer. */
    again() {
      if (stopped) return;
      clearTimeout(retry);
      retry = undefined;
      if (fullSnapshot.error) {
        fullSnapshot = { ...fullSnapshot, error: "" };
        fullChanged();
      }
      void read(true);
    },
  };
}

/** The complete list's Retry: read it again now (lib/sessions.ts reads a failed one again by itself every few seconds). */
export function retryFullAgentSessions() {
  fullCache?.again();
}

/** Pins, grouping and the per-assistant lists need complete rows, including agents outside the bounded first page.
 * Consumers share a scoped snapshot and request, released shortly after the last one leaves. Folded like
 * useAgentSessions: no child session folded under a listed one, each parent in its folded state. `detail`: the reader
 * shows what only complete rows have (subagents, jobs), so they are read by request from any hub. */
export function useFullAgentSessions(on = true, detail = false): FullAgentSessions {
  const full = useCompleteAgentSessions(on, detail);
  return useMemo(() => {
    const sessions = foldRows(directoryVisible(full.sessions));
    return sessions === full.sessions ? full : { sessions, loaded: full.loaded, error: full.error };
  }, [full]);
}

/** The Agents of one computer among those the page has now: all of them once the list is there, else the ones it holds the details of. */
export function agentsOn(mid: string): Session[] {
  const full = getPushedFull() ?? fullSnapshot;
  return full.loaded ? full.sessions.filter((s) => s.machine_id === mid) : getState().sessions[mid] ?? [];
}

function useCompleteAgentSessions(on: boolean, detail: boolean): FullAgentSessions {
  const full = useHubCompleteAgentSessions(on, detail);
  // the agents seen on this page that the complete list's last read still has Unread: seen in every reader of it (the
  // row, the quick filters' counts, the groups' unread counts) at once, not when it is read again (lib/seen-outbox.ts)
  const marks = useStore((s) => s.seen);
  return useMemo(() => {
    const sessions = heldRows(full.sessions, marks, Date.now());
    return sessions === full.sessions ? full : { ...full, sessions };
  }, [full, marks]);
}

/** Where a row is: what the lists group it by (its space and tab, its folder and repository). */
const PLACE_KEYS = ["space_kind", "space_id", "space_name", "space_index", "parent_space_id", "slot_id", "slot_name", "slot_index",
  "workspace_id", "tab_id", "workspace_cwd", "repo_root", "worktree", "branch"] as const;

/** A row the store changed since the complete list's read, placed where that list has it when it names no space itself:
 *  a start's answer (lib/new-agent-delivery.ts) can come before its node knew the space, and drew a new folder's Agent
 *  under no project until its chat was opened and read the row again. */
function placedAs(row: Session, listed: Session): Session {
  if (row.space_id || !listed.space_id) return row;
  const place: Partial<Session> = {};
  for (const key of PLACE_KEYS) if (listed[key] !== undefined) Object.assign(place, { [key]: listed[key] });
  return { ...row, ...place };
}

function useHubCompleteAgentSessions(on: boolean, detail: boolean): FullAgentSessions {
  const by = useStore((s) => s.sessions);
  const launches = useStore((s) => s.launches);
  const bounded = useStore((s) => s.features.includes(SESSIONS_LIST_FEATURE));
  const loaded = useStore((s) => s.loaded);
  const snapshot = useSyncExternalStore(subscribeFull, getFullSnapshot, getFullSnapshot);
  const pushed = useSyncExternalStore(onPushedSessions, getPushedFull, getPushedFull);
  const owner = on ? credentialOwner() : "";
  const local = detail ? undefined : pushed;
  const full = local ?? (fullCache?.owner === owner ? snapshot : EMPTY_FULL_LIST);
  const asks = on && bounded && !local;
  useEffect(() => {
    // Hello confirms paging support. Fetch the complete list while the rest of the first refresh is in flight.
    if (!asks) return;
    if (fullCache && fullCache.owner !== owner) fullCache.dispose();
    fullCache ??= createFullCache(owner);
    return fullCache.retain();
  }, [asks, owner, snapshot.epoch]);
  return useMemo(() => {
    // `on` false: the caller has no use for the list now and asks the hub for nothing
    if (!on) return EMPTY_FULL_LIST;
    if (!bounded) return { sessions: heldLaunchRows(foldRows(directoryVisible(Object.values(by).flat())).filter(isAgentListRow), launches, Date.now()), loaded, error: "" };
    // Wait for the first refresh's pins and grouping inputs before showing the complete snapshot.
    if (!loaded) return EMPTY_FULL_LIST;
    if (by === full.base) {
      const held = heldLaunchRows(full.sessions, launches, Date.now());
      return held === full.sessions ? full : { sessions: held, loaded: full.loaded, error: full.error };
    }
    // Reflect actions on retained details (rename, mark seen) without copying the complete list into the store.
    // Unchanged cached details may predate this HTTP snapshot, so only apply rows changed since its request.
    const key = (s: Session) => JSON.stringify([s.machine_id, s.session_id]);
    const before = new Map(Object.values(full.base).flat().map((s) => [key(s), s]));
    const current = new Map(Object.values(by).flat().map((s) => [key(s), s]));
    const sessions = heldLaunchRows(full.sessions.filter((s) => !before.has(key(s)) || current.has(key(s))).map((s) => {
      const next = current.get(key(s));
      return next && next !== before.get(key(s)) ? placedAs(next, s) : s;
    }).filter(isAgentListRow), launches, Date.now());
    return { sessions, loaded: full.loaded, error: full.error };
  }, [on, bounded, loaded, full, by, launches]);
}

/** Retry after the agents' read failed: reads at once, loading until the answer, the Agents list's first page and the
 *  complete list (useFullAgentSessions `error`, which is otherwise read again every few seconds), whichever has not
 *  loaded. */
export function retryAgentList() {
  if (!runtimeSessions.getSnapshot().loaded) void runtimeSessions.load().catch(() => {});
  if (!rowsLoaded("session") && !fullSnapshot.loaded) retryFullAgentSessions();
}
