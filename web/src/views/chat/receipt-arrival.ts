// How a receipt comes to its place. The echo draws it first and the hub's own card takes over, perhaps while it is still on its way: both go on
// with one arrival, which began as the answer set off.
import { useLayoutEffect, useRef, useState } from "react";
import { onMoves } from "../../lib/decision-echo";
import { play } from "../cockpit/motion";

/** `lands`: it is carried here from the tray (views/cockpit/carry.ts) and lands that long after it set off; until it has `landed` it is not
 *  seen. `card`: who draws it. */
export interface Arrival { ids: ReadonlySet<string>; at: number; lands?: number; landed?: boolean; card?: HTMLElement }

const RISE_MS = 280, LIGHT_MS = 750, ARRIVAL = "arrival";
/** An answer is seen on its way for at least this long, however fast the hub is. */
export const SEEN_MS = 640;
/** After this nothing of an arrival moves any more. */
const OVER_MS = 1500;

let latest: Arrival | undefined;
onMoves((ids, back) => { latest = back ? undefined : { ids, at: performance.now() }; });
/** The arrival under way, of any of these answers. */
export const arrivalOf = (ids?: readonly string[]) => latest && performance.now() - latest.at < OVER_MS && (!ids || ids.some((id) => latest!.ids.has(id))) ? latest : undefined;

/** Plays it from where it is by now: the card rises to its place, or stands unseen until it is brought there, and then one light goes round its
 *  edge. */
export function arrive(card: HTMLElement, { at, lands, landed }: Arrival) {
  const since = performance.now() - at;
  const go = (el: Element | null, frames: Keyframe[], options: KeyframeAnimationOptions) => {
    const run = play(el, frames, { id: ARRIVAL, fill: "backwards", ...options });
    if (run) run.currentTime = since;
  };
  for (const run of card.getAnimations?.({ subtree: true }) ?? []) if (run.id === ARRIVAL) run.cancel();
  if (lands) landed || go(card, [{ opacity: 0 }, { opacity: 0 }], { duration: OVER_MS });
  else go(card, [{ opacity: 0, transform: "translateY(20px) scale(.96)" }, { opacity: 1, transform: "none" }], { duration: RISE_MS });
  go(card.querySelector("[data-light]"), [{ opacity: 0, transform: "translateX(-60%)" }, { opacity: 1, offset: .3 }, { opacity: 1, offset: .6 }, { opacity: 0, transform: "translateX(160%)" }],
    { delay: lands ?? RISE_MS, duration: LIGHT_MS, easing: "ease-in-out" });
}

/** It has been brought there: whoever draws it is seen from this frame on. */
export function land(arrival: Arrival) {
  arrival.landed = true;
  for (const run of arrival.card?.getAnimations?.() ?? []) if (run.id === ARRIVAL) run.cancel();
}

/** The arrival a card that is drawn now goes on with, if there is one, and whether it is still to be seen on its way. */
export function useArrival(ids: readonly string[]) {
  const card = useRef<HTMLElement>(null);
  const [arrival] = useState(() => arrivalOf(ids));
  const left = () => arrival ? arrival.at + SEEN_MS - performance.now() : 0;
  const [early, setEarly] = useState(() => left() > 0);
  useLayoutEffect(() => {
    if (!arrival) return;
    arrival.card = card.current!;
    arrive(card.current!, arrival);
    const timer = setTimeout(() => setEarly(false), Math.max(0, left()));
    return () => clearTimeout(timer);
  }, [arrival]); // eslint-disable-line react-hooks/exhaustive-deps -- once, as it comes in
  return { card, early, arrives: Boolean(arrival) };
}
