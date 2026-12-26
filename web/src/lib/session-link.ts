// A `/s/<mid>/<sid>` link whose sid may be only the front of a session id: the assistant, notifications and
// agents_list show 8-character ids, and links get written with them (#2464). The node finds transcripts by the whole
// id only, so the page settles the prefix against this machine's session list first.

import { t } from "../i18n";
import { errorText } from "./api";
import { tabOfSessionLink } from "./session-tree";
import type { Route, SessionView } from "./router";
import type { Machine, Session } from "./types";

/** The shortest prefix that is looked up; anything shorter is taken as a whole id. */
const MIN_PREFIX = 8;

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export type SessionLink =
  /** The id is a whole one: listed, or not on the list but shaped like one (the node may still have it). */
  | { kind: "exact" }
  /** One session on the machine starts with it: open that one under its whole id. */
  | { kind: "prefix"; session: Session }
  /** Several do: the person picks, newest first. */
  | { kind: "ambiguous"; candidates: Session[] }
  /** The list is not in yet and the id is not whole: wait for it rather than ask the node for a prefix. */
  | { kind: "pending" }
  /** Not on the list at all: asked of the node as it is, which says it's not found when it isn't there. */
  | { kind: "unlisted" };

/** Resolves a machine reference by exact id, else case-insensitive id, display name, or hostname. */
export function matchMachineRef(machines: readonly Machine[], query: string): Machine | undefined {
  const needle = query.trim();
  if (!needle) return undefined;
  const exact = machines.find((m) => m.id === needle);
  if (exact) return exact;
  const lower = needle.toLowerCase();
  return machines.find((m) => m.id.toLowerCase() === lower || m.name.toLowerCase() === lower || (m.hostname ? m.hostname.toLowerCase() === lower : false));
}

function sessionMatchesID(s: Session, needle: string, lower: string): "exact" | "prefix" | null {
  if (s.session_id === needle || s.session_id.toLowerCase() === lower) return "exact";
  if (s.aliases?.some((a) => a === needle || a.toLowerCase() === lower)) return "exact";
  if (needle.length >= MIN_PREFIX) {
    if (s.session_id.startsWith(needle) || s.session_id.toLowerCase().startsWith(lower)) return "prefix";
    if (s.aliases?.some((a) => a.startsWith(needle) || a.toLowerCase().startsWith(lower))) return "prefix";
  }
  return null;
}

// Every id and alias of a list, lowercased and sorted, so a lookup costs a binary search: chips of one reply ask the same list.
const idIndex = new WeakMap<readonly Session[], { key: string; at: number }[]>();
function indexOf(all: readonly Session[]) {
  let index = idIndex.get(all);
  if (!index) {
    index = all.flatMap((s, at) => [s.session_id, ...(s.aliases ?? [])].map((id) => ({ key: id.toLowerCase(), at })));
    index.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
    idIndex.set(all, index);
  }
  return index;
}
/** The rows whose id or alias starts with `lower`, in the list's own order. */
function candidatesFor(all: readonly Session[], lower: string): Session[] {
  const index = indexOf(all);
  let lo = 0, hi = index.length;
  while (lo < hi) { const mid = (lo + hi) >> 1; if (index[mid].key < lower) lo = mid + 1; else hi = mid; }
  const found = new Set<number>();
  for (let i = lo; i < index.length && index[i].key.startsWith(lower); i++) found.add(index[i].at);
  return [...found].sort((a, b) => a - b).map((at) => all[at]);
}

/** Matches an agent session id or 8+ prefix across all rows (or one machine when `mid` is set), newest first. */
export function matchSessionPrefix(all: readonly Session[], sid: string, mid?: string): { kind: "exact" | "prefix" | "ambiguous" | "unlisted"; session?: Session; candidates: Session[] } {
  const needle = sid.trim();
  if (!needle) return { kind: "unlisted", candidates: [] };
  const lower = needle.toLowerCase();
  const exact: Session[] = [];
  const prefixed: Session[] = [];
  const seen = new Set<string>();
  for (const s of candidatesFor(all, lower)) {
    if (mid && s.machine_id !== mid) continue;
    const key = `${s.machine_id}\0${s.session_id}`;
    if (seen.has(key)) continue;
    const hit = sessionMatchesID(s, needle, lower);
    if (!hit) continue;
    seen.add(key);
    if (hit === "exact") exact.push(s);
    else prefixed.push(s);
  }
  const matches = exact.length > 0 ? exact : prefixed;
  if (matches.length === 0) return { kind: "unlisted", candidates: [] };
  matches.sort(newestFirst);
  if (matches.length === 1) return { kind: exact.length > 0 ? "exact" : "prefix", session: matches[0], candidates: matches };
  return { kind: "ambiguous", candidates: matches };
}

export function resolveSessionLink(all: Session[], mid: string, sid: string, loaded: boolean): SessionLink {
  const mine = all.filter((s) => s.machine_id === mid);
  if (mine.some((s) => s.session_id === sid)) return { kind: "exact" };
  if (UUID_RE.test(sid)) return { kind: "exact" };
  if (!loaded) return { kind: "pending" };
  if (sid.length < MIN_PREFIX) return { kind: "unlisted" };
  const candidates = mine.filter((s) => s.session_id.startsWith(sid));
  if (candidates.length === 1) return { kind: "prefix", session: candidates[0] };
  if (candidates.length > 1) return { kind: "ambiguous", candidates: candidates.sort(newestFirst) };
  return { kind: "unlisted" };
}

function newestFirst(a: Session, b: Session): number {
  return stamp(b) - stamp(a) || a.machine_id.localeCompare(b.machine_id) || a.session_id.localeCompare(b.session_id);
}

function stamp(s: Session): number {
  const t = Date.parse(s.activity_at || s.updated_at || "");
  return Number.isFinite(t) ? t : 0;
}

const NOT_FOUND_RE = /\b(?:transcript for session|subagent) \S+ not found\b/i;

/** What to say when a conversation cannot be read: "not found" from the node in words, anything else as any request says
 *  it. The cause is read off the error, never out of a sentence made for the owner. */
export function sessionLoadError(e: unknown): string {
  const cause = typeof e === "string" ? e : e instanceof Error ? e.message : "";
  return NOT_FOUND_RE.test(cause) ? t("lib-session-link.not_found") : typeof e === "string" ? e : errorText(e);
}

/** Where a session's link really goes: its tab's `/t/…` when it has one, else `/s/<mid>/<whole id>`. */
export function sessionLinkRoute(all: Session[], s: Session, view?: SessionView): Route {
  return tabOfSessionLink(all, { mid: s.machine_id, sid: s.session_id, view }) ?? { name: "session", mid: s.machine_id, sid: s.session_id, ...(view && { view }) };
}
