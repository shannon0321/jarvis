// Reader-controlled expansion survives live remounts and history paging; a run's completion collapses its summary.
import { useCallback, useEffect, useLayoutEffect, useState } from "react";

/** What was last said of a key, and when: of two that speak of the same steps, the later one holds. */
const opened = new Map<string, { open: boolean; at: number }>();
let words = 0;
const say = (key: string, open: boolean) => void opened.set(key, { open, at: ++words });
/** The drawn groups, told when something outside them opened theirs (`openExpanded`). */
const openListeners = new Set<(keys: ReadonlySet<string>) => void>();
const redraw = (keys: string[]) => {
  const set = new Set(keys);
  openListeners.forEach((l) => l(set));
};

/** Opens these keys from outside their groups ("Jump to the step that started it"): the ones on screen redraw open. */
export function openExpanded(keys: string[]) {
  if (!keys.length) return;
  for (const k of keys) say(k, true);
  redraw(keys);
}

/** The key of a background round's line (Lines.tsx): its exchanges are not drawn until it opens. */
export const roundKey = (scope: string, line: string) => `${scope}supervision:${line}`;

/** Folded ranges (seq … through_seq) that were opened, by chat, oldest first. The steps a range stands for get a key of
 *  their own once they are in, so what was said of the range is said of them. */
const foldRanges = new Map<string, { from: number; through: number; at: number }[]>();

/** The stretches of work seen running, so that one that ended while it was off the screen folds too. */
const running = new Set<string>();

/** Forget what was opened: for tests, whose rows reuse the same ids. */
export function forgetExpanded() {
  opened.clear();
  running.clear();
  foldRanges.clear();
}

export function openFoldRange(scope: string, from: number, through: number) {
  foldRanges.set(scope, [...(foldRanges.get(scope) ?? []), { from, through, at: ++words }]);
}

export function useExpanded(key: string, initial = false): [boolean, (next: boolean | ((v: boolean) => boolean)) => void] {
  const [, bump] = useState(0);
  const value = opened.get(key)?.open ?? initial;
  useEffect(() => {
    const listen = (keys: ReadonlySet<string>) => keys.has(key) && bump((n) => n + 1);
    openListeners.add(listen);
    return () => void openListeners.delete(listen);
  }, [key]);
  const set = useCallback(
    (next: boolean | ((v: boolean) => boolean)) => {
      say(key, typeof next === "function" ? next(opened.get(key)?.open ?? initial) : next);
      bump((n) => n + 1);
    },
    [key, initial],
  );
  return [value, set];
}

/** Whether a stretch of work is open, running or done: the last thing said of it, by its own key or by the folded range
 *  its steps came out of. Closed until something opens it (`nested`: open, inside an open one), and closed again when its
 *  run ends. */
export function useWorkOpen(scope: string, group: { id: string; seq?: number }, live: boolean, nested = false): [boolean, (next: boolean) => void] {
  const key = scope + group.id;
  const [, set] = useExpanded(key, nested);
  useLayoutEffect(() => {
    if (live) return void running.add(key);
    if (!running.delete(key)) return;
    say(key, false);
    redraw([key]); // before paint
  }, [key, live]);
  const { seq } = group;
  const own = opened.get(key);
  const range = seq === undefined ? undefined : foldRanges.get(scope)?.findLast(({ from, through }) => seq >= from && seq <= through);
  return [range && range.at > (own?.at ?? 0) ? true : own?.open ?? nested, set];
}
