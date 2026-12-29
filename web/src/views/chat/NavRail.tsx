// A transient user-input navigator at the chat's right edge. Only this small component updates while scrolling;
// cached content offsets are rebuilt on transcript/layout changes, never once per tick on a scroll frame.
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { activeNavRailOffset, navRailMark, NAV_RAIL_MIN_HEIGHT, planNavRailTicks, type NavRailTick } from "../../lib/nav-rail";
import { PHONE, useFinePointer, useMedia } from "../../lib/viewport";
import { NAV_RAIL_METRICS as M } from "../../lib/nav-rail-metrics";
import { cx } from "../../ui/atoms";
import { t } from "../../i18n";
import { chatContent, chatLineBody, mountedChatLines } from "./chat-line-element";

/** Throttle observer-driven re-measurements so streaming DOM growth does not force full layout every frame. */
export const NAV_RAIL_OBSERVER_MS = 250;

function labelOf(tick: NavRailTick): string {
  if (tick.boundaryOnly && tick.segmentStart) return t("chat-navrail.segment", { number: tick.segmentStart });
  return tick.preview || (tick.imageOnly ? t("chat-navrail.image") : tick.attachmentsOnly ? t("chat-navrail.attachments", { count: tick.attachmentsOnly }) : "");
}

const ownerOf = (tick: NavRailTick) => tick.lineId ?? (tick.seq === undefined ? tick.id : undefined);

function isTrackedLine(node: Node, trackedIds: ReadonlyMap<string, number[]>): boolean {
  return node instanceof HTMLElement && node.dataset.line !== undefined && trackedIds.has(node.dataset.line);
}

function isAfter(lastLine: HTMLElement, node: Node, parent: Element): boolean {
  if (node.parentNode !== parent) return false;
  const pos = lastLine.compareDocumentPosition(node);
  return (pos & Node.DOCUMENT_POSITION_DISCONNECTED) === 0 && (pos & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
}

/** True when every mutation is strictly inside the last measured tick's body or in untracked tail siblings after it
 *  (including streaming assistant `[data-line]` replies below the last user tick), so no tracked tick offset can shift. */
function isTailOnlyMutation(
  records: MutationRecord[],
  parent: Element,
  lastLine: HTMLElement | null,
  trackedIds: ReadonlyMap<string, number[]>,
): boolean {
  if (!lastLine || lastLine.parentElement !== parent) return false;
  for (const record of records) {
    if (record.target === parent) {
      for (const node of record.addedNodes) if (isTrackedLine(node, trackedIds)) return false;
      for (const node of record.removedNodes) if (isTrackedLine(node, trackedIds)) return false;
      const prev = record.previousSibling;
      if (!prev) return false;
      if (prev !== lastLine && !isAfter(lastLine, prev, parent)) return false;
      continue;
    }
    let child: Node | null = record.target;
    while (child && child.parentNode !== parent) child = child.parentNode;
    if (!child) return false;
    if (child === lastLine) {
      // Replacing the line wrapper's direct child swaps the measured row element itself.
      if (record.target === lastLine) return false;
      continue;
    }
    if (isTrackedLine(child, trackedIds)) return false;
    if (!isAfter(lastLine, child, parent)) return false;
  }
  return true;
}

export function NavRail({ ticks, total, scroller, onJump, reset }: {
  ticks: NavRailTick[];
  total?: number;
  scroller: HTMLDivElement | null;
  onJump: (id: string) => void | Promise<void>;
  reset: string;
}) {
  // a mouse on a wider screen: a phone's margin has no room for the ticks, which stood beside the replies' words there
  const fine = useFinePointer(), phone = useMedia(PHONE);
  const shows = fine && !phone;
  const [height, setHeight] = useState(0);
  const [right, setRight] = useState(0);
  const [width, setWidth] = useState<number>(M.width);
  const [visible, setVisible] = useState(false);
  const [active, setActive] = useState<string | null>(null);
  const [pending, setPending] = useState<string | null>(null);
  const [preview, setPreview] = useState<string | null>(null);
  const [windowCenter, setWindowCenter] = useState<string | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const rail = useRef<HTMLElement>(null);
  const card = useRef<HTMLButtonElement>(null);
  const frame = useRef(0);
  const idleTimer = useRef(0);
  const jumpRun = useRef(0);
  const hovered = useRef(false);
  const byHand = useRef(false);
  const focused = useRef(false);
  const drag = useRef<{ pointer: number; ids: string[]; pitch: number; top: number } | null>(null);
  const selected = useRef<string | null>(null);
  const previewOrigin = useRef<"pointer" | "keyboard" | "drag" | null>(null);
  const suppressClick = useRef(false);
  const list = useRef(ticks);
  list.current = ticks;
  const indexesByRow = useMemo(() => {
    const indexes = new Map<string, number[]>();
    ticks.forEach((tick, index) => {
      const id = ownerOf(tick);
      if (!id) return;
      const owners = indexes.get(id);
      if (owners) owners.push(index);
      else indexes.set(id, [index]);
    });
    return indexes;
  }, [ticks]);
  const trackedIds = useRef(indexesByRow);
  trackedIds.current = indexesByRow;
  const dirty = useRef(true);
  const checkResize = useRef(false);
  const pendingObserver = useRef<"mutation" | "height" | null>(null);
  const lastContentWidth = useRef<number | null>(null);
  const lastTick = useRef<{ id: string; line: HTMLElement; row: HTMLElement; top: number } | null>(null);
  const observerTimer = useRef(0);
  const lastObserverRun = useRef(-Infinity);
  const offsets = useRef<{ index: number; top: number }[]>([]);
  const previewId = useId();

  const wake = useCallback(() => {
    setVisible(true);
    clearTimeout(idleTimer.current);
    idleTimer.current = window.setTimeout(() => {
      idleTimer.current = 0;
      if (hovered.current || focused.current || drag.current) return;
      setVisible(false);
      setPreview(null);
      previewOrigin.current = null;
      setWindowCenter(null);
    }, M.idleMs);
  }, []);

  const measure = useCallback(() => {
    frame.current = 0;
    if (!scroller || !shows || !list.current.length) return;
    if (!dirty.current && checkResize.current) {
      checkResize.current = false;
      const tail = lastTick.current;
      const last = list.current[list.current.length - 1];
      const lastId = ownerOf(last);
      const content = chatContent(scroller);
      if (
        !tail || tail.id !== lastId || tail.line.parentElement !== content || tail.line.firstElementChild !== tail.row
        || Math.abs((tail.row.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop) - tail.top) >= 0.5
      ) {
        dirty.current = true;
      }
    }
    if (dirty.current) {
      dirty.current = false;
      checkResize.current = false;
      pendingObserver.current = null;
      if (observerTimer.current) {
        clearTimeout(observerTimer.current);
        observerTimer.current = 0;
      }
      setHeight(Math.max(0, scroller.clientHeight - M.padding * 2));
      const content = chatContent(scroller);
      lastContentWidth.current = content.clientWidth;
      // The grip is positioned relative to a box the width of the text. Use the wider strip beside it.
      const scrollbar = (scroller.offsetWidth - scroller.clientWidth) / 2;
      const margin = (scroller.clientWidth - content.clientWidth) / 2;
      const grip = scroller.closest(".chat-layout")?.querySelector<HTMLElement>("[data-chat-edges] > :last-child");
      const inside = grip ? grip.offsetLeft - content.clientWidth : 0;
      const outside = margin - inside - (grip?.offsetWidth ?? 0);
      const gap = Math.min(M.edgeGap, Math.max(M.endInset, outside - M.width - M.endInset));
      const tight = inside > outside - gap;
      setRight(scrollbar + (tight ? margin - inside : gap));
      setWidth(Math.min(M.width, (tight ? inside : outside - gap) - M.endInset));
      const top = scroller.getBoundingClientRect().top;
      const scrollTop = scroller.scrollTop;
      let nextLast: { id: string; line: HTMLElement; row: HTMLElement; top: number } | null = null;
      const last = list.current[list.current.length - 1];
      const lastId = ownerOf(last);
      offsets.current = mountedChatLines(content).flatMap((line) => {
        const id = line.dataset.line!;
        const indexes = trackedIds.current.get(id);
        const row = chatLineBody(line);
        if (!indexes || !row) return [];
        const offsetTop = row.getBoundingClientRect().top - top + scrollTop;
        if (id === lastId) nextLast = { id, line, row, top: offsetTop };
        return indexes.map((index) => ({ index, top: offsetTop }));
      }).sort((a, b) => a.top - b.top || a.index - b.index);
      lastTick.current = nextLast;
    }
    const index = activeNavRailOffset(offsets.current, scroller.scrollTop + M.activeOffset);
    setActive(index === null ? null : list.current[index]?.id ?? null);
  }, [scroller, shows]);

  const schedule = useCallback(() => {
    if (!frame.current) frame.current = requestAnimationFrame(measure);
  }, [measure]);

  // Release the old scroller's frame before layout schedules a measurement for its replacement.
  useLayoutEffect(() => () => {
    if (frame.current) cancelAnimationFrame(frame.current);
    frame.current = 0;
  }, [schedule]);

  useLayoutEffect(() => {
    dirty.current = true;
    schedule();
  }, [ticks, schedule]);

  const hasTicks = ticks.length > 0;
  useEffect(() => {
    if (!scroller || !shows || !hasTicks) return;
    const content = scroller.querySelector<HTMLElement>("[data-chat-content]") ?? scroller.firstElementChild;
    const parent = chatContent(scroller);
    const runObserver = () => {
      const pending = pendingObserver.current;
      pendingObserver.current = null;
      if (!pending) return;
      lastObserverRun.current = performance.now();
      if (pending === "mutation") dirty.current = true;
      else checkResize.current = true;
      schedule();
    };
    const armObserver = (immediate: boolean) => {
      const elapsed = performance.now() - lastObserverRun.current;
      if (immediate && elapsed >= NAV_RAIL_OBSERVER_MS) {
        if (observerTimer.current) {
          clearTimeout(observerTimer.current);
          observerTimer.current = 0;
        }
        runObserver();
        return;
      }
      if (observerTimer.current) return;
      const wait = immediate ? Math.max(0, NAV_RAIL_OBSERVER_MS - elapsed) : NAV_RAIL_OBSERVER_MS;
      observerTimer.current = window.setTimeout(() => {
        observerTimer.current = 0;
        runObserver();
      }, wait);
    };
    const onResize: ResizeObserverCallback = (entries) => {
      let structural = !entries.length;
      for (const entry of entries) {
        if (entry.target === scroller) {
          structural = true;
          break;
        }
        if (entry.target === content) {
          const width = entry.contentRect?.width;
          if (width === undefined || lastContentWidth.current === null || Math.abs(width - lastContentWidth.current) >= 0.5) {
            structural = true;
            break;
          }
        }
      }
      if (structural) {
        dirty.current = true;
        schedule();
        return;
      }
      if (pendingObserver.current !== "mutation") pendingObserver.current = "height";
      armObserver(false);
    };
    const onMutation: MutationCallback = (records) => {
      if (isTailOnlyMutation(records, parent, lastTick.current?.line ?? null, trackedIds.current)) return;
      pendingObserver.current = "mutation";
      armObserver(true);
    };
    // a chat scrolls itself as it loads and as it follows new words: it takes the reader's own hand to show the rail
    const hand = () => { byHand.current = true; };
    const HAND = ["wheel", "pointerdown", "keydown"] as const;
    for (const event of HAND) scroller.addEventListener(event, hand, { passive: true });
    const scroll = () => { if (byHand.current) wake(); schedule(); };
    scroller.addEventListener("scroll", scroll, { passive: true });
    const resize = new ResizeObserver(onResize);
    resize.observe(scroller);
    if (content) resize.observe(content);
    // Disclosure and equal-height replacements can change anchors without changing the outer content height.
    const mutations = new MutationObserver(onMutation);
    if (content) mutations.observe(content, { childList: true, subtree: true });
    return () => {
      scroller.removeEventListener("scroll", scroll);
      for (const event of HAND) scroller.removeEventListener(event, hand);
      lastContentWidth.current = null;
      lastTick.current = null;
      checkResize.current = false;
      pendingObserver.current = null;
      resize.disconnect();
      mutations.disconnect();
      clearTimeout(observerTimer.current);
      observerTimer.current = 0;
    };
  }, [scroller, shows, hasTicks, schedule, wake]);

  useLayoutEffect(() => {
    hovered.current = focused.current = byHand.current = false;
    drag.current = null;
    selected.current = null;
    previewOrigin.current = null;
    suppressClick.current = false;
    clearTimeout(idleTimer.current);
    jumpRun.current++;
    setActive(null);
    setPending(null);
    setPreview(null);
    setWindowCenter(null);
    setAnnouncement("");
    setVisible(false);
    setHeight(0);
    lastTick.current = null;
    checkResize.current = false;
    dirty.current = true;
    schedule();
  }, [reset, shows, schedule]);

  useEffect(() => () => {
    clearTimeout(idleTimer.current);
    clearTimeout(observerTimer.current);
    observerTimer.current = 0;
    jumpRun.current++;
  }, []);

  const indexOf = (id: string | null) => id === null ? -1 : ticks.findIndex((tick) => tick.id === id);
  const marked = pending ?? active;
  const center = indexOf(windowCenter ?? marked);
  const plan = planNavRailTicks(ticks.length, height, center < 0 ? ticks.length - 1 : center);
  const shown = ticks.slice(plan.start, plan.start + plan.count);
  const previewTick = ticks.find((tick) => tick.id === preview && (tick.preview || tick.attachmentsOnly || tick.segmentStart));
  const currentIndex = indexOf(marked);
  const focusedMark = preview ?? pending;
  const previewIndex = indexOf(focusedMark);

  useLayoutEffect(() => {
    if (!card.current || !rail.current || !previewTick) return;
    const i = ticks.findIndex((tick) => tick.id === previewTick.id);
    const y = M.padding + (height - plan.count * plan.pitch) / 2 + (i - plan.start + 0.5) * plan.pitch;
    card.current.style.top = `${Math.max(0, Math.min(y - card.current.offsetHeight / 2, height + M.padding * 2 - card.current.offsetHeight))}px`;
  }, [previewTick, ticks, height, plan.start, plan.count, plan.pitch]);

  const dismissPreview = () => {
    previewOrigin.current = null;
    selected.current = null;
    setPreview(null);
  };
  const pick = (id: string, origin: "pointer" | "keyboard" | "drag" = "pointer") => {
    previewOrigin.current = origin;
    selected.current = id;
    setPreview(id);
    wake();
  };
  const jump = async (id: string) => {
    if (!list.current.some((tick) => tick.id === id)) return;
    const run = ++jumpRun.current;
    setPending(id);
    wake();
    const result = onJump(id);
    if (!result) {
      setPending(null);
      return;
    }
    try {
      await result;
    } finally {
      if (run === jumpRun.current) setPending(null);
    }
  };
  const pickY = (y: number) => {
    const bounds = drag.current;
    if (!bounds?.ids.length) return;
    const i = Math.max(0, Math.min(bounds.ids.length - 1, Math.floor((y - bounds.top) / bounds.pitch)));
    const id = bounds.ids[i];
    if (list.current.some((tick) => tick.id === id)) pick(id, "drag");
  };

  const navTotal = total ?? ticks.filter((tick) => !tick.boundaryOnly).length;
  // one message alone has nowhere to go
  if (!shows || Math.max(navTotal, ticks.length) < 2 || height < NAV_RAIL_MIN_HEIGHT) return null;

  return (
    <nav
      ref={rail}
      aria-label={t("chat-navrail.rail")}
      aria-description={t("chat-navrail.keys")}
      aria-describedby={previewTick ? previewId : undefined}
      data-nav-rail
      data-nav-total={navTotal}
      data-nav-source={total === undefined ? "loaded" : "server"}
      data-visible={visible}
      tabIndex={0}
      className={cx("absolute inset-y-0 z-10 flex flex-col justify-center py-6 transition-opacity duration-200 motion-reduce:transition-none", visible || pending ? "opacity-100" : "opacity-0")}
      style={{ right, width }}
      onMouseEnter={() => {
        hovered.current = true;
        if (!drag.current) setWindowCenter(preview ?? active);
        wake();
      }}
      onMouseLeave={() => {
        hovered.current = false;
        if (!drag.current) {
          if (previewOrigin.current === "pointer") dismissPreview();
          wake(); // Only the rail lingers; the hover card has already gone.
        }
      }}
      onFocus={() => {
        focused.current = true;
        if (preview === null && !drag.current) pick(active ?? ticks[0].id, "keyboard");
        else wake();
      }}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          focused.current = false;
          if (!drag.current) {
            if (hovered.current) previewOrigin.current = "pointer";
            else dismissPreview();
          }
          wake();
        }
      }}
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing || e.altKey || e.ctrlKey || e.metaKey) return;
        const old = indexOf(preview ?? active);
        let next: number | null = null;
        if (e.key === "ArrowDown" || e.key === "ArrowRight") next = Math.min(ticks.length - 1, Math.max(0, old + 1));
        if (e.key === "ArrowUp" || e.key === "ArrowLeft") next = Math.max(0, old - 1);
        if (e.key === "Home") next = 0;
        if (e.key === "End") next = ticks.length - 1;
        if (next !== null) {
          e.preventDefault();
          e.stopPropagation();
          const picked = ticks[next];
          const label = labelOf(picked);
          pick(picked.id, "keyboard");
          setWindowCenter(picked.id);
          setAnnouncement(picked.boundaryOnly ? label : label
            ? t("chat-navrail.selection", { index: picked.ordinal ?? next + 1, count: navTotal, preview: label, answer: picked.answerExcerpt ?? "" })
            : t("chat-navrail.selection_message", { index: picked.ordinal ?? next + 1, count: navTotal }));
        } else if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          e.stopPropagation();
          const id = preview ?? active ?? ticks[0].id;
          jump(id);
        } else if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          drag.current = null;
          dismissPreview();
          wake();
        }
      }}
      onPointerDown={(e) => {
        if (e.button !== 0 || card.current?.contains(e.target as Node)) return;
        e.preventDefault();
        const rect = e.currentTarget.getBoundingClientRect();
        drag.current = { pointer: e.pointerId, ids: shown.map((tick) => tick.id), pitch: plan.pitch, top: rect.top + M.padding + (height - plan.count * plan.pitch) / 2 };
        suppressClick.current = true;
        e.currentTarget.setPointerCapture(e.pointerId);
        pickY(e.clientY);
      }}
      onPointerMove={(e) => { if (drag.current?.pointer === e.pointerId) pickY(e.clientY); }}
      onPointerUp={(e) => {
        if (drag.current?.pointer !== e.pointerId) return;
        pickY(e.clientY);
        drag.current = null;
        e.currentTarget.releasePointerCapture(e.pointerId);
        if (selected.current) jump(selected.current);
        previewOrigin.current = "pointer";
        if (!hovered.current) dismissPreview();
      }}
      onPointerCancel={() => { drag.current = null; suppressClick.current = false; dismissPreview(); wake(); }}
      onLostPointerCapture={() => { if (drag.current) { drag.current = null; dismissPreview(); wake(); } }}
      onWheel={(e) => {
        if (plan.hidden) {
          const i = Math.max(0, Math.min(ticks.length - 1, (center < 0 ? 0 : center) + Math.sign(e.deltaY) * plan.count));
          setWindowCenter(ticks[i].id);
          pick(ticks[i].id);
        } else if (scroller) {
          const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? scroller.clientHeight : 1;
          scroller.scrollBy({ top: e.deltaY * unit, left: e.deltaX * unit });
        }
      }}
    >
      {pending && (
        <span role="status" data-nav-loading className="pointer-events-none absolute right-full top-0 whitespace-nowrap rounded-nav-preview border border-line bg-surface px-2 py-1 text-sm text-ink shadow-nav-preview">
          {t("chat-navrail.loading_target")}
        </span>
      )}
      <span className="sr-only" aria-live="polite" aria-atomic="true">{announcement}</span>
      {shown.map((tick, k) => {
        const i = plan.start + k;
        const isCurrent = tick.id === active;
        const isPreview = tick.id === focusedMark;
        const label = labelOf(tick);
        const mark = navRailMark(i, ticks.length, currentIndex < 0 ? null : currentIndex, previewIndex < 0 ? null : previewIndex);
        return (
          <button
            key={tick.id}
            type="button"
            data-tick={i}
            data-segment-start={tick.segmentStart}
            tabIndex={-1}
            aria-label={tick.boundaryOnly
              ? label
              : [tick.segmentStart && t("chat-navrail.segment", { number: tick.segmentStart }), label
                ? t("chat-navrail.jump", { index: tick.ordinal ?? i + 1, preview: label })
                : t("chat-navrail.jump_message", { index: tick.ordinal ?? i + 1 })].filter(Boolean).join(" · ")}
            aria-current={isCurrent ? "true" : undefined}
            aria-describedby={tick.id === previewTick?.id ? previewId : undefined}
            className="flex shrink-0 items-center justify-end"
            style={{ height: plan.pitch, paddingRight: M.endInset }}
            onMouseEnter={() => pick(tick.id)}
            onClick={() => {
              if (suppressClick.current) { suppressClick.current = false; return; }
              jump(tick.id);
            }}
          >
            {tick.segmentStart && (
              <span
                aria-hidden
                data-nav-rollover
                className={cx(
                  "size-1.5 shrink-0 rotate-45",
                  tick.boundaryOnly ? (tick.id === marked ? "bg-ink" : isPreview ? "bg-ink-2" : "bg-ink-3") : "mr-1 bg-ink-3",
                )}
              />
            )}
            {!tick.boundaryOnly && (
              <span
                aria-hidden
                data-nav-mark={mark.state}
                className={cx("min-w-0 rounded-full transition-[width,height,background-color,opacity] duration-150 motion-reduce:transition-none", tick.id === marked ? "bg-ink" : isPreview ? "bg-ink-2" : "bg-ink-3")}
                style={{ width: mark.width, height: mark.height, opacity: mark.opacity }}
              />
            )}
          </button>
        );
      })}
      {previewTick && (
        <button
          type="button"
          tabIndex={-1}
          onClick={() => jump(previewTick.id)}
          ref={card}
          id={previewId}
          data-nav-preview
          data-nav-rail-preview
          className="pointer-events-auto absolute z-20 cursor-pointer text-left"
          // Padding connects the card's hit box to the rail without a timer or an unhoverable gap.
          style={{ right: "100%", width: M.previewWidth + M.previewGap, paddingRight: M.previewGap, maxWidth: `calc(100vw - ${M.width * 2}px)` }}
        >
          <span data-nav-preview-surface className="block rounded-nav-preview border border-line bg-surface shadow-nav-preview" style={{ padding: M.previewPadding }}>
            {previewTick.segmentStart && <span className={cx("block text-label font-medium text-accent-ink", !previewTick.boundaryOnly && "mb-1")}>{t("chat-navrail.segment", { number: previewTick.segmentStart })}</span>}
            {!previewTick.boundaryOnly && labelOf(previewTick) && <span data-nav-preview-title className="block truncate text-sm font-semibold text-ink">{labelOf(previewTick)}</span>}
            {previewTick.answerExcerpt && <span data-nav-preview-excerpt className="line-clamp-2 text-sm leading-relaxed text-ink-2" style={{ marginTop: M.previewParagraphGap }}>{previewTick.answerExcerpt}</span>}
          </span>
        </button>
      )}
    </nav>
  );
}
