import { isHeldLevel } from "./attention";
import { dropElicitationDraft } from "./elicitation";
import { runtimeSessions } from "./runtime-list";
import { SESSIONS_LIST_FEATURE } from "./session-list";
import { set, state } from "./store-state";
import type { Resolution } from "./answered";
import type { Interaction } from "./types";

export interface AnsweredCard {
  ix: Interaction;
  resolution: Resolution;
  /** The hub said it was answered already: the resolution is the answer that took effect, not what was just sent. */
  already?: boolean;
  /** When this page answered it (Date.now(), set by endInteraction): lib/session-answers.ts compares it
   *  with the agent's state_since. */
  at?: number;
  /** Handed back to the computer (dismiss; or the hub says it was handed back already): its agent still waits there,
   *  so session-answers does not count it as answered (#4877). */
  handedBack?: boolean;
  /** The hub has withdrawn the card (its interaction_resolved came, or it was over already): until then a sessions push
   *  that still says needs_you may be from before the answer took (#4877). */
  withdrawn?: boolean;
}
// Every change to the pending interactions (an event, an answer from this page), numbered: a /interactions snapshot
// asked for before a change must not undo it when it lands. refresh() waits for /sessions too (seconds on a busy hub),
// so without this a card answered meanwhile came back, clickable, and answering it again said "no longer pending".
let ixRev = 0;
const ixChanges = new Map<string, { rev: number; ix: Interaction | null }>();
const IX_CHANGES_KEPT = 500;

function refreshCountsForCard(prev: Interaction | undefined, next: Interaction | undefined) {
  if (!isHeldLevel(prev?.push_level) && !isHeldLevel(next?.push_level)) return;
  if (state.features.includes(SESSIONS_LIST_FEATURE)) runtimeSessions.invalidate();
}

function changeInteraction(id: string, ix: Interaction | null) {
  ixChanges.delete(id); // re-inserted: the oldest are dropped first
  ixChanges.set(id, { rev: ++ixRev, ix });
  if (ixChanges.size > IX_CHANGES_KEPT) ixChanges.delete(ixChanges.keys().next().value!);
  if (ix) resolvedSeen.delete(id);
  // the hub sends every pending card again now and then: one that says what the page has already changes nothing
  const index = state.interactions.findIndex((item) => item.id === id);
  if (ix) {
    const old = state.interactions[index];
    if (old && JSON.stringify(old) === JSON.stringify(ix)) return;
    const interactions = [...state.interactions];
    interactions[index < 0 ? interactions.length : index] = ix;
    return interactions;
  }
  dropElicitationDraft(id);
  if (index >= 0) return state.interactions.filter((item) => item.id !== id);
}

/** A card as every view reads it. Only a question is held for a supervising conversation; a manager from before that rule
 *  still marks an approval, a plan or a terminal dialog so, and it would be drawn nowhere, its own chat included. */
function unheld(ix: Interaction): Interaction {
  if (ix.kind === "question" || (!ix.supervisor_pending && !ix.delegating)) return ix;
  const card = { ...ix };
  delete card.supervisor_pending;
  delete card.delegating;
  return card;
}

function publish(interactions: Interaction[] | undefined, answered?: Record<string, AnsweredCard>) {
  if (interactions && answered) set({ interactions, answered });
  else if (interactions) set({ interactions });
  else if (answered) set({ answered });
}

/** The pending interactions from a snapshot asked for at revision `before`, with what changed since. */
export function mergeInteractions(snapshot: Interaction[], before: number): Interaction[] {
  snapshot = snapshot.map(unheld);
  const seen = new Set(snapshot.map((i) => i.id));
  for (const id of [...endedHere.keys()]) {
    if (!seen.has(id) && (ixChanges.get(id)?.rev ?? 0) <= before) endedHere.delete(id);
  }
  const out = new Map(snapshot.map((i) => [i.id, i]));
  for (const [id, c] of ixChanges) {
    if (c.rev <= before) continue;
    if (c.ix) out.set(id, c.ix);
    else out.delete(id);
  }
  // Apply the revision overlay first. A superseded snapshot instance cannot clear a newer local settlement.
  for (const [id, ix] of out) if (isEndedHere(ix)) out.delete(id);
  // A refresh can enumerate pending cards differently. Keep each surviving card in its
  // original dock position so a collapsed stack does not hide the owner's active field.
  const interactions: Interaction[] = [];
  for (const old of state.interactions) {
    const refreshed = out.get(old.id);
    if (refreshed) {
      interactions.push(refreshed);
      out.delete(old.id);
    }
  }
  interactions.push(...out.values());
  for (const ix of interactions) resolvedSeen.delete(ix.id);
  return interactions;
}

const ANSWERED_MS = 20_000;
const answerTimers = new Map<string, ReturnType<typeof setTimeout>>();

// Cards this page ended (answered, found over, handed back), mapped to their created_at timestamp, newest last.
// Until the hub withdraws one (interaction_resolved or a later snapshot without it), replays of that same card
// instance are ignored (#1541). A withdrawn card, or a newer instance with a different created_at, is shown again
// so the chat never hides a card that still keeps the session in needs_you.
const endedHere = new Map<string, string>();
const ENDED_KEPT = 500;

function isEndedHere(ix: Interaction): boolean {
  const endedAt = endedHere.get(ix.id);
  if (endedAt === undefined) return false;
  if (endedAt && ix.created_at && endedAt !== ix.created_at) {
    endedHere.delete(ix.id);
    return false;
  }
  return true;
}

/**
 * An interaction this page answered (or found over when it tried): its card goes at once, without waiting for the
 * hub's interaction_resolved, which may be late or lost with a socket. With `answer` it shows answered for a while.
 */
export function endInteraction(id: string, answer?: AnsweredCard) {
  const cur = state.interactions.find((i) => i.id === id);
  const createdAt = answer?.ix.created_at ?? cur?.created_at ?? "";
  if (cur && cur.created_at && createdAt && cur.created_at !== createdAt) return;
  const withdrawn = resolvedSeen.has(id);
  if (!withdrawn) {
    endedHere.delete(id);
    endedHere.set(id, createdAt);
    if (endedHere.size > ENDED_KEPT) endedHere.delete(endedHere.keys().next().value!);
  }
  const interactions = changeInteraction(id, null);
  if (!answer) return publish(interactions);
  const card = { ...answer, at: answer.at ?? Date.now(), withdrawn: answer.withdrawn || answer.already === true || withdrawn };
  clearTimeout(answerTimers.get(id));
  answerTimers.set(id, setTimeout(() => dropAnswered(id, card), ANSWERED_MS));
  publish(interactions, { ...state.answered, [id]: card });
}

// Cards the hub has withdrawn (interaction_resolved), newest last: the event often comes before the answer's own reply.
const resolvedSeen = new Set<string>();
const RESOLVED_KEPT = 200;

/** The hub withdrew a card (interaction_resolved, on the same socket as the sessions pushes). */
export function cardWithdrawn(id: string) {
  publish(undefined, withdraw(id));
}

function withdraw(id: string) {
  endedHere.delete(id);
  resolvedSeen.delete(id);
  resolvedSeen.add(id);
  if (resolvedSeen.size > RESOLVED_KEPT) resolvedSeen.delete(resolvedSeen.values().next().value!);
  const cur = state.answered[id];
  if (!cur || cur.withdrawn) return;
  return { ...state.answered, [id]: { ...cur, withdrawn: true } };
}

/** Takes an answered card away (its time is up, or closed); `only` keeps a newer one for the same id (the same answer
 *  marked withdrawn since is still that one: compared by its time). */
export function dropAnswered(id: string, only?: AnsweredCard) {
  const cur = state.answered[id];
  if (!cur || (only && cur !== only && cur.at !== only.at)) return;
  clearTimeout(answerTimers.get(id));
  answerTimers.delete(id);
  const answered = { ...state.answered };
  delete answered[id];
  set({ answered });
}
export const interactionRevision = () => ixRev;

export function receiveInteraction(ix: Interaction) {
  ix = unheld(ix);
  const prev = state.interactions.find((i) => i.id === ix.id);
  if (isEndedHere(ix)) return;
  publish(changeInteraction(ix.id, ix));
  refreshCountsForCard(prev, ix);
}

export function resolveInteraction(id: string) {
  const prev = state.interactions.find((i) => i.id === id);
  publish(changeInteraction(id, null), withdraw(id));
  refreshCountsForCard(prev, undefined);
}

export function resetInteractionVersions() {
  dropElicitationDraft();
  ixChanges.clear();
  resolvedSeen.clear();
  endedHere.clear();
  for (const timer of answerTimers.values()) clearTimeout(timer);
  answerTimers.clear();
}
