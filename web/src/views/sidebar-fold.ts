// The sidebar folds to its dock, and opens again, like a blade: the icons of its head stay where they are, the words leave or come, the
// edge sweeps over and the page slides after it. The widths change once, in the one layout of the change itself; after that
// only transforms and opacity move. The dock and the open sidebar have their icons in the same places (dock.css),
// which is what makes this possible.
import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";
import { exitsPlay } from "../lib/busy-motion";
import { onBeforeFold } from "../lib/layout";
import { EASE } from "../ui/atoms/easing";
import { DEPTH, LAND, play } from "./cockpit/motion";

/** The dock's width. */
const DOCK = 56;
/** What of the page slides after an edge that moves beside it. A page that is no conversation slides whole. */
const PARTS = "[data-chat-title-row], [data-chat-title-row] + div > *, [data-strip], [data-chat-scroll], [data-nav-rail], [data-jump-pill], [data-search-return], [data-chat-dock], [data-chat-edges]";
/** What the open sidebar has beside the icons of its head, which are never faded, or they would blink; and all that is under it. */
const WORDS = "[data-assistant-switcher] > span:last-of-type, [data-sidebar-head] .sidebar-row > :not(:first-child), [data-new-agent], [data-fold-sidebar], [data-agents-view], [data-row-scroller], [data-usage-bars]";
/** The dock's own, that the open sidebar has elsewhere or nowhere. */
const DOCKED = ".dock-count, .dock-list > *, .dock > [data-fold-sidebar]";
/** The same on their way out: they all go at once, so the list goes as one. */
const LEAVING = ".dock-count, .dock-list, .dock > [data-fold-sidebar]";
/** How far out of sight a row of the sidebar's list is still whole in its likeness. */
const SPARE = 80;

/** A likeness of the sidebar. A row of its list that is far out of sight is empty in it (`.sidebar-row` keeps the height), so what
 *  is seen stands where it stood, and the likeness's style and layout cost about what is in sight, however long the list is. */
function likeness(side: HTMLElement) {
  const copy = side.cloneNode(true) as HTMLElement, list = side.querySelector("[data-row-scroller]");
  if (list) {
    const view = list.getBoundingClientRect(), rows = copy.querySelectorAll("[data-row-scroller] .sidebar-row");
    list.querySelectorAll(".sidebar-row").forEach((row, i) => {
      const { top, bottom } = row.getBoundingClientRect();
      if (bottom < view.top - SPARE || top > view.bottom + SPARE) rows[i].replaceChildren();
    });
  }
  return copy;
}

/** Where the page is seen: its middle, and the left edge of each of its parts, of the one that scrolls its words'. */
export function seePage() {
  const page = document.querySelector("main")!, { left, width } = page.getBoundingClientRect();
  const parts = page.querySelector("[data-chat-content]") ? [...page.querySelectorAll(PARTS)].filter((el) => !el.parentElement!.closest(PARTS)) : [page];
  return { middle: left + width / 2, lefts: new Map(parts.map((el) => [el, (el.querySelector("[data-chat-content]") ?? el).getBoundingClientRect().left])) };
}
export type SeenPage = ReturnType<typeof seePage>;

let sliding: Animation[] = [];
/** The page's parts slide from where they were seen to where they stand now, whatever edge moved them last; one that is new among
 *  them comes along with the middle. */
export function slidePage(was: SeenPage): Animation[] {
  sliding.forEach((animation) => animation.cancel());
  const now = seePage();
  return sliding = [...now.lefts].flatMap(([part, left]) => {
    const by = (was.lefts.get(part) ?? left + was.middle - now.middle) - left;
    return by && play(part, [{ transform: `translateX(${by}px)` }, { transform: "none" }], DEPTH) || [];
  });
}

/** Moves the column from what it was to what React has just drawn, whenever `folded` changes. */
export function useSidebarFold(column: RefObject<HTMLElement | null>, folded: boolean) {
  const was = useRef<{ folded: boolean; width: number; page: SeenPage; side: HTMLElement; scrolled: number }>(undefined);
  const stop = useRef<() => void>(undefined);
  const drawn = useRef(folded);
  useEffect(() => { drawn.current = folded; }, [folded]);
  useEffect(() => onBeforeFold(() => {
    const el = column.current, side = el?.querySelector("aside");
    was.current = undefined;
    if (!el?.offsetWidth || !side || !exitsPlay()) return;
    // one still on its way ends here: what follows is measured where things stand
    stop.current?.();
    stop.current = undefined;
    // what leaves is shown by a likeness: React draws the other one in its place
    was.current = { folded: drawn.current, width: el.offsetWidth, page: seePage(), side: likeness(side), scrolled: side.querySelector("[data-row-scroller]")?.scrollTop ?? 0 };
  }), [column]);
  useEffect(() => () => stop.current?.(), []);
  useLayoutEffect(() => {
    const el = column.current, from = was.current;
    was.current = undefined;
    if (!el || !from || from.folded === folded) return;
    const shell = el.closest<HTMLElement>("[data-app-shell]")!, wide = Math.max(from.width, el.offsetWidth), swept = wide - DOCK;
    const running: Animation[] = [], landing: Animation[] = [], added: HTMLElement[] = [];
    const run = (at: Element | null | undefined, frames: Keyframe[], more?: KeyframeAnimationOptions, into = running) => {
      const animation = play(at, frames, { ...DEPTH, ...more });
      if (animation) into.push(animation);
    };
    /** A likeness, for the eyes alone, `width` wide in `box`. */
    const add = (part: HTMLElement, className: string, width: number, box: HTMLElement) => {
      part.classList.add(className);
      part.style.width = `${width}px`;
      part.inert = true;
      part.setAttribute("aria-hidden", "true");
      box.append(part);
      added.push(part);
      return part;
    };
    // The edge sweeps as the end of a box that clips, and what is in the box moves the other way by as much, so it stands
    // still. A clip-path would say it in one line, but it is drawn a frame behind the transforms beside it.
    const out = { transform: `translateX(${-swept}px)` }, back = { transform: `translateX(${swept}px)` }, still = { transform: "none" };
    running.push(...slidePage(from.page));
    shell.dataset.folding = folded ? "in" : "out";
    const side = el.querySelector("aside")!;
    if (folded) {
      // two layers: the canvas with its edge and the words on it, and over them the dock, which React has drawn
      const canvas = add(document.createElement("div"), "fold-canvas", wide, el), words = add(from.side, "fold-ghost", from.width, canvas);
      const rows = words.querySelector("[data-row-scroller]");
      if (rows) rows.scrollTop = from.scrolled;
      run(canvas, [still, out], { fill: "forwards" });
      run(words, [{ ...still, opacity: 1 }, { opacity: 1, offset: .55 }, { ...back, opacity: 0 }], { fill: "forwards" });
      words.querySelectorAll(WORDS).forEach((word) => run(word, [{ opacity: 1 }, { opacity: 0 }], { duration: 160, easing: EASE, fill: "forwards" }));
      // an Agent below what the dock's list shows would land unseen: it gets no track, so a hundred cost no more than fill the
      // list. Where each stands is read for all of them before the first one moves, so no style pass comes between two of them.
      const list = side.querySelector(".dock-list"), under = list?.getBoundingClientRect().bottom ?? 0;
      const landed = [...side.querySelectorAll(DOCKED)].map((item) => item.parentElement !== list || item.getBoundingClientRect().top < under ? item : null);
      landed.forEach((item, i) => run(item, [{ opacity: 0, transform: "translateX(-8px) scale(.86)" }, { opacity: 1, transform: "none" }], { ...LAND, delay: 120 + Math.min(i, 3) * 35, fill: "backwards" }, landing));
    } else {
      run(el, [out, still]);
      run(side, [back, still]);
      const dock = add(from.side, "fold-ghost", from.width, el);
      run(dock, [back, still]);
      dock.querySelectorAll(LEAVING).forEach((item) => run(item, [{ opacity: 1 }, { opacity: 0 }], { duration: 120, easing: EASE, fill: "forwards" }));
      side.querySelectorAll(WORDS).forEach((word, i) =>
        run(word, [{ opacity: 0, transform: "translateX(-6px)" }, { opacity: 1, transform: "none" }], { duration: 300, delay: 60 + Math.min(i, 8) * 16, fill: "backwards" }));
    }
    const clear = () => {
      added.splice(0).forEach((box) => box.remove());
      delete shell.dataset.folding;
    };
    const end = () => {
      [...running, ...landing].forEach((animation) => animation.cancel());
      clear();
    };
    stop.current = end;
    // the likenesses go once the edge stands; what lands on the dock may still be on its way
    void Promise.allSettled(running.map((animation) => animation.finished)).then(() => { if (stop.current === end) clear(); });
  });
}
