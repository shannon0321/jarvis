// The chat stays at its newest line while the reader is there; older lines that come above leave what they read where it is, and
// reaching for them loads them. Nothing jumps.
import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from "react";

/** How near the end still counts as at it, and how near the top asks for older lines. */
const AT_END = 48, NEAR_TOP = 240;
const nearEnd = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight < AT_END;

export function useFollow({ scroller, content, first, older, more, onEnd }: {
  scroller: RefObject<HTMLDivElement | null>;
  content: RefObject<HTMLDivElement | null>;
  /** The key of the first row: it changes when older ones came above. */
  first: string;
  older: () => void;
  more: boolean;
  /** The reader came to the end. */
  onEnd: () => void;
}) {
  const stick = useRef(true);
  const anchors = useRef<{ row: Element; bottom: number; adjusted?: number }[]>([]);
  const latest = useRef({ older, more, onEnd });
  useLayoutEffect(() => { latest.current = { older, more, onEnd }; });
  // An earlier row can settle after layout, and a burst below can arrive with a prepend.
  // Follow a row's bottom edge: its heading may disappear when it joins the preceding speaker.
  const align = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    if (stick.current) el.scrollTop = el.scrollHeight;
    else {
      const held = anchors.current.find(({ row }) => row.isConnected);
      if (held) {
        const shift = held.row.getBoundingClientRect().bottom + el.scrollTop - held.bottom;
        if (shift) {
          el.scrollTop += shift;
          held.adjusted = el.scrollTop;
          for (const anchor of anchors.current) anchor.bottom += shift;
        }
      }
      // Completing a live group can close or unmount the pressed row without firing a scroll.
      if (anchors.current.length && (!held || held.row.getAttribute("aria-expanded") === "false") && nearEnd(el)) {
        stick.current = true;
        anchors.current = [];
        latest.current.onEnd();
      }
    }
  }, [scroller]);
  useLayoutEffect(align);
  useEffect(() => {
    const el = scroller.current, inside = content.current;
    if (!el || !inside || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(align);
    observer.observe(el);
    observer.observe(inside);
    return () => observer.disconnect();
  }, [scroller, content, align]);
  // a chat too short to scroll shows its older lines at once
  useEffect(() => {
    const el = scroller.current;
    if (el && more && el.clientHeight && el.scrollHeight <= el.clientHeight) older();
  }, [scroller, first, more, older]);
  // An opened disclosure grows below the pressed control, including at the live edge.
  const hold = useCallback((row: Element) => {
    stick.current = false;
    anchors.current = [{ row, bottom: row.getBoundingClientRect().bottom + scroller.current!.scrollTop }];
  }, [scroller]);
  const onScroll = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    // A scroll from align is still the same read. Keep its trigger through later layout changes.
    if (anchors.current.some((anchor) => anchor.adjusted === el.scrollTop)) return;
    stick.current = nearEnd(el);
    if (stick.current) {
      anchors.current = [];
      latest.current.onEnd();
    } else {
      // A prepend can regroup private blocks or fold the first few messages.
      // Keep the visible rows in reading order so the first survivor holds the place.
      const bounds = el.getBoundingClientRect();
      anchors.current = [];
      for (const row of content.current!.children) {
        const edge = row.getBoundingClientRect();
        if (edge.top >= bounds.bottom) break;
        if (edge.bottom > bounds.top) {
          // A shared card can grow below the viewport while its history is being read.
          const mark = row.querySelector("[data-goal-heading], [data-activity-trigger]") ?? row;
          anchors.current.push({ row: mark, bottom: mark.getBoundingClientRect().bottom + el.scrollTop });
        }
      }
    }
    if (latest.current.more && el.scrollTop < NEAR_TOP) latest.current.older();
  }, [scroller, content]);
  return { onScroll, atEnd: stick, hold };
}
