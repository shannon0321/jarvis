import { id, number, shape, string } from "../../lib/wire-guards";
import { escapeChatLine } from "./chat-line-element";

/** A message, a reply or a stretch of work, by the name it keeps, and its offset under the view's top. */
interface Part { name: string; offset: number }

/** A row held at an offset under the view's top. */
export interface RowPlace {
  kind: "row";
  /** What is held. Absent while `line` is not drawn yet: a return to a conversation, a row a window has not mounted. */
  node?: Element | Range;
  offset: number;
  /** The chat line `node` is in and that line's own offset, to find the place again once `node` is replaced. */
  line?: string;
  lineOffset: number;
  /** What of that line `node` is in. After a reload it finds the place where the line does not: what was opened over it is closed again. */
  part?: Part;
  /** Taken from where the reader scrolled to, rather than asked for. */
  reading: boolean;
  /** In a place kept for a return: the newest message the reader knew of. */
  newest?: string;
}

/** The one thing the chat keeps still while its layout changes. */
export type Place = { kind: "end" } | RowPlace;

export const END: Place = { kind: "end" };

/** Where each conversation was when another page took the middle, or the browser took this one away. It opens there again,
 *  whichever way it is come back to, after a reload too: its tab keeps the place. The end is not kept. */
const PLACE = "persona.chatPlace.";
interface KeptPlace { line: string; offset: number; part?: Part; newest?: string }
const isPart = shape<Part>({ name: id, offset: number });
const isKept = shape<KeptPlace>({ line: id, offset: number }, { part: isPart, newest: string });

export function leaveAt(sid: string, place: Place, newest?: string) {
  try {
    // what it held is gone with the page: the line it was in, and how far under the view's top, find it again
    if (place.kind === "row" && place.line) {
      const kept: KeptPlace = { line: place.line, offset: place.lineOffset, part: place.part, newest };
      sessionStorage.setItem(PLACE + sid, JSON.stringify(kept));
    } else sessionStorage.removeItem(PLACE + sid);
  } catch { /* full or blocked: it opens at its end */ }
}
export function leftAt(sid: string): Place {
  try {
    const kept: unknown = JSON.parse(sessionStorage.getItem(PLACE + sid) ?? "null");
    if (isKept(kept)) return { kind: "row", line: kept.line, lineOffset: kept.offset, offset: kept.offset, part: kept.part, reading: false, newest: kept.newest };
  } catch { /* nothing that can be read */ }
  return END;
}

export function rowOffset(scroller: HTMLElement, row: Element | Range): number {
  return row.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
}

export function endGap(scroller: HTMLElement): number {
  return scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
}

/** The first thing drawn inside `row` that starts in view, so what changes above it in a tall row does not move it. */
function firstStartInView(row: Element, viewTop: number): Element {
  let at = row;
  while (at.getBoundingClientRect().top < viewTop) {
    const next = [...at.children].find((child) => {
      const box = child.getBoundingClientRect();
      return box.height > 0 && box.bottom > viewTop;
    });
    if (!next) break;
    at = next;
  }
  return at;
}

const PART = "[data-items], [data-group-id]";
const partName = (part: HTMLElement) => part.dataset.groupId ?? part.dataset.items!.split(" ")[0]!;

/** Holds `node` at `offset`, with the line and the part of it that it is in. */
export function rowPlace(scroller: HTMLElement, node: Element | Range, offset: number, reading = false): RowPlace {
  const inside = node instanceof Range ? node.startContainer.parentElement : node;
  const line = inside?.closest<HTMLElement>("[data-line]");
  const row = line?.firstElementChild;
  let part: HTMLElement | undefined; // the outermost: a step goes with the stretch it is in
  for (let at = inside?.closest<HTMLElement>(PART); at && line?.contains(at); at = at.parentElement?.closest<HTMLElement>(PART)) part = at;
  const offsetOf = (el: Element) => offset + rowOffset(scroller, el) - rowOffset(scroller, node);
  const name = part ? partName(part) : "";
  return {
    kind: "row", node, offset, line: line?.dataset.line, lineOffset: row ? offsetOf(row) : offset,
    part: part && name ? { name, offset: offsetOf(part) } : undefined, reading,
  };
}

/** Where the reader is: what starts first in the view. A place without a row when none is drawn there yet (a long jump
 *  through a window). A row outside the view is no place: its window drops it as soon as the view is right. */
export function readingPlace(scroller: HTMLElement): RowPlace {
  const { top: viewTop, bottom: viewBottom } = scroller.getBoundingClientRect();
  for (const line of scroller.querySelectorAll<HTMLElement>("[data-line]")) {
    const row = line.firstElementChild;
    const box = row?.getBoundingClientRect();
    if (!row || !box || box.bottom <= viewTop) continue;
    if (box.top >= viewBottom) break;
    const node = firstStartInView(row, viewTop);
    return rowPlace(scroller, node, rowOffset(scroller, node), true);
  }
  return { kind: "row", offset: 0, lineOffset: 0, reading: true };
}

const isDrawn = (node: Element | Range) => (node instanceof Range ? node.startContainer : node).isConnected;

/** What stands for `place` now and the offset it belongs at. Undefined when it is not drawn, or when its line shrank out
 *  of the view (the work being read was folded away). */
export function locatePlace(scroller: HTMLElement, place: RowPlace): { node: Element | Range; offset: number } | undefined {
  if (place.node && isDrawn(place.node)) return { node: place.node, offset: place.offset };
  if (place.line === undefined) return;
  const row = scroller.querySelector(`[data-line="${escapeChatLine(place.line)}"]`)?.firstElementChild;
  if (!row) return;
  const { part } = place;
  const drawn = part && !place.node && [...row.querySelectorAll<HTMLElement>(PART)].find((el) => partName(el) === part.name);
  // work whose steps were read is folded after a reload: it stands at the top itself
  if (drawn) return { node: drawn, offset: drawn.getBoundingClientRect().height + part.offset > 0 ? part.offset : 0 };
  if (row.getBoundingClientRect().height + place.lineOffset >= 0) return { node: row, offset: place.lineOffset };
}
