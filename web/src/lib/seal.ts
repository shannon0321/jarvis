// An answer on its way. The question it answers stays listed until the hub has taken the answer and its card has been seen to
// say so; only then does the list close up. (The tray over Main lets go of it at once: lib/decision-echo.ts.) The hub's own
// news of the change can come before its reply, so the question is held from the moment it is sent, for the one list everything
// counts from (lib/needs-you.ts): the card, the numbers and the task's own row all change in the same frame.
import { useSyncExternalStore } from "react";
import { getCachedDecisions } from "./decisions";
import { shownManager } from "./manager-choice";
import type { ExternalDecision } from "./types";

/** How long the answer stands on its card before the list moves. */
export const SEAL_MS = 220;

/** `over`: the questions listed over it. */
interface Held { decision: ExternalDecision; manager: string; over: readonly string[] }
let held: ReadonlyMap<string, Held> = new Map();
const listeners = new Set<() => void>();
const publish = (next: ReadonlyMap<string, Held>) => {
  held = next;
  for (const listener of listeners) listener();
};

/** Keeps a question listed while its answer is on its way. */
export function holdDecision(decision: ExternalDecision) {
  const manager = shownManager(), listed = getCachedDecisions(manager).map(({ id }) => id);
  publish(new Map(held).set(decision.id, { decision, manager, over: listed.slice(0, Math.max(0, listed.indexOf(decision.id))) }));
}

/** Lets it go: at once where the answer did not arrive, and `sealed`, once that has been seen. */
export function releaseDecision({ id }: ExternalDecision, sealed: boolean) {
  const release = () => {
    const next = new Map(held);
    next.delete(id);
    publish(next);
  };
  if (sealed) setTimeout(release, SEAL_MS);
  else release();
}

export const useHeldDecisions = () => useSyncExternalStore((listener) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}, () => held, () => held);

/** The questions that wait for `manager`'s owner, and each one an answer is on its way to, in the place it had. */
export function withHeld(waiting: ExternalDecision[], all: ReadonlyMap<string, Held>, manager: string): ExternalDecision[] {
  let list = waiting;
  for (const { decision, manager: whose, over } of all.values()) {
    if (whose !== manager || list.some(({ id }) => id === decision.id)) continue;
    const at = list.findLastIndex(({ id }) => over.includes(id)) + 1;
    list = [...list.slice(0, at), decision, ...list.slice(at)];
  }
  return list;
}
