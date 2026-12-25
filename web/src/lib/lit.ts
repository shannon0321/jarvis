// The light between the chat and the rail: pointing at a task in one marks it in the other. One set of task ids and
// where the pointer is; each anchor and card asks only whether it is lit, so a move of the pointer draws those two.
import { useSyncExternalStore, type FocusEvent, type PointerEvent } from "react";

export type LitSource = "chat" | "rail";
export interface Lit { ids: readonly string[]; from: LitSource }

let lit: Lit | null = null;
const listeners = new Set<() => void>();

export function setLit(next: Lit | null) {
  if (next === lit || next && lit && next.from === lit.from && next.ids.join() === lit.ids.join()) return;
  lit = next;
  for (const listener of listeners) listener();
}

/** Lights a task for a moment, as pointing at it would. What the pointer lights meanwhile is left alone. */
export function flashLit(id: string, ms: number) {
  const flash: Lit = { ids: [id], from: "chat" };
  setLit(flash);
  setTimeout(() => { if (lit === flash) setLit(null); }, ms);
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};
const current = () => lit;

export const useLit = () => useSyncExternalStore(subscribe, current, current);

export function useIsLit(id: string | readonly string[] | undefined): boolean {
  const read = () => lit !== null && (typeof id === "string" ? lit.ids.includes(id) : Boolean(id?.some((task) => lit?.ids.includes(task))));
  return useSyncExternalStore(subscribe, read, read);
}

/** The handlers of an element that stands for these tasks. A finger does not hover; the keyboard's focus lights too. */
export function litBy(ids: readonly string[], from: LitSource) {
  return {
    onPointerEnter: (e: PointerEvent) => { if (e.pointerType !== "touch") setLit(ids.length ? { ids, from } : null); },
    onPointerLeave: () => setLit(null),
    onFocus: (e: FocusEvent<HTMLElement>) => { if (e.target.matches(":focus-visible")) setLit(ids.length ? { ids, from } : null); },
    onBlur: () => setLit(null),
  };
}
