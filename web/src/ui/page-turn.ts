// A phone's page turns: the new one comes over the old one from the right, and Back lets it go there. The browser holds the
// old page's picture meanwhile, so that one page is mounted at a time. A browser that cannot, and reduced motion, just
// change the page, and so do we when the browser has moved it itself (a swipe from the edge).
import { useLayoutEffect, useReducer, useRef } from "react";
import { flushSync } from "react-dom";
import { pageComes, shownByBrowser } from "../lib/back-close";
import { exitsPlay } from "../lib/busy-motion";
import "./page-turn.css";

export type Turn = "on" | "back";

const canTurn = () => exitsPlay() && "startViewTransition" in document && !document.hidden && !shownByBrowser();

/** What waits for the picture of the page it changes. */
let waiting: (() => void)[] | undefined;
let last: ViewTransition | undefined;
function turnPage(way: Turn, change: () => void) {
  if (waiting) return void waiting.push(change);
  waiting = [change];
  const { dataset } = document.documentElement;
  dataset.turn = way;
  pageComes(true);
  const turn = last = document.startViewTransition(() => {
    const changes = waiting!;
    waiting = undefined;
    flushSync(() => changes.forEach((run) => run()));
    pageComes(false);
  });
  // the browser gives a tap to neither page while it holds their pictures: a finger ends the turn, and its tap finds the page
  const stop = () => turn.skipTransition();
  addEventListener("pointerdown", stop, true);
  turn.ready.catch(() => {}); // stopped before it began
  const over = () => { removeEventListener("pointerdown", stop, true); if (last === turn) delete dataset.turn; };
  turn.finished.then(over, over);
}

/** `now`, or what was there before it for as long as the page needs to begin turning. `turn`: whether going from one to the
 *  other turns a page, and which way. */
export function usePageTurn<T>(on: boolean, now: T, turn: (from: T, to: T) => Turn | undefined): T {
  const shown = useRef(now), latest = useRef(now);
  latest.current = now;
  const [, draw] = useReducer((n: number) => n + 1, 0);
  const way = on && canTurn() ? turn(shown.current, now) : undefined;
  if (!way) shown.current = now;
  const turns = Boolean(way);
  useLayoutEffect(() => {
    if (way) turnPage(way, () => { shown.current = latest.current; draw(); });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once for each turn: what changes while it waits comes with it
  }, [turns]);
  return shown.current;
}

/** The same for a page that is open or not. */
export const useOpenTurn = (on: boolean, open: boolean) => usePageTurn(on, open, (from, to) => from === to ? undefined : to ? "on" : "back");
