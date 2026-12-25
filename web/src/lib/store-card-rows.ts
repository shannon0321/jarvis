import { api } from "./api";
import { computerListed, pushedSession } from "./rows/sessions";
import { runtimeIdentity, SESSIONS_LOOKUP_FEATURE } from "./runtime-list";
import { SESSIONS_LIST_FEATURE } from "./session-list";
import { getSession, rememberSessionRow } from "./store-sessions";
import { notify, state } from "./store-state";
import type { Interaction, Session } from "./types";

/** The exact lookups of pending cards' sessions (#8584): the row the hub returned (none: it has no such session) and
 *  whether a later list change has made it stale. The newest trusted visibility after the list's own rows. */
const cardRows = new Map<string, { row?: Session; fresh: boolean }>();
/** Failed lookups: tries so far and when the next may go (backoff); after CARD_LOOKUP_TRIES a card stays as it is. */
const cardRetries = new Map<string, { tries: number; at: number }>();
const cardInFlight = new Set<string>();
/** How many list changes each card's session has had (upserts and removals): a lookup asked before the latest one
 *  answers for an older row, so its answer is dropped (#8584). */
const cardRowVersions = new Map<string, number>();
const CARD_LOOKUPS_AT_ONCE = 4;
const CARD_LOOKUP_TRIES = 4;
const CARD_RETRY_MS = 1_000;
let cardGeneration = 0;
let cardRetryTimer: ReturnType<typeof setTimeout> | undefined;
let cardRowsFor: [Interaction[], Session[]] | null = null;
let listedFor: Session[] | null = null;
let listedIndex = new Map<string, Session>();
const cardIdentity = (mid: string, sid: string) => runtimeIdentity({ machine_id: mid, session_id: sid } as Session);
function listedRows(): Map<string, Session> {
  if (listedFor !== state.sessionSummaries) {
    listedFor = state.sessionSummaries;
    listedIndex = new Map(state.sessionSummaries.map((row) => [runtimeIdentity(row), row]));
  }
  return listedIndex;
}

/** The row that says whether a card's session is hidden (#8584). On a paging hub a chat detail kept from an opened chat
 *  is not refreshed by summary deltas: the list's row decides, else the card's exact lookup, and only then any row. */
export function cardSessionRow(mid: string, sid: string): Session | undefined {
  if (state.features.includes(SESSIONS_LIST_FEATURE)) {
    const id = cardIdentity(mid, sid);
    const row = listedRows().get(id) ?? pushedSession(mid, sid) ?? cardRows.get(id)?.row;
    if (row) return row;
  }
  return getSession(mid, sid);
}

/** List changes say which off-page rows changed: a changed row is that session's newest word, a removed one (hidden,
 *  ended or filtered out) is asked about again. A lookup still out for either answers for the row before the change:
 *  its version moves, so that answer is dropped. A dropped answer is asked again only while the row is not fresh (a
 *  removal), so each list change costs at most one more lookup. */
export function cardRowsChanged(upsert: Session[], remove: string[]) {
  let changed = false;
  const moved = (id: string) => { cardRowVersions.set(id, (cardRowVersions.get(id) ?? 0) + 1); cardRetries.delete(id); changed = true; };
  for (const row of upsert) {
    const id = runtimeIdentity(row);
    if (cardRows.has(id) || cardInFlight.has(id)) { cardRows.set(id, { row, fresh: true }); moved(id); }
  }
  for (const id of remove) {
    const known = cardRows.get(id);
    if (known?.fresh) cardRows.set(id, { ...known, fresh: false });
    if (known?.fresh || cardInFlight.has(id)) moved(id);
  }
  if (changed) lookUpCardSessions(true);
}

export function forgetCardRows(stale: boolean) {
  cardGeneration++;
  cardInFlight.clear();
  cardRetries.clear();
  cardRowVersions.clear(); // the lookups out are dropped by cardGeneration already
  clearTimeout(cardRetryTimer);
  cardRetryTimer = undefined;
  cardRowsFor = null;
  if (!stale) cardRows.clear();
  else for (const [id, known] of cardRows) cardRows.set(id, { ...known, fresh: false });
}

/** A pending card whose session no list holds: a paging hub can leave child, off-page and directory-hidden sessions out
 *  of the Agents list's pages. An exact lookup for its row (`sessions_lookup`) puts it among the row hints, so the card
 *  can be answered wherever it shows (the main chat's Needs you, the Inbox), and says whether its folder is hidden. Keeps
 *  going, a few at a time, until every card's session is known; failures back off and stop after a few tries. */
export function lookUpCardSessions(force = false) {
  if (!state.features.includes(SESSIONS_LOOKUP_FEATURE)) return;
  if (!force && cardRowsFor?.[0] === state.interactions && cardRowsFor[1] === state.sessionSummaries) return;
  cardRowsFor = [state.interactions, state.sessionSummaries];
  const bounded = state.features.includes(SESSIONS_LIST_FEATURE);
  const listed = listedRows();
  const cards = new Map<string, [string, string]>();
  for (const ix of state.interactions) if (ix.session_id) cards.set(cardIdentity(ix.machine_id, ix.session_id), [ix.machine_id, ix.session_id]);
  // the answers for cards that are gone go with them
  for (const id of cardRows.keys()) if (!cards.has(id)) cardRows.delete(id);
  for (const id of cardRetries.keys()) if (!cards.has(id)) cardRetries.delete(id);
  for (const id of cardRowVersions.keys()) if (!cards.has(id) && !cardInFlight.has(id)) cardRowVersions.delete(id);
  const now = Date.now();
  let nextRetry = Infinity;
  for (const [id, [mid, sid]] of cards) {
    if (cardInFlight.size >= CARD_LOOKUPS_AT_ONCE) break;
    if (computerListed(mid)) continue; // the page has every row the hub could answer with
    if (listed.has(id) || cardRows.get(id)?.fresh || cardInFlight.has(id)) continue;
    if (!bounded && !cardRows.has(id) && getSession(mid, sid)) continue;
    const retry = cardRetries.get(id);
    if (retry && retry.tries >= CARD_LOOKUP_TRIES) continue;
    if (retry && retry.at > now) { nextRetry = Math.min(nextRetry, retry.at); continue; }
    void lookUpCardSession(id, mid, sid);
  }
  clearTimeout(cardRetryTimer);
  cardRetryTimer = nextRetry === Infinity ? undefined : setTimeout(() => { cardRetryTimer = undefined; lookUpCardSessions(true); }, nextRetry - now);
}

async function lookUpCardSession(id: string, mid: string, sid: string) {
  const generation = cardGeneration;
  const version = cardRowVersions.get(id) ?? 0;
  const current = () => generation === cardGeneration && version === (cardRowVersions.get(id) ?? 0);
  cardInFlight.add(id);
  const params = new URLSearchParams({ summary: "1", limit: "1", machine_id: mid, session_id: sid });
  try {
    const page = await api<{ sessions?: Session[] }>(`/sessions?${params}`);
    if (!current()) return;
    const found = page?.sessions?.[0];
    const row = found && runtimeIdentity(found) === id ? found : undefined;
    cardRows.set(id, { row, fresh: true });
    cardRetries.delete(id);
    if (row) {
      rememberSessionRow(row);
      notify(); // what reads the card's row (can it be answered, is its folder hidden) reads it again
    }
  } catch {
    if (!current()) return;
    const tries = (cardRetries.get(id)?.tries ?? 0) + 1;
    cardRetries.set(id, { tries, at: Date.now() + CARD_RETRY_MS * 2 ** (tries - 1) });
  } finally {
    if (generation === cardGeneration) {
      cardInFlight.delete(id);
      lookUpCardSessions(true);
    }
  }
}
