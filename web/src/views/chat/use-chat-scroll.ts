import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

import { SEARCH_PAGES } from "../../lib/chat-search";
import { NO_HOVER, useMedia } from "../../lib/viewport";
import { scrollBehavior } from "../../ui/stream/motion";
import { useLanding } from "../cockpit/pull-out";
import { GIVE_UP_MS } from "./chat-line-element";
import { END, endGap, leaveAt, leftAt, locatePlace, readingPlace, rowOffset, rowPlace, type Place, type RowPlace } from "./chat-scroll-place";
import { glide } from "./glide";
import type { RevealAlign } from "./transcript-window";
import { useChatDisclosureScroll } from "./use-chat-disclosure-scroll";
import { useChatScrollIntent } from "./use-chat-scroll-intent";
import { useChatScrollbar } from "./useChatScrollbar";
import type { Stitched } from "./useEarlierStretches";
import type { Transcript } from "./useTranscript";

type ScrollOptions = {
  /** The conversation, when it has the page: its place is kept while another page has the middle, and through a reload. */
  sid?: string;
  /** Skip restoring a previously saved reading place when opening directly to a message jump (`?at=` / `peekJump`). */
  skipRestore?: boolean;
  isMain: boolean;
  tr: Transcript;
  earlier: Stitched;
  pending: readonly object[];
  outbox: readonly object[];
  interactionCount: number;
  revealLoadedInputs: () => void;
  setHistoryWindow: React.Dispatch<React.SetStateAction<number>>;
};

const EARLIER_EDGE = 300;

/**
 * Owns the chat's scroll position. The chat keeps one place still, its end or a row, and `settle` puts the view back on
 * it after anything changed the layout: a page, a measured row, a fold, a resize. Only the reader's own scrolling and an
 * explicit jump change the place. One mount is one conversation.
 */
export function useChatScroll({
  sid, skipRestore, isMain, tr, earlier, pending, outbox, interactionCount, revealLoadedInputs, setHistoryWindow,
}: ScrollOptions) {
  const scroller = useRef<HTMLDivElement>(null);
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const [measured, setMeasured] = useState(false);
  const [opened] = useState(() => sid && !skipRestore ? leftAt(sid) : END);
  const place = useRef<Place>(opened);
  const [away, setAway] = useState(opened.kind === "row");
  const [newSince, setNewSince] = useState(false);
  /** The offset last written or seen. The view being anywhere else is the reader's doing. */
  const lastTop = useRef(0);
  const stopGlide = useRef<(() => void) | null>(null);
  const setFollowing = useRef(tr.setFollowing);
  setFollowing.current = tr.setFollowing;

  const windows = useRef(new Set<(id: string, align?: RevealAlign) => boolean>());
  const register = useCallback((reveal: (id: string, align?: RevealAlign) => boolean) => {
    windows.current.add(reveal);
    return () => { windows.current.delete(reveal); };
  }, []);
  const mountLine = useCallback((lineId: string | undefined, align?: RevealAlign) => {
    if (lineId) for (const reveal of windows.current) if (reveal(lineId, align)) return true;
    return false;
  }, []);

  const isFollowing = useCallback(() => place.current.kind === "end", []);
  /** Keeps `next`, given for the view as it is now. */
  const keep = useCallback((next: Place) => {
    place.current = next;
    if (scroller.current) lastTop.current = scroller.current.scrollTop;
  }, []);
  const intent = useChatScrollIntent(scrollEl, (canLeaveEnd) => {
    if (isFollowing() && canLeaveEnd()) follow(false);
    askEarlier();
  }, tr.hasLater ? askLater : undefined);
  function askLater() {
    if (!tr.hasLater || tr.loadingLater) return;
    intent.reset();
    void tr.loadLater?.();
  }
  function askEarlier() {
    const el = scroller.current;
    if (!el || !intent.wantsEarlier() || el.scrollTop >= EARLIER_EDGE || !earlier.hasMore ||
        earlier.loadingEarlier || (tr.loading && !tr.items.length)) return;
    intent.reset();
    follow(false);
    revealLoadedInputs();
    void earlier.loadEarlier({ continueCollapsed: true });
  }

  const follow = useCallback((on: boolean) => {
    if (on) {
      if (!isFollowing()) setHistoryWindow((epoch) => epoch + 1);
      keep(END);
      intent.reset();
      setNewSince(false);
    } else if (isFollowing() && scroller.current) keep(readingPlace(scroller.current));
    setFollowing.current?.(on);
    setAway(!on);
  }, [isFollowing, intent, keep, setHistoryWindow]);

  const historyId = tr.history ?? "";
  const replaceEpoch = tr.replaceEpoch ?? 0;
  const version = useRef({ historyId, replaceEpoch });
  /** The history this render draws is another one: what was read may not be in it. */
  const replaced = useRef(false);
  if (version.current.historyId !== historyId || version.current.replaceEpoch !== replaceEpoch) {
    replaced.current ||= version.current.replaceEpoch !== replaceEpoch || Boolean(version.current.historyId && historyId);
    version.current = { historyId, replaceEpoch };
  }
  /** The place a window was asked to draw. Once for each update of the transcript: asking again for a row that its
   *  window leaves out at the right offset would send the view back and forth. */
  const sought = useRef<RowPlace | null>(null);
  const settle = useCallback(() => {
    const el = scroller.current;
    const held = place.current;
    // a glide aims at the place itself, frame by frame
    if (!el || stopGlide.current) return;
    if (held.kind === "row") {
      if (!el.clientHeight) return; // another view covers the chat: nothing to measure
      // Something else moved the view, ahead of its scroll event. At the very end it was only content going.
      if (el.scrollTop !== lastTop.current && !(el.scrollTop < lastTop.current && endGap(el) <= 1)) return keep(readingPlace(el));
      const at = locatePlace(el, held);
      if (at) {
        const wasUnbound = !held.node;
        held.node = at.node;
        held.offset = at.offset;
        const shift = rowOffset(el, at.node) - at.offset;
        if (Math.abs(shift) >= 0.5) el.scrollTop += shift;
        const inside = at.node instanceof Range ? at.node.startContainer.parentElement : at.node;
        const row = inside?.closest<HTMLElement>("[data-line]")?.firstElementChild;
        if (row) held.lineOffset = at.node === row ? at.offset : at.offset + rowOffset(el, row) - rowOffset(el, at.node);
        if (wasUnbound) held.part = rowPlace(el, at.node, at.offset, held.reading).part;
      } else if (sought.current !== held) {
        if (mountLine(held.line, "start")) sought.current = held; // its window draws it, then settles again
        else if (held.node && replaced.current) follow(true);
        else if (held.node || !held.line) keep(readingPlace(el)); // gone, or nothing was drawn: keep what is there now
      }
    }
    if (isFollowing()) el.scrollTop = el.scrollHeight;
    lastTop.current = el.scrollTop;
  }, [mountLine, isFollowing, follow, keep]);

  const halt = useCallback(() => {
    stopGlide.current?.();
    stopGlide.current = null;
  }, []);
  /** Goes to `next` and keeps it, smoothly unless motion is reduced. */
  const travel = useCallback((next: Place) => {
    halt();
    keep(next);
    const el = scroller.current;
    if (!el) return;
    if (scrollBehavior() === "auto") return settle();
    const aim = () => {
      const held = place.current;
      if (held.kind === "end") return el.scrollHeight - el.clientHeight;
      const at = locatePlace(el, held);
      return at ? el.scrollTop + rowOffset(el, at.node) - at.offset : el.scrollTop;
    };
    stopGlide.current = glide(el, aim, () => {
      stopGlide.current = null;
      settle();
    });
  }, [halt, keep, settle]);
  useLayoutEffect(() => halt, [halt]);

  /** Keeps `row` where it is now, without saying the reader left the end. Returns whether it is still what is kept. */
  const hold = useCallback((row: Element) => {
    const el = scroller.current;
    if (!el) return () => false;
    halt();
    const held = rowPlace(el, row, rowOffset(el, row));
    keep(held);
    setFollowing.current?.(false);
    return () => place.current === held;
  }, [halt, keep]);
  /** A gesture of the reader's ends a jump under way. What it held is theirs to scroll from. */
  const release = useCallback(() => {
    const el = scroller.current;
    const gliding = stopGlide.current !== null;
    halt();
    if (!el || place.current.kind === "end") return;
    if (gliding) keep(readingPlace(el));
    else place.current = { ...place.current, reading: true };
  }, [halt, keep]);
  useChatDisclosureScroll(scrollEl, { isFollowing, hold, follow, release });

  const scrollRef = useCallback((el: HTMLDivElement | null) => {
    if (scroller.current !== el) halt();
    scroller.current = el;
    setScrollEl(el);
  }, [halt]);
  useChatScrollbar(scrollEl);

  // Writing the offset ends a fling on a touch screen. A place the reader scrolled to is therefore corrected by the
  // windows there, which hold a correction until the gesture is over (transcript-window.tsx). Everywhere else, and for a
  // place that was asked for, `settle` is the one writer.
  const touch = useRef(false);
  touch.current = useMedia(NO_HOVER);
  const ownsScroll = useCallback(() => !touch.current || stopGlide.current !== null ||
    place.current.kind === "end" || !place.current.reading, []);
  const corrected = useCallback(() => { if (scroller.current) lastTop.current = scroller.current.scrollTop; }, []);
  const viewport = useMemo(() => ({ scroller: scrollEl, register, ownsScroll, corrected, settle }), [scrollEl, register, ownsScroll, corrected, settle]);

  useEffect(() => {
    const content = scrollEl?.firstElementChild;
    if (!scrollEl || !content) return;
    if (scrollEl.clientHeight > 0) setMeasured(true);
    const sizes = new ResizeObserver(() => {
      if (scrollEl.clientHeight > 0) setMeasured(true);
      if (ownsScroll()) settle();
    });
    sizes.observe(content);
    sizes.observe(scrollEl);
    return () => sizes.disconnect();
  }, [scrollEl, ownsScroll, settle]);

  useEffect(() => setFollowing.current?.(opened.kind === "end"), [opened]);

  // Back at a place further up than the page kept of the conversation: read back to it, SEARCH_PAGES pages at most. A line that
  // has not come while nothing is on its way is not in the conversation any more: the chat goes to its end.
  const { hasMore, loadingEarlier, loadEarlier } = earlier;
  const readBack = useRef(0);
  useEffect(() => {
    if (opened.kind === "end" || !tr.firstRead || loadingEarlier || !measured || !scroller.current?.clientHeight) return;
    const missing = () => place.current === opened && !opened.node;
    if (!missing()) return;
    if (sought.current !== opened && tr.authoritative && hasMore && readBack.current < SEARCH_PAGES) {
      readBack.current++;
      void loadEarlier({ continueCollapsed: true });
    }
    const late = window.setTimeout(() => {
      if (!missing() || !scroller.current?.clientHeight) return;
      follow(true);
      settle();
    }, GIVE_UP_MS * 2);
    return () => clearTimeout(late);
  }, [opened, measured, tr.firstRead, tr.authoritative, hasMore, loadingEarlier, loadEarlier, follow, settle]);

  const lastId = (tr.latestItems ?? tr.items).at(-1)?.id;
  /** The newest message the reader was told of. */
  const newest = useRef(opened.kind === "row" ? opened.newest : undefined);
  useEffect(() => {
    if (!lastId || lastId === newest.current) return;
    newest.current = lastId;
    if (!isFollowing()) setNewSince(true);
  }, [lastId, isFollowing]);
  const unread = useRef(false);
  unread.current = newSince;
  useLayoutEffect(() => {
    if (!sid) return;
    const leave = () => leaveAt(sid, place.current, unread.current ? undefined : newest.current);
    // The page can be loaded again by itself, and one out of sight can go without another word.
    const hidden = () => { if (document.visibilityState === "hidden") leave(); };
    addEventListener("pagehide", leave);
    document.addEventListener("visibilitychange", hidden);
    return () => {
      removeEventListener("pagehide", leave);
      document.removeEventListener("visibilitychange", hidden);
      leave();
    };
  }, [sid]);

  // Words sent from a task's window land at the end. From further up the chat glides there, over one screen at most, so
  // it is there before they are. Ahead of the effect that settles on what was sent.
  const landing = useLanding();
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!isMain || !landing || !el || isFollowing()) return;
    follow(true);
    el.scrollTop = Math.max(el.scrollTop, el.scrollHeight - 2 * el.clientHeight);
    travel(END);
  }, [isMain, landing, isFollowing, follow, travel]);

  useLayoutEffect(() => {
    sought.current = null;
    settle();
    replaced.current = false;
  }, [tr.items, earlier.stretches, pending, outbox, interactionCount, historyId, replaceEpoch, settle]);

  const onScroll = () => {
    const el = scroller.current;
    if (!el) return;
    const delta = el.scrollTop - lastTop.current;
    lastTop.current = el.scrollTop;
    if (stopGlide.current) return;
    const { leaves, follows } = intent.scroll(el, delta, !isFollowing());
    if (leaves && isFollowing()) follow(false);
    // A view about one screen long is at its top and its end at once. While an older page is on its way there, a small
    // move down is not a return to the end: following again would cancel the read, and the next move up start it over.
    if (follows && !(el.scrollTop < EARLIER_EDGE && earlier.loadingEarlier)) {
      if (tr.hasLater) askLater();
      else follow(true);
    }
    if (delta && !isFollowing()) keep(readingPlace(el));
    if (delta < 0) askEarlier();
  };

  const toEnd = () => {
    follow(true);
    travel(END);
  };
  const beginJump = useCallback(() => {
    halt();
    intent.reset();
    if (opened.kind === "row" && place.current === opened && !opened.node) {
      keep(scroller.current ? readingPlace(scroller.current) : { kind: "row", offset: 0, lineOffset: 0, reading: false });
    }
    follow(false);
  }, [halt, intent, opened, keep, follow]);
  /** Keeps `row` where it is on screen now: something else has just brought it into view. */
  const land = useCallback((row: Element) => {
    follow(false);
    hold(row);
    settle();
  }, [follow, hold, settle]);
  const landRow = useCallback((row: HTMLElement | Range, topOffset: number) => {
    const el = scroller.current;
    if (!el) return;
    beginJump();
    travel(rowPlace(el, row, -topOffset));
  }, [beginJump, travel]);
  const landInput = useCallback((row: HTMLElement) => {
    landRow(row, -12);
    row.tabIndex = -1;
    row.focus({ preventScroll: true });
  }, [landRow]);
  /** The view's place now, to come back to with `goBack`. */
  const here = useCallback((): Place => {
    const el = scroller.current;
    return el && place.current.kind === "row" ? readingPlace(el) : place.current;
  }, []);
  /** Goes back to a place `here` gave. False: what was there is no longer in the chat. */
  const goBack = (to: Place) => {
    const el = scroller.current;
    if (!el) return true;
    if (to.kind === "end") {
      toEnd();
      return true;
    }
    beginJump();
    keep({ ...to, reading: false });
    settle();
    return Boolean(locatePlace(el, to)) || sought.current === place.current;
  };

  return {
    scroller, scrollEl, scrollRef, onScroll, viewport, mountLine, isFollowing, away, newSince,
    follow, toEnd, land, landRow, landInput, beginJump, here, goBack,
  };
}
