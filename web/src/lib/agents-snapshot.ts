// The sidebar's Agents as they last stood in this browser, drawn from the first frame while the hub is asked how they stand now. A
// display snapshot, never an authority, and no word of what an Agent said. The feed cache's scope parts it by hub and credential.
import { storedValue, storeValue } from "./compatibility";
import { feedCacheScope, scopedKey } from "./feed-cache";
import { sessionTitle } from "./format";
import { NO_PINS, type AgentPins } from "./pins";
import { decodeSessionRows } from "./session-row-decoder";
import type { Machine, Session } from "./types";

const key = () => scopedKey(feedCacheScope(), "agents-view");
/** What a row and its place are drawn from. */
const kept = (s: Session): Session => ({
  machine_id: s.machine_id, session_id: s.session_id, manager: s.manager, title: sessionTitle(s), status: s.status, state: s.state, owner_needs_you: s.owner_needs_you, todo_role: s.todo_role, pane_id: s.pane_id,
  agent: s.agent, agent_label: s.agent_label, source_kind: s.source_kind, agent_surface: s.agent_surface, cwd: s.workspace_cwd || s.cwd, repo_root: s.repo_root, started_at: s.started_at, updated_at: s.updated_at, turn_error: s.turn_error && "1", turn_error_kind: s.turn_error_kind, turn_error_resets_at: s.turn_error_resets_at,
});

/** A computer, as much of it as the list says: its name, what it is, and whether it can be reached or since when not. */
export type KeptComputer = Pick<Machine, "id" | "name" | "online" | "os" | "last_seen"> & { model?: string };
interface Kept { rows: Session[]; computers: KeptComputer[]; pins: AgentPins }

/** What the page before this one had: its rows, its computers in their order, and its pins. */
export function keptAgents(): Kept {
  try {
    const at = key(), kept = at && JSON.parse(storedValue(at) ?? "null") as Partial<Kept> | null;
    return { rows: kept && decodeSessionRows(kept.rows) || [], computers: kept && kept.computers || [], pins: kept && kept.pins || NO_PINS };
  } catch {
    return { rows: [], computers: [], pins: NO_PINS }; // no storage, or nothing that can be read
  }
}

let latest: { at: string | null; list: Kept } | undefined;
/** Has them kept once this page goes out of sight: a phone may end it there without another word. */
export function keepAgents(list: Kept): void {
  latest = { at: key(), list };
}
function write(): void {
  const { at, list } = latest ?? {};
  latest = undefined;
  if (!at || !list || at !== key()) return;
  try {
    storeValue(at, JSON.stringify({ rows: list.rows.map(kept), computers: list.computers.map(({ id, name, online, os, model, last_seen }) => ({ id, name, online, os, model, last_seen })), pins: list.pins }));
  } catch { /* a full store: the next page waits for the hub */ }
}
if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => { if (document.visibilityState === "hidden") write(); });
  addEventListener("pagehide", write);
}
