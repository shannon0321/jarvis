import { defaultRangeExtractor, elementScroll, measureElement, observeElementOffset, useVirtualizer, type Rect, type Virtualizer } from "@tanstack/react-virtual";
import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";

import { RowBoundary } from "./RowBoundary";
import { rowHeights } from "./row-heights";

function DrawRow<T>({ row, index, windowed, draw }: Pick<Props<T>, "draw"> & { row: T; index: number; windowed: boolean }) {
  return draw(row, index, windowed);
}

export const WINDOW_MIN_ROWS = 24;
export type RevealAlign = "center" | "start";
type RevealRow = (id: string, align?: RevealAlign) => boolean;

export const TranscriptViewport = createContext<{
  scroller: HTMLDivElement | null;
  register: (reveal: RevealRow) => () => void;
  /** True while the chat corrects the offset itself. False only for a reader's place on a touch screen. */
  ownsScroll?: () => boolean;
  /** A window wrote a correction: that move was not the reader's. */
  corrected?: () => void;
  /** Puts the view back on the chat's place once a window has drawn or measured rows (use-chat-scroll.ts). */
  settle?: () => void;
} | null>(null);

/** How many windows this one is drawn in. A list short enough to be drawn whole is not one. */
const WindowDepth = createContext(0);

interface Props<T> {
  /** The conversation and the group these rows are of: their measured heights are kept under it (row-heights.ts). */
  scope: string;
  rows: readonly T[];
  idOf: (row: T) => string;
  estimate: (row: T) => number;
  /** `windowed`: rows mount and unmount as the reader scrolls, so nothing should play as one mounts. */
  draw: (row: T, index: number, windowed: boolean) => ReactNode;
  gap: number;
  kind: "lines" | "work";
  /** A landmark that must remain measurable even outside the overscan range. */
  pin?: string;
  target?: string;
  /** Draws every row, however many: an exchange still being written grows at its end, where a window lags a frame behind.
   *  Once this goes, the rows on screen stay the same elements and the rest leave the page. */
  whole?: boolean;
}

function measureBoxMargin(el: HTMLElement, scroller: HTMLElement): number | null {
  if (!el.isConnected || !scroller.isConnected || scroller.clientHeight === 0) return null;
  const er = el.getBoundingClientRect();
  if (er.width === 0 && er.height === 0) return null;
  return Math.max(0, Math.round(er.top - scroller.getBoundingClientRect().top + scroller.scrollTop));
}

function isOuterRowAboveViewport(el: HTMLElement | null, scroller: HTMLElement | null): boolean {
  if (!el || !scroller) return false;
  const outerRow = el.parentElement?.closest<HTMLElement>("[data-window-row]");
  if (!outerRow || !scroller.contains(outerRow)) return false;
  return outerRow.getBoundingClientRect().bottom <= scroller.getBoundingClientRect().top;
}

type Windower = Virtualizer<HTMLDivElement, HTMLElement>;

/** Where each window last saw their shared scroller. */
const seenTop = new WeakMap<Windower, number>();

function observeOffset(instance: Windower, onOffset: (offset: number, isScrolling: boolean) => void) {
  return observeElementOffset(instance, (offset, isScrolling) => {
    seenTop.set(instance, offset);
    onOffset(offset, isScrolling);
  });
}

function scrollToWithoutNoOp(
  offset: number,
  options: { adjustments?: number; behavior?: ScrollBehavior },
  instance: Windower,
) {
  const el = instance.scrollElement;
  if (!el) return;
  let dest = offset + (options.adjustments ?? 0);
  // A correction is written from the position this window last saw. The outer window, the one in it and the chat can write
  // back to back, before a scroll event reports the first: keep what the others moved.
  if (options.behavior === undefined) dest += el.scrollTop - (seenTop.get(instance) ?? el.scrollTop);
  // Skip no-op writes (including Virtualizer's attach-time _scrollToOffset(initialOffset)),
  // which otherwise cancel active wheel/touch momentum without moving the viewport.
  if (Math.abs(dest - el.scrollTop) >= 0.5) elementScroll(dest, { behavior: options.behavior }, instance);
  seenTop.set(instance, el.scrollTop);
}

/** Both levels share the chat's scroller. A measured size stays associated with the row after it unmounts. */
export function TranscriptWindow<T>({ scope, rows, idOf, estimate, draw, gap, kind, pin, target, whole }: Props<T>) {
  const viewport = useContext(TranscriptViewport);
  const depth = useContext(WindowDepth);
  const box = useRef<HTMLDivElement>(null);
  const [margin, setMargin] = useState(0);
  const marginRef = useRef(0);
  const marginReady = useRef(false);
  const [focused, setFocused] = useState<string>();
  const scroller = viewport?.scroller ?? null;
  const enabled = Boolean(scroller && !whole && rows.length > WINDOW_MIN_ROWS);
  const heights = useMemo(() => rowHeights(scope), [scope]);
  // A stretch of work grows past the limit while it is read. Its rows are on screen then, in the elements they keep, so
  // the window starts from where they are and what they measure: none is drawn again and nothing moves.
  const [windowed, setWindowed] = useState(enabled);
  const [takeover, setTakeover] = useState<Rect>();
  let scrollMargin = margin, initialRect = takeover;
  if (windowed !== enabled) {
    setWindowed(enabled);
    const flow = box.current;
    if (enabled && flow && scroller) {
      const next = measureBoxMargin(flow, scroller);
      if (next !== null) {
        // read by this pass too: the virtualizer remembers the first size it is given
        marginRef.current = scrollMargin = next;
        initialRect = { width: scroller.clientWidth, height: scroller.clientHeight };
        setMargin(next);
        setTakeover(initialRect);
        for (const [i, el] of [...flow.children].entries()) {
          if (!(el instanceof HTMLElement) || !rows[i]) continue;
          if (el.offsetHeight > 0) heights.set(idOf(rows[i]), el.offsetHeight);
          if (el.contains(document.activeElement)) setFocused(idOf(rows[i]));
        }
      }
    } else setTakeover(undefined);
  }
  const corrected = viewport?.corrected;
  const scrollToFn = useCallback<typeof scrollToWithoutNoOp>((offset, options, instance) => {
    scrollToWithoutNoOp(offset, options, instance);
    corrected?.();
  }, [corrected]);
  const getScrollElement = useCallback(() => scroller, [scroller]);
  const initialOffset = useCallback(() => scroller?.scrollTop ?? 0, [scroller]);
  const getItemKey = useCallback((i: number) => idOf(rows[i]), [idOf, rows]);
  const estimateSize = useCallback((i: number) => heights.get(idOf(rows[i])) ?? estimate(rows[i]), [heights, idOf, estimate, rows]);
  const measureRow = useCallback((el: HTMLElement, entry: ResizeObserverEntry | undefined, self: Windower) => {
    const size = measureElement(el, entry, self);
    const index = self.indexFromElement(el);
    const key = self.options.getItemKey(index);
    if (size > 0) heights.set(String(key), size);
    // The virtualizer keeps no record of a row that measures what was expected, and would take its next change, a step
    // opened in it, for a first measurement and scroll by it.
    if (!self.itemSizeCache.has(key) && self.measurementsCache[index]?.size === size) self.itemSizeCache.set(key, size);
    return size;
  }, [heights]);
  const indexes = useMemo(() => enabled ? new Map(rows.map((row, i) => [idOf(row), i])) : undefined, [enabled, rows, idOf]);
  const pinIndex = pin === undefined ? undefined : indexes?.get(pin);
  const focusIndex = focused === undefined ? undefined : indexes?.get(focused);
  const virtual = useVirtualizer({
    count: enabled ? rows.length : 0,
    enabled,
    getScrollElement,
    initialOffset,
    initialRect,
    observeElementOffset: observeOffset,
    scrollToFn,
    getItemKey,
    estimateSize,
    measureElement: measureRow,
    gap,
    scrollMargin,
    overscan: kind === "lines" ? 5 : 3,
    rangeExtractor: (range) => {
      const visible = defaultRangeExtractor(range);
      if (pinIndex !== undefined && !visible.includes(pinIndex)) visible.push(pinIndex);
      if (focusIndex !== undefined && !visible.includes(focusIndex)) visible.push(focusIndex);
      return visible.sort((a, b) => a - b);
    },
  });
  const activeScroller = enabled ? scroller : null;
  const lastScroller = useRef<HTMLDivElement | null>(null);
  if (lastScroller.current !== activeScroller) {
    lastScroller.current = activeScroller;
    // Virtualizer.cleanup() retains scrollOffset across scroller swaps and enabled true->false->true cycles
    // (e.g. ViewLayer remount or returnToTail trimming rows <= 24 then paginating back > 24);
    // seed from the active scroller before _willUpdate() attaches so it never jumps to an old offset.
    if (activeScroller) {
      virtual.scrollOffset = activeScroller.scrollTop;
      seenTop.set(virtual, activeScroller.scrollTop);
    }
  }
  virtual.shouldAdjustScrollPositionOnItemSizeChange = (item, _delta, self) => {
    if (!marginReady.current || viewport?.ownsScroll?.()) return false;
    // A touch is no reason to drop a correction. Where a write would end the gesture (iOS), the virtualizer holds it: it
    // draws the rows shifted back by it, so what is read stays put, and moves scrollTop once the momentum is over.
    // When nested inside an outer row already strictly above the viewport, let the outer window perform the single adjustment.
    if (depth > 0 && isOuterRowAboveViewport(box.current, scroller)) return false;
    const offset = self.scrollOffset ?? 0;
    const isFirstMeasure = !self.itemSizeCache.has(item.key);
    // Refresh measurements before comparing positions: during consecutive React ref callbacks in one commit
    // (`_resizeBatch === null`), TanStack updates `scrollOffset` per row without rebuilding `flat[]`, leaving
    // subsequent rows' `item.start` stale and falsely `< scrollOffset`.
    self.getOffsetForIndex(item.index, "start");
    const fresh = self.measurementsCache[item.index] ?? item;
    // First measurement compensates any row starting above the fold (including a tall segment straddling the top edge);
    // re-measurements only compensate rows strictly above so expansions and live streams never drag the viewport down.
    return isFirstMeasure ? fresh.start < offset : fresh.end <= offset;
  };

  useLayoutEffect(() => {
    const el = box.current;
    if (!enabled || !el || !scroller) {
      marginReady.current = false;
      return;
    }
    const measure = () => {
      const next = measureBoxMargin(el, scroller);
      if (next === null) return;
      marginReady.current = true;
      if (next !== marginRef.current) {
        marginRef.current = next;
        setMargin(next);
      }
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(scroller);
    observer.observe(el);
    if (el.parentElement) observer.observe(el.parentElement);
    // Siblings above this window can grow without changing the window's own size.
    const content = scroller.firstElementChild;
    if (content) observer.observe(content);
    // Track translateY changes on any enclosing outer TranscriptWindow row even when total content height is unchanged.
    const outerRows: HTMLElement[] = [];
    let cur = el.parentElement?.closest<HTMLElement>("[data-window-row]") ?? null;
    while (cur && scroller.contains(cur)) {
      outerRows.push(cur);
      cur = cur.parentElement?.closest<HTMLElement>("[data-window-row]") ?? null;
    }
    const styleObserver = outerRows.length ? new MutationObserver(measure) : null;
    for (const row of outerRows) styleObserver?.observe(row, { attributes: true, attributeFilter: ["style"] });
    const onAnimationEnd = () => measure();
    content?.addEventListener("animationend", onAnimationEnd);
    return () => {
      observer.disconnect();
      styleObserver?.disconnect();
      content?.removeEventListener("animationend", onAnimationEnd);
    };
    // depth: a list around this one became a window, whose rows are to be watched now
  }, [enabled, scroller, depth]);

  const reveal = useCallback((id: string, align: RevealAlign = "center") => {
    const at = indexes?.get(id);
    if (at === undefined || !scroller) return false;
    if (align === "start" || !box.current?.querySelector(`:scope > [data-index="${at}"]`)) {
      // Into range only. scrollToIndex would go on steering to the row for seconds, against the place the chat keeps.
      const to = virtual.getOffsetForIndex(at, align)?.[0];
      if (to !== undefined) scroller.scrollTop = to;
    }
    return true;
  }, [indexes, scroller, virtual]);
  useLayoutEffect(() => kind === "lines" && enabled ? viewport?.register(reveal) : undefined, [enabled, kind, viewport, reveal]);
  useLayoutEffect(() => {
    if (target) reveal(target);
  }, [reveal, target]);
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  // Its rows were just placed. A list drawn whole is laid out by the browser, and the chat sees that resize. After the
  // registration above: the chat may ask this window for the row it keeps, which a page that landed pushed out of it.
  useLayoutEffect(() => {
    if (!enabled || !scroller || !viewport?.settle) return;
    viewport.settle();
    const top = scroller.scrollTop;
    if (Math.abs(top - (virtual.scrollOffset ?? top)) < 1) return;
    // The view moved, and the scroll event that says so comes a frame later: draw the rows of the new place before the
    // paint. This ends once the rows around the place are measured, for then settling moves nothing.
    virtual.scrollOffset = top;
    seenTop.set(virtual, top);
    redraw();
  });

  const renderRow = (row: T, index: number) => (
    <RowBoundary key={idOf(row)} row={row}><DrawRow row={row} index={index} windowed={enabled} draw={draw} /></RowBoundary>
  );
  // Work is drawn in the same elements whether it is windowed or not: only their placement changes at the limit.
  if (!enabled && (kind === "lines" || !viewport)) return <>{rows.map(renderRow)}</>;
  return (
    <WindowDepth.Provider value={enabled ? depth + 1 : depth}>
      <div
        ref={box}
        data-transcript-window={enabled ? kind : undefined}
        className={enabled ? "relative min-w-0" : "flex min-w-0 flex-col"}
        style={enabled ? { height: virtual.getTotalSize() } : { gap }}
        // Only in a window: a list drawn whole has nothing to keep, and an update that changes nothing waits in React's
        // queue, to undo what the takeover above set.
        onFocusCapture={!enabled ? undefined : (event) => {
          let row = (event.target as HTMLElement).closest<HTMLElement>("[data-window-row]");
          while (row && row.parentElement !== box.current) row = row.parentElement?.closest<HTMLElement>("[data-window-row]") ?? null;
          setFocused(row?.dataset.windowRow);
        }}
        onBlurCapture={!enabled ? undefined : (event) => {
          if (!event.currentTarget.contains(event.relatedTarget)) setFocused(undefined);
        }}
      >
        {!enabled ? rows.map((row, index) => (
          <div key={idOf(row)} className="min-w-0 empty:hidden">{renderRow(row, index)}</div>
        )) : virtual.getVirtualItems().map((item) => (
          <div
            key={item.key}
            ref={virtual.measureElement}
            data-index={item.index}
            data-window-row={item.key}
            className="absolute left-0 top-0 w-full"
            style={{ transform: `translateY(${item.start - scrollMargin}px)` }}
          >
            {renderRow(rows[item.index], item.index)}
          </div>
        ))}
      </div>
    </WindowDepth.Provider>
  );
}
