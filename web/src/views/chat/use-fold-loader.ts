import { useEffect, useRef, useState } from "react";
import type { Item } from "../../lib/types";
import type { ExpandFold } from "./fold-expansion";
import { foldKey, isFold } from "./fold-range";

interface Run {
  controller: AbortController;
  expandFold: ExpandFold;
  /** Asked for by this run: come in (still drawn until the next render), failed, or with more left. */
  tried: Set<string>;
}

const keyOf = (fold: Item) => (isFold(fold) ? foldKey(fold) : fold.id);

/** Loads an open group's folded steps, one fold after another, until none is left or the reader closes the group. One
 *  run takes them all: a fold that comes in changes the list, and does not cancel the read of the next one. */
export function useFoldLoader(folds: Item[], expandFold: ExpandFold) {
  const [loading, setLoading] = useState(false);
  const [status, setStatus] = useState<"failed" | "more" | null>(null);
  const [attempt, setAttempt] = useState(0);
  const lastAttempt = useRef(0);
  const wanted = useRef(folds);
  const run = useRef<Run | null>(null);
  // the folds by their ids: a new list with the same folds is not a new fetch
  const listed = JSON.stringify(folds.map(keyOf));

  useEffect(() => () => {
    run.current?.controller.abort();
    run.current = null;
  }, []);

  useEffect(() => {
    wanted.current = folds;
    const resume = lastAttempt.current !== attempt;
    lastAttempt.current = attempt;
    const going = run.current;
    if (going && folds.length && !resume && going.expandFold === expandFold) {
      // one that left the list and comes back to it is folded again, and read again
      const keys = new Set(folds.map(keyOf));
      for (const key of going.tried) if (!keys.has(key)) going.tried.delete(key);
      return;
    }
    going?.controller.abort();
    run.current = null;
    setStatus(null);
    setLoading(folds.length > 0);
    if (!folds.length) return;
    const mine: Run = { controller: new AbortController(), expandFold, tried: new Set() };
    run.current = mine;
    const { signal } = mine.controller;
    const next = () => wanted.current.find((fold) => !mine.tried.has(keyOf(fold)));
    void (async () => {
      for (let fold = next(); fold; fold = next()) {
        mine.tried.add(keyOf(fold));
        let more = false;
        const complete = await expandFold(fold, signal, { resume, onMore: () => { more = true; } }).catch(() => false);
        if (signal.aborted) return;
        if (complete === false) setStatus((was) => (more ? was ?? "more" : "failed"));
      }
      run.current = null;
      setLoading(false);
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [listed, expandFold, attempt]);

  return { loading, status, retry: () => setAttempt((n) => n + 1) };
}
