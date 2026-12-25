// One card on its way: from the tray to its place in Main as an answer is sent, and back where the answer is refused. It is one object all the
// way. It leaves its place in the very frame that place is given up and turns into what it will be as it goes, and the real one at the other end
// is not seen before it has landed. An answer given on a card that does not show comes out from behind the tray. The dock closes up behind the
// card, or opens for it, and the words over the dock glide along, all on one spring. Every change of the tray comes by here, so the dock moves with
// one thing at a time; its own height is growth.ts's.
import { useSyncExternalStore } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { arrivalOf, arrive, land, type Arrival } from "../chat/receipt-arrival";
import { ends, growth, pastEnd } from "./growth";
import { DEPTH, play } from "./motion";
import { goToEnd } from "./pull-out";

interface Look { copy: HTMLElement; box: DOMRect; dot?: DOMRect; scrolled: number }
/** What becomes of a question of the tray: its answer `goes` to Main, or `comes` back refused, or it `leaves`, taken off the list elsewhere. */
type How = "goes" | "comes" | "leaves";
/** The page as it stood right before: what goes, the tray, and the dock with the chat over it. */
interface Was { at: number; how: How; card?: Look; tray?: DOMRect; dock: HTMLElement; chat: HTMLElement; seen: number; top: number; end: boolean }

const LIFT_MS = 200;
let was: Was | undefined;

const chatOver = (dock: Element | null) => dock?.parentElement?.querySelector<HTMLElement>("[data-chat-scroll]");
const dotOf = (card: Element) => card.querySelector("[data-lead]")?.getBoundingClientRect();
const wordsOf = (chat: HTMLElement) => (chat.firstElementChild as HTMLElement).offsetHeight;
const sized = (el: HTMLElement, { width, height }: DOMRect) => { Object.assign(el.style, { width: `${width}px`, height: `${height}px` }); return el; };

/** Looks at the page before it changes. `card`: what goes, if it is seen. Where nobody is looking, or motion is reduced, the change is all
 *  there is. */
export function look(how: How, dock: HTMLElement | null, tray: HTMLElement | null, card?: HTMLElement | null) {
  was = undefined;
  const chat = chatOver(dock);
  if (!dock || !chat || !exitsPlay() || !dock.offsetHeight || dock.closest("[inert]")) return;
  const seen: Was = was = { at: performance.now(), how, dock, tray: tray?.getBoundingClientRect(), chat, seen: chat.clientHeight, top: chat.scrollTop, end: pastEnd(chat) > -2,
    card: card?.offsetHeight ? { copy: copyOf(card), box: card.getBoundingClientRect(), dot: dotOf(card), scrolled: scrollerOf(card)?.scrollTop ?? 0 } : undefined };
  // with the last question the tray's own component goes, and nobody is left there to say that the page has changed
  requestAnimationFrame(() => { if (was === seen && !tray?.isConnected) move(null); });
}

/** A slow phone takes its time to draw the change; one that never came is not mistaken for the next. */
const fresh = () => was && performance.now() - was.at < 300 ? was : undefined;
/** Whether the change being drawn is a card that leaves the tray or comes back to it. */
export const carrying = () => Boolean(fresh()?.card);

/** How many cards are on their way. */
let away = 0;
const listeners = new Set<() => void>();
const onWay = (by: 1 | -1) => { away += by; for (const listener of listeners) listener(); };
/** Whether the dock still moves with a card that left it or came back. */
export const useDockMoves = () => useSyncExternalStore((listener) => { listeners.add(listener); return () => void listeners.delete(listener); }, () => away > 0);

/** The tray's own height. */
const height = growth();
export const { begin, stands } = height;

/** Every change of the tray comes by here. `tray`: as it stands now, if it does; `shape`: what gives it its height. Where a card left or came back
 *  the page is moved there from how it was looked at. */
export function move(tray: HTMLElement | null, shape = "") {
  const from = fresh();
  was = undefined;
  if (!from) return height.grow(tray, shape);
  height.settle();
  const { how, card, chat, dock } = from, back = how === "comes", arrival = how === "goes" ? arrivalOf() : undefined;
  const to = back ? from.tray ? tray?.querySelector<HTMLElement>("[data-open-need]") : tray : arrival?.card;
  let flight: Promise<void> | undefined;
  if (to?.isConnected && (card || arrival && from.tray)) {
    for (const run of to.getAnimations?.() ?? []) run.cancel();
    // where it will stand once the page is still: Main goes to its end for a receipt
    const at = to.getBoundingClientRect(), rest = new DOMRect(at.left, at.top + (back ? 0 : pastEnd(chat)), at.width, at.height);
    flight = carry(card, to, card?.box ?? new DOMRect(at.left, from.tray!.top, at.width, at.height), rest, dock, arrival);
  } else if (card) flight = liftOff(card, back);
  height.grow(tray, shape, { seen: from.tray?.height });
  onWay(1);
  void Promise.all([flight, giveWay(from)]).finally(() => onWay(-1));
  if (how === "goes" && !from.end) goToEnd();
}

/** The dock has another height now, or Main one thing more. Words kept at their end stand where they stood and glide to their place as the
 *  difference closes. */
async function giveWay({ dock, chat, seen, top, end }: Was) {
  const words = wordsOf(chat), from = top > 0 ? words - top : Math.max(seen, words), room = chat.clientHeight - from;
  // over the words until they have made room, and over a card that comes out from behind it
  dock.classList.add("ck-over");
  const moves = end && Math.abs(Math.max(0, words - from) - Math.max(0, words - chat.clientHeight)) >= 1;
  await ends(moves ? play(dock, [{ marginTop: `${room}px` }, { marginTop: "0px" }], DEPTH) : undefined, DEPTH.duration);
  dock.classList.remove("ck-over");
}

const scrollerOf = (card: Element) => card.closest(".ck-need") ?? card.querySelector(".ck-need");
const FOUND_BY = ["id", "data-testid", "data-decision", "data-decision-dock", "data-decision-receipt", "data-echo", "data-open-need"];

/** What a card looks like: with the tray's colours where it is a card in it, and nothing the page finds the real one by. */
function copyOf(card: HTMLElement) {
  const copy = card.cloneNode(true) as HTMLElement, typed = card.querySelectorAll("textarea"), tray = card.parentElement?.closest<HTMLElement>(".ck-tray");
  copy.querySelectorAll("textarea").forEach((field, i) => { field.value = typed[i].value; });
  for (const name of FOUND_BY) for (const part of [copy, ...copy.querySelectorAll(`[${name}]`)]) part.removeAttribute(name);
  sized(copy, card.getBoundingClientRect());
  if (!tray) return copy;
  const shell = document.createElement("div");
  shell.className = tray.className;
  shell.append(copy);
  return sized(shell, card.getBoundingClientRect());
}

/** A plate with a card's looks on it, for nobody to press or hear of. */
function plateOf(box: DOMRect, ...looks: HTMLElement[]) {
  const plate = document.createElement("div");
  plate.className = "ck-fly";
  plate.inert = true;
  plate.setAttribute("aria-hidden", "true");
  Object.assign(plate.style, { left: `${box.left}px`, top: `${box.top}px` });
  plate.append(...looks);
  return sized(plate, box);
}
const scrollTo = ({ copy, scrolled }: Look) => { const scroller = scrollerOf(copy); if (scroller) scroller.scrollTop = scrolled; };

/** With no place in sight to go to, the card lifts off, or sinks back, and is gone. */
async function liftOff(card: Look, back: boolean) {
  const plate = plateOf(card.box, card.copy);
  document.body.append(plate);
  scrollTo(card);
  await ends(play(plate, [{ opacity: 1, transform: "none" }, { opacity: 0, transform: `translateY(${back ? 16 : -16}px) scale(.96)` }], { duration: LIFT_MS, fill: "forwards" }), LIFT_MS);
  plate.remove();
}

/** Takes the card from where it was to `rest`, where `to` stands once the page is still. Without `card` it is the same all the way, behind the
 *  dock at first. */
async function carry(card: Look | undefined, to: HTMLElement, box: DOMRect, rest: DOMRect, dock: HTMLElement, arrival?: Arrival) {
  const at = to.getBoundingClientRect(), dotTo = dotOf(to), next = copyOf(to), plate = plateOf(rest, next), size = rest.width / box.width, both = { ...DEPTH, fill: "both" } as const;
  if (arrival) arrive(to, Object.assign(arrival, { lands: DEPTH.duration }));
  const unseen = arrival ? undefined : play(to, [{ opacity: 0 }, { opacity: 0 }], { duration: 2 * DEPTH.duration });
  if (!card) {
    plate.style.zIndex = "0";
    dock.before(plate);
  } else {
    const { copy, dot } = card;
    plate.append(copy);
    document.body.append(plate);
    scrollTo(card);
    // the looks lie on each other, as wide as the plate all the way: one is gone before the other is read
    play(copy, [{ transform: "none" }, { transform: `scale(${size})` }], both);
    play(next, [{ transform: `scale(${1 / size})` }, { transform: "none" }], both);
    play(copy, [{ opacity: 1 }, { opacity: 0 }], { duration: 110, easing: "ease-out", fill: "both" });
    play(next, [{ opacity: 0 }, { opacity: 1 }], { duration: 140, delay: 80, easing: "ease-out", fill: "both" });
    // the tray's dot leads, the same one all the way; its glow is the tray's
    if (dot && dotTo) {
      for (const part of [copy, next]) part.querySelector<HTMLElement>("[data-lead]")!.style.visibility = "hidden";
      const lead = document.createElement("span"), glow = [{ opacity: 1 }, { opacity: 0 }];
      lead.className = "ck-lead";
      Object.assign(sized(lead, dotTo).style, { left: `${dotTo.left - at.left}px`, top: `${dotTo.top - at.top}px` });
      plate.append(lead);
      const x = dot.left + dot.width / 2 - box.left - (dotTo.left + dotTo.width / 2 - at.left), y = dot.top + dot.height / 2 - box.top - (dotTo.top + dotTo.height / 2 - at.top);
      play(lead, [{ transform: `translate(${x}px, ${y}px)` }, { transform: "none" }], both);
      play(lead, arrival ? glow : glow.reverse(), { ...both, pseudoElement: "::after" });
    }
  }
  await ends(play(plate, [{ transform: `translate(${box.left - rest.left}px, ${box.top - rest.top}px)`, width: `${box.width}px`, height: `${box.height}px` },
    { transform: "none", width: `${rest.width}px`, height: `${rest.height}px` }], both), DEPTH.duration);
  // wherever the chat has moved the real one meanwhile, the plate goes the rest of the way: a receipt that moved itself would make the chat longer
  const stands = (arrival ? arrival.card : to)?.getBoundingClientRect(), dx = (stands?.left ?? 0) - rest.left, dy = (stands?.top ?? 0) - rest.top;
  if (stands?.height && Math.hypot(dx, dy) >= 1) await ends(play(plate, [{ translate: "0 0" }, { translate: `${dx}px ${dy}px` }], { duration: LIFT_MS, fill: "forwards" }), LIFT_MS);
  // in one frame the plate is gone and the real one is there
  plate.remove();
  if (arrival) land(arrival);
  unseen?.cancel();
}
