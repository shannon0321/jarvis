// The height of a box over a message box, under words that are being read. As it comes, turns into another, is folded or goes it takes its new height
// from the one it was last seen with, and the words stay on its edge: they move once, and never jump. It knows nothing of what is in the box.
import { DEPTH, play } from "./motion";

const chatOver = (dock: Element | null) => dock?.parentElement?.querySelector<HTMLElement>("[data-chat-scroll]");
const heightOf = (el: Element) => el.getBoundingClientRect().height;
/** How far the chat stands past its end, or before it (negative). */
export const pastEnd = (chat: HTMLElement) => chat.scrollTop - Math.max(0, (chat.firstElementChild as HTMLElement).offsetHeight - chat.clientHeight);

/** An animation of a page put in the background never finishes. */
export const ends = (run: Animation | undefined, ms: number) => Promise.race([run?.finished ?? new Promise((done) => setTimeout(done, ms)), new Promise((done) => setTimeout(done, ms + 400))]).catch(() => {});

/** What a box brings along, and takes with it, besides its own height: the dock's gap, and the room for a ring round it. To be asked while it has
 *  none. */
function around(box: HTMLElement) {
  const above = box.closest<HTMLElement>("[data-chat-dock-above]"), next = above?.nextElementSibling;
  if (!above || !next) return 0;
  // the room is there only with something in it
  return [...above.children].some((el) => el !== box && placed(el)) ? parseFloat(getComputedStyle(above).rowGap) || 0 : next.getBoundingClientRect().top - above.getBoundingClientRect().top;
}
const placed = (el: Element): boolean => el.getClientRects().length > 0 || [...el.children].some(placed);

/** One for each place a box can stand in. */
export function growth() {
  /** What stood there as it was last drawn: how high, and what gave it that height. */
  let stood: { shape: string; height: number } | undefined, growing: Animation | undefined, gap: Animation | undefined;
  const place = {
    /** The place is new. What is there with it simply stands; `late`, nothing was, and whatever comes is seen to come. */
    begin(late: boolean) {
      gap?.cancel();
      growing = gap = undefined;
      stood = late ? { shape: "", height: 0 } : undefined;
    },
    /** Told of every height the box is painted with, on its way too (a ResizeObserver on it). `glides`: it has it from something in it that came or
     *  went by itself, and takes it on the way there. */
    stands(box: HTMLElement, glides = false) {
      if (!stood) return;
      const seen = stood.height;
      stood.height = heightOf(box);
      if (glides && !growing) place.grow(box, stood.shape, { seen });
    },
    /** Lets a height still on its way be what it will be, to be measured. */
    settle: () => growing?.cancel(),
    /** After every change. `box`: as it stands now, if it does; `shape`: what gives it its height. `seen`: the height it is known to have had, where
     *  something else moves with it. */
    grow(box: HTMLElement | null, shape: string, moves?: { seen?: number }) {
      const last = stood;
      if (!box) return place.begin(true);
      if (growing && !moves && last?.shape === shape) return;
      const seen = moves ? moves.seen : last?.height;
      growing?.cancel();
      growing = undefined;
      const height = heightOf(box), dock = box.closest<HTMLElement>("[data-chat-dock]"), chat = chatOver(dock), end = chat && pastEnd(chat) > -2;
      stood = { shape, height };
      if (seen === undefined || Math.abs(height - seen) < 1 || !moves && last?.shape === shape) return;
      // before there are words there is nothing for it to push up
      if (!seen && !chat?.querySelector("[data-line]")) return;
      // it goes: its style says that it has no height any more (chat/GrowingBox.tsx)
      const taken = height ? 0 : around(box);
      const run = growing = play(box, [{ height: `${seen}px`, minHeight: 0 }, { height: `${height}px`, minHeight: 0 }], DEPTH);
      if (!run) return;
      stood.height = seen;
      const from = seen ? gap ? parseFloat(getComputedStyle(dock!).marginTop) || 0 : 0 : -around(box), to = height ? 0 : -taken;
      gap?.cancel();
      gap = from === to ? undefined : play(dock, [{ marginTop: `${from}px` }, { marginTop: `${to}px` }], { ...DEPTH, fill: height ? "none" : "forwards" });
      // the dock was as low as it will be for a moment, and the chat went along: its end is over the box as that stands now
      if (end) chat.scrollTop = chat.scrollHeight;
      box.classList.add("ck-grows");
      // a phone's keyboard comes or goes: the box has another height by then, and has it at once
      const stop = () => run.cancel(), view = window.visualViewport;
      view?.addEventListener("resize", stop, { once: true });
      void ends(run, DEPTH.duration).then(() => {
        view?.removeEventListener("resize", stop);
        if (growing !== run) return;
        growing = undefined;
        box.classList.remove("ck-grows");
      });
    },
  };
  return place;
}
