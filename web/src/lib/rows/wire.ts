// The {"type":"rows"} frames, the hello's `rows` and GET /rows, checked at the boundary (AGENTS/protocol/protocol.md
// "Changed rows"). Row bodies stay opaque here: each kind's table decodes its own.
import { list, record, sequence, string } from "../wire-guards";

export const ROWS_FEATURE = "rows_v1";
export const TODOS_RECENT_FEATURE = "todos_recent_v1";
export const SESSION_WATCHING_FEATURE = "session_watching_v1";

export type RowKind = "session" | "todo" | "decision" | "pairing" | "room" | "reaction";

export interface WireRow { id: string; row: Record<string, unknown> }
export interface WireRowSet { kind: string; scope: string; digest: string; replay?: boolean; rows?: WireRow[] }
export interface HelloRows { sets: WireRowSet[]; legacy: string[] }
export interface RowsPage { event_stream: string; event_seq: number; sets: WireRowSet[] }

export type RowsFrame =
  | { is: "change"; kind: string; scope: string; base: string; digest: string; rows: WireRow[]; gone: string[] }
  | { is: "replay"; kind: string; scope: string; digest: string; rows: WireRow[]; gone: string[] }
  | { is: "ready"; kind: string; scope: string; digest: string }
  | { is: "off"; kind: string; scope: string }
  | { is: "legacy"; kinds: string[] };

const strings = list(string);
const wireRow = (value: unknown): value is WireRow => record(value) && string(value.id) && value.id !== "" && record(value.row);
const wireRows = list(wireRow);
const wireSet = (value: unknown): value is WireRowSet =>
  record(value) && string(value.kind) && string(value.scope) && string(value.digest) && (value.rows === undefined || wireRows(value.rows));
const wireSets = list(wireSet);

/** The hello's `rows`, undefined from a hub that did not grant the feature. */
export function decodeHelloRows(value: unknown): HelloRows | undefined {
  if (!record(value) || !wireSets(value.sets) || !strings(value.legacy)) return;
  return { sets: value.sets, legacy: value.legacy };
}

/** One frame, undefined for one this page cannot read (a mark a rolled-back hub replays, a later shape). */
export function decodeRowsFrame(msg: Record<string, unknown>): RowsFrame | undefined {
  if (strings(msg.legacy)) return { is: "legacy", kinds: msg.legacy };
  const { kind, scope, digest, base } = msg;
  if (!string(kind) || !kind || !string(scope) || !scope) return;
  if (msg.off === true) return { is: "off", kind, scope };
  if (!string(digest)) return;
  if (msg.ready === true) return { is: "ready", kind, scope, digest };
  const rows = msg.rows ?? [], gone = msg.gone ?? [];
  if (!wireRows(rows) || !strings(gone)) return;
  if (msg.replay === true) return { is: "replay", kind, scope, digest, rows, gone };
  return string(base) ? { is: "change", kind, scope, base, digest, rows, gone } : undefined;
}

export function decodeRowsPage(value: unknown): RowsPage | undefined {
  if (!record(value) || !string(value.event_stream) || !sequence(value.event_seq) || !wireSets(value.sets)) return;
  return { event_stream: value.event_stream, event_seq: value.event_seq, sets: value.sets };
}
