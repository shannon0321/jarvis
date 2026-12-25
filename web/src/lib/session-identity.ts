// What a session row is called and how the lists order it: the hub's spelling and rules (server/internal/sessionlist).
import { t } from "../i18n";
import type { Session } from "./types";

/** UTF-8 lexical order follows Unicode code points, not locale or JavaScript's surrogate-unit order. */
export function compareListIds(a: string, b: string): number {
  let left = 0, right = 0;
  while (left < a.length && right < b.length) {
    const ac = a.codePointAt(left)!, bc = b.codePointAt(right)!;
    if (ac !== bc) return ac - bc;
    left += ac > 0xffff ? 2 : 1;
    right += bc > 0xffff ? 2 : 1;
  }
  return a.length - b.length;
}

// Match Go's JSON tuple spelling, including HTML and line-separator escaping.
const GO_JSON_ESCAPE = new RegExp("[<>&" + String.fromCharCode(8232, 8233) + "]", "g");
/** A session's identity from its computer's id and its own. */
export const sessionTuple = (mid: string, sid: string) => tupleKey([mid, sid]);
const tupleKey = (tuple: string[]) => JSON.stringify(tuple).replace(GO_JSON_ESCAPE, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`);
const identities = new WeakMap<Session, string>();
export const runtimeIdentity = (s: Session) => {
  // Row identities are immutable. Serialize once while the bounded cache retains the row, not on every sort.
  let key = identities.get(s);
  if (key === undefined) { key = tupleKey([s.machine_id, s.session_id]); identities.set(s, key); }
  return key;
};

export function runtimeRemoval(id: string): string {
  try {
    const tuple: unknown = JSON.parse(id);
    if (Array.isArray(tuple) && tuple.length === 2 && tuple.every((part) => typeof part === "string")) return tupleKey(tuple);
  } catch { /* A malformed removal must not silently leave a stale row. */ }
  throw new Error(t("paged-agents.invalid_page"));
}
/** A hub's timestamp to compare by. JavaScript's drop what is finer than a millisecond; Go's order does not. */
export interface RowTime { ms: number; fraction: string }
export const rowTime = (at: string | undefined): RowTime =>
  ({ ms: Date.parse(at ?? "") || 0, fraction: (/\.(\d+)/.exec(at ?? "")?.[1] ?? "").padEnd(9, "0") });
/** Newest first. */
export const newerFirst = (a: RowTime, b: RowTime): number =>
  b.ms - a.ms || (a.fraction === b.fraction ? 0 : a.fraction < b.fraction ? 1 : -1);
export const runtimeOrder = (a: Session, b: Session) =>
  newerFirst(rowTime(a.updated_at), rowTime(b.updated_at)) || compareListIds(runtimeIdentity(a), runtimeIdentity(b));
