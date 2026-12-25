// What the owner just answered, as Main shows it at once: on its way, then confirmed. The hub's own receipt of the same answers takes its
// place as it comes (views/chat/DecisionReceipt.tsx). The questions leave the tray as their answers set off, and one that was refused is
// back in it.
import { useCallback, useSyncExternalStore } from "react";
import type { ResumedDecision } from "./continuity-wire";
import { onCredentialChange } from "./api";

export interface Echo { key: number; decisions: readonly ResumedDecision[]; state: "sending" | "sent" }
/** One question answered, and what Main says of it. `version`: what was asked then; asked anew it waits anew. */
export interface Answered { id: string; version: string; tells: readonly ResumedDecision[] }

/** The answers on their way or in, that the hub has shown nothing of yet, and the questions they were to. */
interface Echoes { list: readonly Echo[]; away: ReadonlySet<string> }
const NONE: Echoes = { list: [], away: new Set() };
let state = NONE;
let keys = 0;
const listeners = new Set<() => void>();
const publish = (next: Partial<Echoes>) => {
  state = { ...state, ...next };
  for (const listener of listeners) listener();
};
export const clearEchoes = () => publish(NONE);
onCredentialChange(clearEchoes);

/** Told of questions as they go out of the tray, and `back` as they come back to it, while the page still stands as it was. */
type Moves = (ids: ReadonlySet<string>, back: boolean) => void;
const watchers = new Set<Moves>();
export function onMoves(watch: Moves) {
  watchers.add(watch);
  return () => void watchers.delete(watch);
}

const questionKey = (id: string, version: string) => `${id}@${version}`;

/** The answers set off, together: one echo. */
export function sendEcho(answers: readonly Answered[]): number {
  const ids = new Set(answers.map(({ id }) => id));
  for (const watch of watchers) watch(ids, false);
  publish({
    list: [...state.list, { key: ++keys, decisions: answers.flatMap(({ tells }) => tells), state: "sending" }],
    away: new Set([...state.away, ...answers.map(({ id, version }) => questionKey(id, version))]),
  });
  return keys;
}

/** The hub has them, but for the ones in `refused`. */
export function settleEcho(key: number, refused: ReadonlySet<string>) {
  if (refused.size) for (const watch of watchers) watch(refused, true);
  publish({
    list: state.list.flatMap((echo) => {
      if (echo.key !== key) return [echo];
      const decisions = echo.decisions.filter(({ id }) => !refused.has(id));
      return decisions.length ? [{ ...echo, decisions, state: "sent" as const }] : [];
    }),
    away: refused.size ? awayBut(refused) : state.away,
  });
}
const awayBut = (ids: ReadonlySet<string>) => new Set([...state.away].filter((question) => !ids.has(question.slice(0, question.lastIndexOf("@")))));

/** From here on the hub's list alone says whether these wait, the same question again too. */
export const leaveToList = (ids: ReadonlySet<string>) => publish({ away: awayBut(ids) });

export const dropEcho = (key: number) => publish({ list: state.list.filter((echo) => echo.key !== key) });

/** The hub's own receipt tells these: what it does not tell yet stays. */
export function replaceEchoes(ids: readonly string[]) {
  if (!state.list.some((echo) => echo.decisions.some(({ id }) => ids.includes(id)))) return;
  publish({ list: state.list.flatMap((echo) => {
    const decisions = echo.decisions.filter(({ id }) => !ids.includes(id));
    return decisions.length === echo.decisions.length ? [echo] : decisions.length ? [{ ...echo, decisions }] : [];
  }) });
}

const useEchoState = <T>(pick: () => T) => useSyncExternalStore((listener) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}, pick, pick);
export const useEchoes = () => useEchoState(() => state.list);
/** Whether the answer to this version of the question is on its way or in. */
export function useAway(): (question: { id: string; revision: string }) => boolean {
  const away = useEchoState(() => state.away);
  return useCallback(({ id, revision }) => away.has(questionKey(id, revision)), [away]);
}
