import { escapeChatLine } from "./chat-line-element";

/** A row held at an offset under the view's top. */
export interface RowPlace {
  kind: "row";
  /** What is held. Absent while `line` is not drawn yet: a return to a conversation, a row a window has not mounted. */
  node?: Element | Range;
  offset: number;
  /** The chat line `node` is in and that line's own offset, to find the place again once `node` is replaced. */
  line?: string;
  lineOffset: number;
  /** Taken from where the reader scrolled to, rather than asked for. */
  reading: boolean;
  /** In a place kept for a return: the newest message the reader knew of. */
  newest?: string;
}

/** The one thing the chat keeps still while its layout changes. */
export type Place = { kind: "end" } | RowPlace;

export const END: Place = { kind: "end" };

/** Where each conversation was when another page took the middle. It opens there again, whichever way it is come back
 *  to; the end is not kept. */
const places = new Map<string, Place>();
export function leaveAt(sid: string, place: Place, newest?: string) {
  // what it held is gone with the page: the line it was in, and how far under the view's top, find it again
  if (place.kind === "row" && place.line) places.set(sid, { kind: "row", line: place.line, lineOffset: place.lineOffset, offset: place.lineOffset, reading: false, newest });
  else places.delete(sid);
}
export const leftAt = (sid: string) => places.get(sid) ?? END;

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

/** Holds `node` at `offset`, with the line it is in. */
export function rowPlace(scroller: HTMLElement, node: Element | Range, offset: number, reading = false): RowPlace {
  const line = (node instanceof Range ? node.startContainer.parentElement : node)?.closest<HTMLElement>("[data-line]");
  const row = line?.firstElementChild;
  const lineOffset = row ? offset + rowOffset(scroller, row) - rowOffset(scroller, node) : offset;
  return { kind: "row", node, offset, line: line?.dataset.line, lineOffset, reading };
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
  if (row && row.getBoundingClientRect().height + place.lineOffset >= 0) return { node: row, offset: place.lineOffset };
}
