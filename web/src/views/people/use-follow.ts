// The chat stays at its newest line while the reader is there; older lines that come above leave what they read where it is, and
// reaching for them loads them. Nothing jumps.
import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from "react";

/** How near the end still counts as at it, and how near the top asks for older lines. */
const AT_END = 48, NEAR_TOP = 240;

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
  const anchor = useRef<{ row: Element; bottom: number }>(undefined);
  const latest = useRef({ older, more, onEnd });
  useLayoutEffect(() => { latest.current = { older, more, onEnd }; });
  // An earlier row can settle after layout, and a burst below can arrive with a prepend.
  // Follow a row's bottom edge: its heading may disappear when it joins the preceding speaker.
  const align = useCallback(() => {
    const el = scroller.current, held = anchor.current;
    if (!el) return;
    if (stick.current) el.scrollTop = el.scrollHeight;
    else if (held?.row.isConnected) {
      const bottom = held.row.getBoundingClientRect().bottom + el.scrollTop;
      el.scrollTop += bottom - held.bottom;
      held.bottom = bottom;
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
  const onScroll = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < AT_END;
    if (stick.current) {
      anchor.current = undefined;
      latest.current.onEnd();
    } else if (el.scrollTop < NEAR_TOP || !anchor.current?.row.isConnected) {
      // Private blocks regroup when earlier history arrives. Use a public row that keeps its identity.
      const row = content.current?.querySelector(":scope > :is([data-line], [data-ask], [data-note])");
      if (row) anchor.current = { row, bottom: row.getBoundingClientRect().bottom + el.scrollTop };
    }
    if (latest.current.more && el.scrollTop < NEAR_TOP) latest.current.older();
  }, [scroller, content]);
  return { onScroll, atEnd: stick };
}
