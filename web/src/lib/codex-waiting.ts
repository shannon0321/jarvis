import { stateOf } from "./format";
import { aliasOwners } from "./sessions-delta";
import type { Session } from "./types";

export function waitsForFirstMessage(s: Pick<Session, "awaiting_first_message"> | undefined): boolean {
  return s?.awaiting_first_message === true;
}

export type WaitingAddress = Pick<Session, "machine_id" | "session_id" | "agent" | "pane_id">;

/** Only the old placeholder format lacked a successor alias. Correlate it once, across
 * the inventory change that replaced it. A later occupant of the pane is unrelated. */
function legacyThread(rows: Session[], waiting: WaitingAddress): Session | undefined {
  if (!waiting.pane_id || !waiting.session_id.startsWith("c0de0000-") || waiting.session_id.length !== 36) return;
  const occupants = rows.filter((s) => s.pane_id === waiting.pane_id);
  const [row] = occupants;
  if (occupants.length === 1 && row.agent === waiting.agent && !row.aliases?.length) return row;
}

/** Resolve a waiting address within its own computer's inventory. An ambiguous
 * declaration cannot be disambiguated by a pane, activity or list order. */
export function waitingSuccessor(rows: readonly Session[], waiting: WaitingAddress): Session | undefined {
  const local = rows.filter((s) => s.machine_id === waiting.machine_id);
  const id = waiting.session_id;
  if (local.some((s) => s.session_id === id)) return;
  const owner = aliasOwners(local).get(id);
  const row = owner === undefined ? legacyThread(local, waiting) : owner;
  if (row && !row.deleted && !waitsForFirstMessage(row) && row.status !== "offline" && row.status !== "interrupted" && stateOf(row) !== "offline") return row;
}
