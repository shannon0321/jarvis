import { compatibleSession } from "./compatibility";
import type { AgentState, Session, SessionInventory } from "./types";
import { boolean, id, list, number, oneOf, optionalFields, record, sequence, string } from "./wire-guards";

const isState = oneOf<AgentState>("needs_you", "working", "unread", "idle", "offline", "unknown");
const isFoldedAs = oneOf("worker", "side");
const strings = list(string);
const records = list(record);

type LegacyFields = "machine_id" | "title" | "cwd" | "status";
type SessionRow = Omit<Session, LegacyFields | "state" | "folded_as"> & Partial<Pick<Session, LegacyFields>> & {
  state?: string;
  folded_as?: string;
};

// These fields drive ownership, complete-row replacement and the collections read by the session views.
const rowFields = {
  machine_id: string, title: string, cwd: string, status: string, state: string, folded_as: string, manager: string,
  on_demand: boolean, child_only: boolean,
  assistant: boolean, deleted: boolean, archived: boolean, hidden_by_directory: boolean,
  started_by_persona: boolean, folded_under: string, folded_side: string, parent_agent_id: string,
  workspace_cwd: string, launcher: string, agent: string,
  updated_at: string, seen_at: string, last_read_seq: sequence, last_read_history: string, completed_at: string, rev: sequence, pending_interactions: number,
  queued: strings, tags: strings, aliases: strings, efforts: strings, channels: strings,
  todo: (v: unknown) => record(v) && id(v.id) && string(v.title),
  completed_todo: (v: unknown) => record(v) && id(v.id) && string(v.title),
  children: (v: unknown) => record(v) && number(v.total),
  engine_history: list((v): v is NonNullable<Session["engine_history"]>[number] =>
    record(v) && id(v.session_id) && string(v.agent) && string(v.until)),
  subagents: records, undelivered: records, workflows: records, ports: records,
  background: records, background_ended: records, service_tiers: records,
  work: record, goal: record, plan: record, facets: record,
  capabilities: (v: unknown) => record(v) && optionalFields(v, {
    read: boolean, send: boolean, interrupt: boolean, approve: boolean, terminal: boolean, attach: boolean,
    close: boolean, resume_by: strings, modes: boolean, permission_modes: strings, harness: record,
  }),
};

function isSessionRow(value: unknown): value is SessionRow {
  return record(value) && id(value.session_id) && optionalFields(value, rowFields);
}

function completeRow(value: SessionRow, machineID: string): value is Session {
  return value.machine_id === machineID && value.title !== undefined && value.cwd !== undefined && value.status !== undefined
    && (value.state === undefined || isState(value.state)) && (value.folded_as === undefined || isFoldedAs(value.folded_as));
}

export function decodeSessionRow(value: unknown, machine?: string): Session | undefined {
  if (!isSessionRow(value)) return;
  const machineID = machine ?? value.machine_id;
  if (!id(machineID)) return;
  if (completeRow(value, machineID)) return compatibleSession(value);
  return compatibleSession({
    ...value,
    machine_id: machineID,
    title: value.title ?? "",
    cwd: value.cwd ?? "",
    status: value.status ?? "",
    state: isState(value.state) ? value.state : undefined,
    folded_as: isFoldedAs(value.folded_as) ? value.folded_as : undefined,
  });
}

export function decodeSessionRows(value: unknown, machine?: string): Session[] | undefined {
  if (!Array.isArray(value)) return;
  const rows: Session[] = [];
  for (const input of value) {
    const row = decodeSessionRow(input, machine);
    if (!row) return;
    rows.push(row);
  }
  return rows;
}

/** Only a successfully decoded collection can establish absence. */
export function decodeSessionInventory(value: unknown): SessionInventory | undefined {
  if (!record(value) || !optionalFields(value, { complete: boolean, unlisted_machines: strings })) return;
  const sessions = decodeSessionRows(value.sessions);
  if (sessions) return { ...value, sessions };
}
