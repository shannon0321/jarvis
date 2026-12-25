import type { ResumedDecision, SessionHandoff, SessionRolloverWire } from "./continuity-wire";

export const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);
export const identifier = (value: unknown): value is string => typeof value === "string" && !!value.trim();
export const position = (value: unknown): value is number => Number.isSafeInteger(value) && typeof value === "number" && value >= 0;

export function isHandoff(value: unknown): value is SessionHandoff {
  return isRecord(value) && identifier(value.checkpoint) && identifier(value.at) && typeof value.reason === "string" &&
    identifier(value.from_segment) && identifier(value.to_segment) && position(value.watermark) &&
    (value.context_percent === undefined || position(value.context_percent)) &&
    Array.isArray(value.sections) && value.sections.every((s: unknown) => isRecord(s) && identifier(s.key) && typeof s.text === "string");
}

export function isRollover(value: Record<string, unknown>): value is Record<string, unknown> & SessionRolloverWire {
  return value.type === "session_rollover" && identifier(value.machine_id) && identifier(value.from_session_id) &&
    identifier(value.to_session_id) && identifier(value.rollover_id) && identifier(value.at) &&
    (value.segment_pending === undefined || typeof value.segment_pending === "boolean") &&
    (value.auto === undefined || typeof value.auto === "boolean") &&
    (value.handoff === undefined || isHandoff(value.handoff) && value.handoff.checkpoint === value.rollover_id);
}

export function isDecision(value: unknown): value is ResumedDecision {
  return isRecord(value) && identifier(value.id) &&
    ["question", "action_id", "answer", "note", "todo_id", "external_ref", "status", "resolved_at", "closed_at"]
      .every((field) => value[field] === undefined || typeof value[field] === "string") &&
    (value.evidence === undefined || Array.isArray(value.evidence) && value.evidence.every((v: unknown) => typeof v === "string"));
}
