// Words leaving a task's window for the main conversation. The bubble is laid out in the chat first, unseen, and a copy
// of it travels there from the box the words were typed in. Only transform and opacity move, and the copy and the bubble
// are never seen together.
import { useSyncExternalStore } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { DEPTH, GLIDE, play } from "./motion";

interface Landing { id: string; flying: boolean }
let landing: Landing | null = null;
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => { listeners.add(listener); return () => void listeners.delete(listener); };
function setLanding(next: Landing | null) {
  landing = next;
  for (const listener of listeners) listener();
}

/** The message on its way from a task's window: Main goes to its end for it. */
export const useLanding = () => useSyncExternalStore(subscribe, () => landing?.id, () => undefined);
/** Main goes to its end: something of the owner's has just come there. */
export function goToEnd() {
  if (landing) return;
  setLanding({ id: "end", flying: false });
  requestAnimationFrame(() => landing?.id === "end" && setLanding(null));
}
/** Whether this message's copy is in the air: its bubble keeps its place and is not seen. */
export const useInFlight = (id: string | undefined) =>
  useSyncExternalStore(subscribe, () => Boolean(id && landing?.flying && landing.id === id), () => false);

/** The words set off for the side a moment after they leave the box. */
const LAG_MS = 70;
const FLIGHT_MS = DEPTH.duration + LAG_MS;
/** The least time a change of aim takes. */
const TURN_MS = 160;
const frame = () => new Promise<void>((done) => requestAnimationFrame(() => done()));
/** Asked again each time: the bubble is another element once the hub has the message. */
const bubbleOf = (id: string) => [...document.querySelectorAll<HTMLElement>("[data-stage] [data-input]")]
  .findLast((el) => el.dataset.input === id)?.querySelector<HTMLElement>("[data-hit-target]");

/** Where the bubble will stand, in the window, with the chat at its end and the page back at full size: the chat may
 *  still be gliding there, and the page behind a layer is drawn a little smaller. */
function placeOf(bubble: HTMLElement) {
  const stage = bubble.closest<HTMLElement>("[data-stage]")!;
  const chat = bubble.closest<HTMLElement>("[data-chat-scroll]");
  const shell = stage.parentElement!.getBoundingClientRect(), drawn = stage.getBoundingClientRect();
  const scale = drawn.width / stage.offsetWidth || 1;
  const box = bubble.getBoundingClientRect();
  const left = shell.left + (box.left - drawn.left) / scale;
  const top = shell.top + (box.top - drawn.top) / scale - (chat ? chat.scrollHeight - chat.clientHeight - chat.scrollTop : 0);
  const words = bubble.querySelector("[data-bubble-text]")?.getBoundingClientRect() ?? box;
  return { left, top, width: bubble.offsetWidth, height: bubble.offsetHeight, inset: { x: (words.left - box.left) / scale, y: (words.top - box.top) / scale } };
}

/** Takes message `id` from `words`, the field it was typed in, to its bubble. `lift` hides the words there and closes the
 *  window, in the frame the copy appears; it is told whether the words go to the right. Without `fly`, or where motion is reduced, the message is simply there.
 *  Resolves once the bubble is seen. */
export async function pullOut(id: string, words: HTMLElement, lift: (toRight: boolean) => void, fly: boolean): Promise<void> {
  const flying = fly && exitsPlay();
  setLanding({ id, flying });
  // Drawn, and hidden there, before anything is lifted. A long chat draws a new row out of sight first and puts it in
  // its place some frames later.
  let bubble: HTMLElement | null | undefined, to: ReturnType<typeof placeOf> | undefined;
  for (let i = 0; i < 8 && !(to && to.top >= 0 && to.top + to.height <= innerHeight); i++) {
    await frame();
    bubble = bubbleOf(id);
    to = bubble ? placeOf(bubble) : undefined;
  }
  // a window left meanwhile has nowhere to lift the words from
  if (!flying || !words.isConnected || !bubble || !to || to.top < 0 || to.top + to.height > innerHeight || to.height > innerHeight / 2) {
    lift(false);
    return setLanding(null);
  }
  const from = words.getBoundingClientRect();
  const [across, down, shade] = [0, 0, 0].map(() => document.createElement("div"));
  across.className = "ck-pull";
  across.inert = true;
  across.setAttribute("aria-hidden", "true");
  Object.assign(across.style, { left: `${to.left}px`, top: `${to.top}px`, width: `${to.width}px`, height: `${to.height}px` });
  shade.className = "ck-pull-shade";
  const copy = bubble.cloneNode(true) as HTMLElement;
  Object.assign(copy.style, { position: "relative", opacity: "1" });
  down.append(shade, copy);
  across.append(down);
  document.body.append(across);
  const aside = from.left - to.left - to.inset.x;
  lift(aside < 0);
  const runs = [
    play(across, [{ transform: `translateX(${aside}px)` }, { transform: "none" }], { ...DEPTH, delay: LAG_MS, fill: "both" }),
    play(down, [{ transform: `translateY(${from.top - to.top - to.inset.y}px)` }, { transform: "none" }], { ...GLIDE, fill: "both" }),
    play(shade, [{ opacity: 0 }, { opacity: 1, offset: .2 }, { opacity: 1, offset: .6 }, { opacity: 0 }], { duration: FLIGHT_MS, easing: "linear", fill: "both" }),
  ];
  // A reply that comes meanwhile moves the bubble up, and the words bend towards where it stands now: a change of aim
  // starts from wherever the last one has got to.
  let landed = false, aim = 0;
  const ends = performance.now() + FLIGHT_MS;
  void (async () => {
    while (!landed) {
      const at = bubbleOf(id);
      const next = at ? placeOf(at).top - to.top : aim;
      if (Math.abs(next - aim) >= 1) {
        aim = next;
        play(across, [{ translate: `0 ${aim}px` }], { duration: Math.max(TURN_MS, ends - performance.now()), fill: "forwards" });
      }
      await frame();
    }
  })();
  // an animation of a page put in the background never finishes
  await Promise.race([Promise.allSettled(runs.map((run) => run?.finished)), new Promise((done) => setTimeout(done, FLIGHT_MS + 400))]);
  landed = true;
  const end = bubbleOf(id), at = end?.getBoundingClientRect(), was = copy.getBoundingClientRect();
  setLanding(null);
  across.remove();
  // the chat may have moved it meanwhile, and a message still being sent is drawn dimmer: both settle from here
  if (at) play(end, [{ opacity: 1, transform: `translate(${was.left - at.left}px, ${was.top - at.top}px)` },
    { opacity: getComputedStyle(end!).opacity, transform: "none" }], { duration: 200 });
}
