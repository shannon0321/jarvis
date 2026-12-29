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
  const was = useRef<{ first: string; height: number; top: number }>(undefined);
  const latest = useRef({ older, more, onEnd });
  useLayoutEffect(() => { latest.current = { older, more, onEnd }; });
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (stick.current) el.scrollTop = el.scrollHeight;
    else if (was.current) {
      if (was.current.first !== first) el.scrollTop += el.scrollHeight - was.current.height;
      // something came above the lines (a group's strip, the away line): what is read stays where it is on screen
      el.scrollTop += el.offsetTop - was.current.top;
    }
    was.current = { first, height: el.scrollHeight, top: el.offsetTop };
  });
  // what grows after it is drawn (a picture, work that opens) keeps the end in sight
  useEffect(() => {
    const el = scroller.current, inside = content.current;
    if (!el || !inside || typeof ResizeObserver === "undefined") return;
    let frame = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => { if (stick.current) el.scrollTop = el.scrollHeight; });
    });
    observer.observe(el);
    observer.observe(inside);
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, [scroller, content]);
  // a chat too short to scroll shows its older lines at once
  useEffect(() => {
    const el = scroller.current;
    if (el && more && el.clientHeight && el.scrollHeight <= el.clientHeight) older();
  }, [scroller, first, more, older]);
  const onScroll = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < AT_END;
    if (stick.current) latest.current.onEnd();
    if (latest.current.more && el.scrollTop < NEAR_TOP) latest.current.older();
  }, [scroller]);
  return { onScroll, atEnd: stick };
}
