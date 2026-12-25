import { useEffect, useLayoutEffect, useRef, type FocusEvent, type KeyboardEvent, type PointerEvent } from "react";
import type { PanelSection } from "../../lib/model-panel";
import { hasFinePointer } from "../../lib/viewport";

const rowsOf = (list: HTMLElement | null) => (list ? [...list.querySelectorAll<HTMLElement>("[data-panel-row], [data-panel-launcher]")] : []);

export function useListNavigation(
  query: string,
  sections: readonly PanelSection[],
  flyAnchor: HTMLElement | undefined,
  placed: boolean,
  onSearchPick: () => void,
) {
  const list = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const glide = useRef<HTMLDivElement>(null);
  const searching = query.trim() !== "";

  // the search has the focus once it shows (a touch screen keeps its keyboard down until the search is tapped)
  useEffect(() => {
    if (placed && hasFinePointer()) search.current?.focus({ preventScroll: true });
  }, [placed]);

  // Keep the follow row and launcher summaries visible on opening; a new search starts at the top.
  const viewKey = query.trim().toLowerCase();
  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = 0;
  }, [viewKey]);

  // ── the hover that glides from row to row ──
  const hot = useRef<HTMLElement | null>(null);
  const glideTo = (row: HTMLElement | null) => {
    const g = glide.current;
    if (!g) return;
    if (hot.current && hot.current !== row) delete hot.current.dataset.glide;
    hot.current = row;
    if (!row) {
      g.style.opacity = "0";
      return;
    }
    row.dataset.glide = "";
    const appearing = g.style.opacity !== "1";
    // it appears where it is wanted and glides only between rows
    if (appearing) g.style.transition = "none";
    g.style.transform = `translate(${row.offsetLeft}px, ${row.offsetTop}px)`;
    g.style.width = `${row.offsetWidth}px`;
    g.style.height = `${row.offsetHeight}px`;
    g.style.opacity = "1";
    if (appearing) {
      void g.offsetHeight;
      g.style.transition = "";
    }
  };
  const restingRow = (): HTMLElement | null => {
    if (flyAnchor?.isConnected) return flyAnchor;
    const a = document.activeElement;
    return a instanceof HTMLElement && a.matches("[data-panel-row]:focus-visible") ? a : null;
  };
  // rows drawn again (a list read, a star) keep their glide where it was
  useLayoutEffect(() => {
    const h = hot.current;
    if (h && !h.isConnected) glideTo(null);
    else if (h) glideTo(h);
    else if (flyAnchor?.isConnected) glideTo(flyAnchor);
  }, [sections, flyAnchor]);

  const focusRow = (to: HTMLElement | undefined) => {
    if (!to) return;
    to.focus({ preventScroll: true });
    to.scrollIntoView?.({ block: "nearest" });
    glideTo(to.getAttribute("aria-disabled") ? null : to);
  };
  const searchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    const all = rowsOf(list.current);
    if (e.key === "ArrowDown" || (e.key === "Tab" && !e.shiftKey)) {
      if (!all.length) return;
      e.preventDefault();
      focusRow(all.find((r) => r.hasAttribute("data-current")) ?? all[0]);
    } else if (e.key === "Enter" && searching) {
      // a search and Enter: the first row that can be picked (a typed ID's "Use …" too)
      e.preventDefault();
      onSearchPick();
    }
  };
  const listKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const all = rowsOf(list.current);
    const at = all.findIndex((row) => row === e.target);
    if (at < 0) return;
    e.preventDefault();
    if (e.key === "ArrowUp" && at === 0) return search.current?.focus();
    focusRow(all[Math.max(0, Math.min(all.length - 1, at + (e.key === "ArrowDown" ? 1 : -1)))]);
  };

  const onPointerMove = (e: PointerEvent<HTMLDivElement>) => {
    const row = e.target instanceof Element ? e.target.closest<HTMLElement>("[data-panel-row]") : null;
    if (row && row === hot.current) return;
    if (row && !row.getAttribute("aria-disabled")) glideTo(row);
    else if (!row) glideTo(restingRow());
  };
  const onPointerLeave = () => glideTo(restingRow());
  const onFocus = (e: FocusEvent<HTMLDivElement>) => {
    const row = e.target;
    if (row instanceof HTMLElement && row.matches("[data-panel-row]:focus-visible") && !row.getAttribute("aria-disabled")) {
      glideTo(row);
    }
  };

  return { list, search, glide, searchKey, listKey, onPointerMove, onPointerLeave, onFocus };
}
