import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { keyboardFrame } from "../../lib/viewport";
import { cx } from "./cx";
import { EASE } from "./easing";
import { Spinner } from "./Loading";
import { NARROW_QUERY, placeMenu, placeSubmenu, useMedia, type MenuPlace } from "../overlay";

/** The height of the fade a cut menu draws at an edge with more rows beyond it (`data-menu-more`, h-6). */
const MENU_FADE = 24;

/** Scrolls `box` (a menu) the least that shows `row` whole, clear of the fade at the edge it was past. */
function reveal(box: HTMLElement, row: HTMLElement) {
  if (box.scrollHeight <= box.clientHeight) return;
  const b = box.getBoundingClientRect();
  const r = row.getBoundingClientRect();
  // a menu still popping in is drawn scaled: its rects are scaled with it, its scroll offsets are not
  const scale = box.offsetHeight ? b.height / box.offsetHeight : 1;
  const top = (r.top - b.top) / scale, bottom = (r.bottom - b.top) / scale, end = b.height / scale - MENU_FADE;
  if (top < MENU_FADE) box.scrollTop = Math.max(0, box.scrollTop - (MENU_FADE - top));
  else if (bottom > end) box.scrollTop = Math.min(box.scrollHeight - box.clientHeight, box.scrollTop + bottom - end);
}

export type MenuPlacement =
  | { anchor: HTMLElement | null; point?: { x: number; y: number }; align: "left" | "right"; side: "top" | "bottom"; width: number; rect?: undefined }
  | { rect: { left: number; right: number; top: number; bottom: number }; width: number };

/** Positions and scrolls one menu level and draws the highlight beneath its active row. */
export function MenuPanel({
  id, rowCount, active, renaming, failure, rows, keyed, place, maxHeight, header, headerAsWritten, readingLabel, listboxLabelledBy, loading, loadError,
  onMouseEnter, onMouseLeave, children,
}: {
  id: string;
  rowCount: number;
  active: number;
  renaming?: string | null;
  failure?: string;
  rows: readonly (HTMLElement | null)[];
  /** Scroll the active row into view after keyboard navigation. */
  keyed: { current: boolean };
  place: MenuPlacement;
  /** The panel's own cap, under the window's. */
  maxHeight?: number;
  header?: string;
  headerAsWritten?: boolean;
  readingLabel?: string;
  listboxLabelledBy?: string;
  loading?: boolean;
  loadError?: string;
  onMouseEnter?: () => void;
  onMouseLeave?: () => void;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // the highlight under the active row: it glides only from a place that is in sight, and out of sight keeps its place
  const [mark, setMark] = useState({ top: 0, height: 0, on: false, glide: false });
  const [pos, setPos] = useState<React.CSSProperties>({ visibility: "hidden" });
  // Rows past what shows (a window too short for the whole menu): a fade at that edge says there is more to scroll to,
  // where a cut falling between two rows looked like the menu's end
  const [more, setMore] = useState({ up: false, down: false });
  const narrow = useMedia(NARROW_QUERY);
  const root = place.rect === undefined;
  const origin = root && place.point ? "top left" : root && place.side === "top" ? `bottom ${place.align}` : root ? `top ${place.align}` : "top left";

  useLayoutEffect(() => {
    const reposition = () => {
      if (!ref.current) return;
      // On a phone it keeps to what the keyboard leaves visible (the frame --kb-top / --kb-h follow).
      const view = narrow ? keyboardFrame(innerHeight, window.visualViewport) : undefined;
      // Measure the natural height: the inline maxHeight left by the previous placement (a keyboard that has since
      // closed) would otherwise be read back as the menu's height, and the menu placed for a height it no longer has;
      // the class's cap (the window's height) too, or a menu taller than the window would seem to fit in it.
      // The scroll offset is put back too: the uncapped layout may clamp it.
      const el = ref.current;
      const { scrollTop } = el;
      const capped = el.style.maxHeight;
      el.style.maxHeight = "none";
      // ...at the width it will have: rows whose text wraps (`detail`, `wrap`) are taller in a narrower panel, and the
      // first placement has no width yet, so a menu above its anchor came out too short and covered it (#5584)
      const anchor = root && place.anchor?.getBoundingClientRect();
      const width = listboxLabelledBy && anchor ? Math.max(place.width, anchor.width) : place.width;
      el.style.width = `${Math.min(width, innerWidth - 16)}px`;
      // a capped menu is placed for the height it will have, so it stays beside its anchor
      const h = Math.min(el.offsetHeight, maxHeight ?? Infinity);
      el.style.maxHeight = capped;
      el.scrollTop = scrollTop;
      let at: MenuPlace;
      if (place.rect) at = placeSubmenu(place.rect, h, { width: place.width, screenW: innerWidth, screenH: innerHeight, view });
      else if (place.point) {
        const { x, y } = place.point;
        const right = x + Math.min(place.width, innerWidth - 16) + 8 > innerWidth; // no room on the right: it opens leftwards
        at = placeMenu({ left: x, right: x, top: y, bottom: y }, h, { width: place.width, align: right ? "right" : "left", side: "bottom", screenW: innerWidth, screenH: innerHeight, view, gap: 0, beside: !narrow });
      } else if (anchor) {
        at = placeMenu(anchor, h, { width, align: place.align, side: place.side, screenW: innerWidth, screenH: innerHeight, view, beside: !narrow });
      } else return;
      const { maxHeight: room, ...rest } = at;
      // as tall as the window (or what the keyboard leaves) allows, 8px inside it, as placeMenu keeps it (the class's cap)
      const tall = maxHeight === undefined ? room : Math.min(room ?? innerHeight - 16, maxHeight);
      setPos(tall === undefined ? rest : { ...rest, maxHeight: `${tall}px` });
    };
    reposition();
    // An open menu keeps to where it belongs when the window or the visual viewport (a phone keyboard) resizes.
    const vv = window.visualViewport;
    const trackAnchor = (event: Event) => {
      if (root && event.target instanceof Node && event.target.contains(place.anchor)) reposition();
    };
    if (listboxLabelledBy) window.addEventListener("scroll", trackAnchor, true);
    window.addEventListener("resize", reposition);
    vv?.addEventListener("resize", reposition);
    return () => {
      if (listboxLabelledBy) window.removeEventListener("scroll", trackAnchor, true);
      window.removeEventListener("resize", reposition);
      vv?.removeEventListener("resize", reposition);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- placed again when what decides its place or height changes
  }, [place.rect, root ? place.anchor : null, root ? place.point?.x : 0, root ? place.point?.y : 0, place.width, maxHeight, rows, rowCount, narrow, loading, loadError, listboxLabelledBy]);

  useLayoutEffect(() => {
    const el = rows[active];
    setMark((was) => el ? { top: el.offsetTop, height: el.offsetHeight, on: true, glide: was.on } : { ...was, on: false, glide: false });
    // the keys moved the highlight to a row the cut hides (or the fade covers): the menu scrolls it into view. Not
    // for the pointer, whose row is in view already, so the menu never scrolls under it
    if (el && ref.current && keyed.current) reveal(ref.current, el);
  }, [active, keyed, rows, pos]);

  const measureMore = () => {
    const el = ref.current;
    if (!el) return;
    const up = el.scrollTop > 0;
    const down = el.scrollTop + el.clientHeight < el.scrollHeight - 1;
    setMore((m) => (m.up === up && m.down === down ? m : { up, down }));
  };
  // Once, as the menu is first placed: the chosen one of a long set comes into sight, the highlight staying off it
  const placed = !pos.visibility;
  useLayoutEffect(() => {
    const chosen = root && placed && ref.current?.querySelector<HTMLElement>("[aria-checked=true]");
    if (chosen) reveal(ref.current!, chosen);
  }, [placed, root]);
  // measured again once placed, and when its rows change height
  useLayoutEffect(measureMore, [pos, rowCount, renaming, failure, loading, loadError]);

  return (
    <div
      ref={ref}
      id={listboxLabelledBy ? id : undefined}
      role={listboxLabelledBy ? "listbox" : readingLabel === undefined ? "menu" : "dialog"}
      aria-labelledby={listboxLabelledBy}
      onClick={listboxLabelledBy ? (e) => e.stopPropagation() : undefined}
      onMouseDown={listboxLabelledBy ? (e) => e.preventDefault() : undefined}
      aria-label={readingLabel}
      data-menu={listboxLabelledBy ? undefined : id}
      className="fixed z-50 max-h-[calc(100dvh-(--spacing(4)))] overflow-y-auto overscroll-contain rounded-[12px] bg-surface p-1.5 shadow-overlay"
      style={{ ...pos, animation: "pop-in 160ms var(--ease-out-strong) both", transformOrigin: origin }}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      onScroll={() => { keyed.current = false; measureMore(); }}
    >
      {more.up && <div aria-hidden data-menu-more="up" className="pointer-events-none sticky top-0 z-20 -mb-6 h-6 bg-linear-to-b from-surface to-transparent" />}
      {header && <div className={cx("px-2.5 pt-1.5 pb-1 text-[11px] font-medium text-ink-3", !headerAsWritten && "tracking-[0.01em]")}>{header}</div>}
      <div className="relative">
        <span
          aria-hidden
          className="pointer-events-none absolute inset-x-0 rounded-[8px] bg-hover"
          style={{ top: 0, transform: `translateY(${mark.top}px)`, height: mark.height, opacity: mark.on ? 1 : 0, transition: `${mark.glide ? `transform var(--dur-touch) ${EASE}, height var(--dur-touch) ${EASE}, ` : ""}opacity var(--dur-touch) ${EASE}` }}
        />
        {loading && (
          <div className="relative z-10 flex h-8 items-center gap-2 px-2.5 text-[12.5px] text-ink-3 pointer-coarse:min-h-11">
            <Spinner size={12} />
            {t("ui-atoms.menu_loading")}
          </div>
        )}
        {loadError && <div role="alert" className="relative z-10 px-2.5 py-1.5 text-[12px] break-words whitespace-pre-wrap text-red">{loadError}</div>}
        {!loading && !loadError && !root && rowCount === 0 && <div className="relative z-10 flex h-8 items-center px-2.5 text-[12.5px] text-ink-3 pointer-coarse:min-h-11">{t("ui-atoms.menu_empty")}</div>}
        {children}
      </div>
      {failure && (
        <div role="alert" className="mx-1 mt-1 max-h-28 overflow-y-auto border-t border-line px-1 pt-1.5 pb-1 text-[11.5px] break-words whitespace-pre-wrap text-red">
          {failure}
        </div>
      )}
      {more.down && <div aria-hidden data-menu-more="down" className="pointer-events-none sticky bottom-0 z-20 -mt-6 h-6 bg-linear-to-t from-surface to-transparent" />}
    </div>
  );
}
