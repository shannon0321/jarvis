import { errorText } from "./api";
import { clearAssistantSnapshot, readAssistantSnapshot, writeAssistantSnapshot } from "./assistant-snapshot";
import { availableConversation } from "./conversation-deleted";
import { unlistedConversations } from "./conversation-origins";
import { discardFeedCache, feedCacheScope, mainConversationMachine, readFeedCache } from "./feed-cache";
import { chosenManager, defaultKnown, defaultManager, noteConversation, onDefaultManager, onManagerChoice, shownManager } from "./manager-choice";
import { sessionFromSnapshot } from "./session-entity";
import { sessionRow } from "./sessions-delta";
import { ReadRetry, retryableRead } from "./read-retry";
import { numbered } from "./store-read";
import { set, state, type State } from "./store-state";
import type { AssistantInfo, Session } from "./types";

function currentAssistantSnapshot(page: string) {
  const kept = readAssistantSnapshot(page);
  if (kept && !page && defaultKnown() && kept.manager && kept.manager !== defaultManager()) {
    clearAssistantSnapshot(page);
    return null;
  }
  return kept;
}
let defaultAssistantRetry = "";
const assistantAsked = numbered<AssistantInfo>("/assistant");
/** A failed read is made again by itself: the page keeps showing the last answer meanwhile. */
const assistantRetry = new ReadRetry();

/** What became of each conversation the assistant was read again for (unlistedConversations), by the page it was read
 *  for (pageOf: another manager's page reads its own answer): the reads so far, at most UNLISTED_TRIES; whether one is
 *  on its way; and whether a row of it came meanwhile (archived, renamed: a state newer than that read's), in which case
 *  another read follows it. A read that failed, was not taken or did not list it leaves it to be asked about again at
 *  its next row (review of #10199: the hub can list a new conversation a moment after its row comes). */
const askedForUnlisted = new Map<string, { tries: number; reading: boolean; changed: boolean }>();
const UNLISTED_TRIES = 3;

/** `rows` (of the assistant's machine) bring conversations the held answer does not list (#10190): one another client
 *  made. The answer is read again for them, so the conversation
 *  comes in with everything it gives one (its manager noted for its requests, its title, its details), not as a list row
 *  laid in by this page. */
export function askAboutUnlisted(rows: readonly Session[]) {
  const a = state.assistant;
  if (!a) return;
  const page = pageOf();
  const key = (id: string) => `${page}\u0000${id}`;
  for (const r of rows) {
    const e = askedForUnlisted.get(key(r.session_id));
    if (e?.reading) e.changed = true;
  }
  readUnlisted(unlistedConversations(a, rows).map(key).filter((k) => {
    const e = askedForUnlisted.get(k);
    return !e || (!e.reading && e.tries < UNLISTED_TRIES);
  }));
}

function readUnlisted(keys: string[]) {
  if (!keys.length) return;
  for (const k of keys) {
    const e = askedForUnlisted.get(k) ?? { tries: 0, reading: false, changed: false };
    askedForUnlisted.set(k, { tries: e.tries + 1, reading: true, changed: false });
  }
  // Once listed, its rows are no longer unlisted ones: only a row that came while this read was on its way reads again.
  const settle = () => {
    const again: string[] = [];
    for (const k of keys) {
      const e = askedForUnlisted.get(k);
      if (!e) continue; // signed out meanwhile (reset)
      e.reading = false;
      if (e.changed && e.tries < UNLISTED_TRIES) again.push(k);
    }
    readUnlisted(again);
  };
  void refreshAssistant().then(settle, settle);
}

// The assistant's conversations are sessions on its machine too: the change that keeps the copy in `assistant`
// current, to go with the sessions' own (one update, not two).
export function syncAssistant(mid: string, list: Session[], discover = true): Partial<State> {
  const a = state.assistant;
  if (!a || a.machine_id !== mid) return {};
  if (discover) askAboutUnlisted(list);
  let changed = false;
  const convs = a.conversations.map((c) => {
    const s = sessionRow(list, c.session_id);
    if (!s) return c;
    // a push carries its machine's whole list, parsed anew in a full snapshot: a conversation it leaves as it was keeps
    // its object (the sidebar's memoized rows compare by identity)
    const next = sessionFromSnapshot(c, s);
    if (next === c) return c;
    changed = true;
    return next;
  });
  return changed ? { assistant: { ...a, conversations: convs } } : {};
}

/** A setting of the assistant's changed from this page (#8324): the copy in `assistant` shows it before the hub answers. */
export function patchAssistant(patch: Partial<Omit<AssistantInfo, "conversations">>) {
  const a = state.assistant;
  if (a) set({ assistant: { ...a, ...patch } });
}

/** A different default owns every no-header answer still on its way. Retire those reads and ask once for the new one. */
function replaceDefaultAssistant() {
  const manager = defaultManager();
  if (defaultAssistantRetry === manager) return;
  defaultAssistantRetry = manager;
  assistantAsked.forget();
  assistantByManager.delete("");
  clearAssistantSnapshot("");
  set({ assistant: null, assistantSnapshotManager: null, assistantError: null });
  void refreshAssistant().catch(() => {});
}

/** Reads the page's assistant again; true when its answer is the one in place now (not one a later answer, or another
 *  manager's page, made old meanwhile). */
export async function refreshAssistant(): Promise<boolean> {
  const from = pageOf();
  if (!state.assistant) restoreAssistantPage();
  const asked = assistantAsked.ask();
  try {
    const a = await asked.answer;
    if (!asked.fresh() || from !== pageOf()) return false;
    assistantRetry.reset();
    const assistant = { ...a, conversations: (a.conversations ?? []).filter(availableConversation) };
    const manager = assistant.manager || from || (defaultKnown() ? defaultManager() : "");
    if (!from && defaultKnown() && manager && manager !== defaultManager()) {
      replaceDefaultAssistant();
      return false;
    }
    defaultAssistantRetry = "";
    const scope = feedCacheScope();
    const cached = readFeedCache(scope);
    if (cached && (cached.manager ?? "") === from && (cached.machineID !== mainConversationMachine(assistant) || cached.sessionID !== assistant.main)) discardFeedCache(scope);
    writeAssistantSnapshot(from, manager, assistant);
    assistantByManager.set(cacheKey(), assistant);
    // its conversations' own requests (feed, stop…) go to it, whichever manager the page shows later
    // (the default's are not noted: with no header the hub finds their manager itself)
    const owner = chosenManager() ?? undefined;
    for (const c of assistant.conversations) noteConversation(c.session_id, owner);
    if (assistant.main) noteConversation(assistant.main, owner);
    set({ assistant, assistantSnapshotManager: null, assistantError: null });
    return true;
  } catch (err) {
    if (asked.fresh() && from === pageOf()) {
      set({ assistantError: errorText(err) });
      if (retryableRead(err)) assistantRetry.later(() => void refreshAssistant().catch(() => {}));
    }
    throw err;
  }
}

// The last /assistant answer of each manager this page showed: an offline one's history stays viewable (its requests
// answer 503 assistant_offline), and switching back shows the page at once while it is read again.
const assistantByManager = new Map<string, AssistantInfo>();

/** The assistant page asked for: "" the default's (no header goes, whichever manager the default turns out to be),
 *  else the manager picked on it. */
const pageOf = () => chosenManager() ?? "";
/** Where the page's answer is kept: under its manager, the one picked (kept across reloads, so it may be there before
 *  the roster is read) or the default once the roster said which that is; "" before (the default's, whose id is not
 *  known yet), moved under the default's id when it is. */
const cacheKey = () => chosenManager() ?? (defaultKnown() ? defaultManager() : "");

// The manager whose page is drawn (null: the default's, before the roster said which that is).
let drawnPage = { page: pageOf(), manager: null as string | null };

// Another manager picked on the assistant page, or the default moved while its page is shown: that manager's page, from
// what this page kept of it until the hub answers. The placeholder default becoming the roster's is the same page.
onManagerChoice(() => {
  const page = pageOf();
  const manager = defaultKnown() ? shownManager() : null;
  const same = page === drawnPage.page && (drawnPage.manager === null || manager === null || manager === drawnPage.manager);
  drawnPage = { page, manager };
  if (same) return;
  assistantAsked.forget();
  const assistant = assistantByManager.get(cacheKey());
  const kept = assistant ? null : currentAssistantSnapshot(page);
  set({ assistant: assistant ?? kept?.assistant ?? null, assistantSnapshotManager: kept?.manager ?? null, assistantError: null });
  void refreshAssistant().catch(() => {});
});

// The default's page read before the roster said which manager that is: it is that one's.
onDefaultManager((was) => {
  if (!was.settled && drawnPage.page === "") drawnPage = { page: "", manager: defaultManager() };
  const kept = assistantByManager.get("");
  const current = pageOf() === "" ? state.assistantSnapshotManager || state.assistant?.manager || kept?.manager : undefined;
  const staleKept = kept?.manager && kept.manager !== defaultManager();
  if (staleKept) {
    assistantByManager.delete("");
    clearAssistantSnapshot("");
  }
  if (current && current !== defaultManager()) {
    replaceDefaultAssistant();
    return;
  }
  if (staleKept) return;
  if (was.settled || !kept) return;
  assistantByManager.delete("");
  assistantByManager.set(defaultManager(), kept);
});

export function restoreAssistantPage() {
  const page = pageOf();
  const kept = currentAssistantSnapshot(page);
  if (kept) set({ assistant: kept.assistant, assistantSnapshotManager: kept.manager, assistantError: null });
}

export function forgetAssistantConversation() {
  for (const [manager, info] of assistantByManager) {
    assistantByManager.set(manager, { ...info, conversations: info.conversations.filter(availableConversation) });
  }
}

export function resetAssistantReads() {
  assistantRetry.reset();
  assistantAsked.forget();
  assistantByManager.clear();
  defaultAssistantRetry = "";
  askedForUnlisted.clear();
}
