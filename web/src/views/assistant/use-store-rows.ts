import { useRef } from "react";
import { useStore, type State } from "../../lib/store";

/** Two rows with the same fields, each the same value or object. */
function sameRow(a: object, b: object): boolean {
  const ka = Object.keys(a), kb = Object.keys(b);
  return ka.length === kb.length && ka.every((k) => Object.is((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]));
}

/** useStore for a list of rows a selector builds: useStore compares one level down only, and rows made anew always
 *  differ, so the last list stands while every row has the same fields as before. */
export function useStoreRows<T extends object>(select: (s: State) => T[]): T[] {
  const last = useRef<T[] | null>(null);
  return useStore((s) => {
    const rows = select(s);
    const prev = last.current;
    if (prev && prev.length === rows.length && rows.every((r, i) => sameRow(r, prev[i]))) return prev;
    last.current = rows;
    return rows;
  });
}
