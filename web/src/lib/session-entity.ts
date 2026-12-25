import { SESSION_SUMMARY_STATE_KEYS } from "./session-state-wire";
import { stableValue } from "./stable-lines";
import type { Session, SessionSummaryStateWire } from "./types";

export function isSessionSummary(row: Session): row is Session & Pick<SessionSummaryStateWire, "waiting"> {
  return typeof row.waiting === "boolean";
}

/** A complete row owns every field, including absent optional fields. */
export function sessionFromSnapshot(previous: Session | undefined, row: Session): Session {
  return stableValue(previous, row);
}

/** Refresh list fields on a retained detail row. Omitted projection fields mean empty. */
export function sessionFromSummary(previous: Session, summary: Session): Session {
  const next = { ...previous, ...summary };
  for (const field of SESSION_SUMMARY_STATE_KEYS) if (!Object.hasOwn(summary, field)) delete next[field];
  if (summary.loop && previous.loop?.prompt !== undefined && summary.loop.prompt === undefined) {
    next.loop = { ...summary.loop, prompt: previous.loop.prompt };
  }
  if (previous.facets && summary.facets) {
    next.facets = { ...previous.facets, ...summary.facets }; // the list's part of them: how far the turn is
  } else if (previous.facets && !summary.starting && summary.status !== "working" && summary.status !== "blocked") {
    const { start_phase, turn_phase, turn_thinking_preview, ...detail } = previous.facets;
    if (Object.keys(detail).length) next.facets = detail;
    else delete next.facets;
  }
  return stableValue(previous, next);
}

/** A local write changes supplied fields, including explicit undefined values. */
export function sessionFromPatch(previous: Session | undefined, patch: Session, writesUndelivered: boolean): Session {
  if (!previous) return patch;
  // Older Agent callers pass a row copied before the current held messages or a
  // Node response that lacks them. Only the held-message actions own this field.
  const next = { ...previous, ...patch };
  if (!writesUndelivered && !previous.assistant && !patch.assistant) {
    if ("undelivered" in previous) next.undelivered = previous.undelivered;
    else delete next.undelivered;
  }
  return stableValue(previous, next);
}
