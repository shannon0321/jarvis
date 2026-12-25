// Which columns of the shell are shown on a wide screen (the shortcuts ⌘⌥B and ⌘⇧↵), and
// how wide the sidebar is. A narrow screen has a drawer and a full-screen panel instead; these do nothing there.
//
// The sidebar folds to a rail of icons (#2524), not away: the rail keeps the pages one click off and its own button to
// open it again, so the choice is kept in this browser (a reload keeps it) without leaving anyone stuck without a
// sidebar. Maximizing (⌘⇧↵) still hides it outright, for this page only.
import { useSyncExternalStore } from "react";
import { uiPrefChanged } from "./ui-prefs";

export interface Layout {
  /** The sidebar column is folded to a rail of icons (⌘⌥B, the button at its top), kept in this browser. */
  sidebarCollapsed: boolean;
  /** Only the middle is shown: the sidebar column and the right panel are hidden (⌘⇧↵). */
  maximized: boolean;
}

export const COLLAPSED_KEY = "persona.sidebarCollapsed";

function stored(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(COLLAPSED_KEY) === "1";
  } catch {
    return false;
  }
}

let layout: Layout = { sidebarCollapsed: stored(), maximized: false };
const subscribers = new Set<() => void>();
const beforeFold = new Set<() => void>();

/** Tells `listener` that the sidebar is about to fold or open, whatever asked for it, while the page still stands as it was. */
export function onBeforeFold(listener: () => void): () => void {
  beforeFold.add(listener);
  return () => void beforeFold.delete(listener);
}

function set(next: Layout) {
  if (next.sidebarCollapsed !== layout.sidebarCollapsed) beforeFold.forEach((f) => f());
  layout = next;
  subscribers.forEach((f) => f());
}

export const getLayout = () => layout;

function setSidebarCollapsed(collapsed: boolean) {
  try {
    if (collapsed) localStorage.setItem(COLLAPSED_KEY, "1");
    else localStorage.removeItem(COLLAPSED_KEY);
  } catch {
    // storage refused (private mode): the choice lasts this page only
  }
  set({ ...layout, sidebarCollapsed: collapsed });
  uiPrefChanged();
}

/** The column's own collapse button, and ⌘⌥B, fold it or open it. App.tsx draws the rail in place of the sidebar (and
 *  back), so a focus inside the column goes with what is taken away and would fall to the page's start: with `keepFocus`
 *  (the focus was in the column) the collapse button drawn in its place takes it (takeFocusHandoff). */
export function toggleSidebarColumn(keepFocus = false) {
  focusHandoff = keepFocus;
  setSidebarCollapsed(!layout.sidebarCollapsed);
}

/** Ensure the full sidebar column is visible on wide screens (used when locating a session in the sidebar). */
export function expandSidebarColumn() {
  if (!layout.sidebarCollapsed && !layout.maximized) return;
  try {
    localStorage.removeItem(COLLAPSED_KEY);
  } catch {
    // storage refused (private mode): the choice lasts this page only
  }
  set({ ...layout, sidebarCollapsed: false, maximized: false });
  uiPrefChanged();
}
let focusHandoff = false;
/** Whether the collapse button just drawn takes the focus (once: the next call says no). */
export function takeFocusHandoff(): boolean {
  const take = focusHandoff;
  focusHandoff = false;
  return take;
}
/** The focus is in the column (App.tsx marks it `data-sidebar-column`), so folding or opening it would take it away. */
export const focusInColumn = () => typeof document !== "undefined" && Boolean(document.activeElement?.closest("[data-sidebar-column]"));
export const toggleMaximized = () => set({ ...layout, maximized: !layout.maximized });

// another tab folding or opening it
if (typeof addEventListener !== "undefined") {
  addEventListener("storage", (e) => {
    if ((e.key === COLLAPSED_KEY || e.key === null) && stored() !== layout.sidebarCollapsed) set({ ...layout, sidebarCollapsed: stored() });
  });
}

export function useLayout(): Layout {
  return useSyncExternalStore(
    (f) => {
      subscribers.add(f);
      return () => void subscribers.delete(f);
    },
    getLayout,
    getLayout,
  );
}

/** Whether the sidebar column is drawn on a wide screen (full or as the rail). */
export const sidebarShown = (l: Layout) => !l.maximized;

/** Whether a wide screen draws the rail of icons instead of the full sidebar. */
export const sidebarRail = (l: Layout) => l.sidebarCollapsed && !l.maximized;

// ── the widths of the columns beside the page on a wide screen: the full sidebar's right edge and the task rail's left
// one drag (views/ColumnResize.tsx), each kept in this browser ──

/** What the conversation beside the side panel keeps at the least (#5148): its input box and header still fit. */
export const CHAT_MIN = 440;
/** The narrowest the side panel is drawn on a wide screen (views/SidePanel.tsx): with the sidebar's least and CHAT_MIN, 1024. */
export const PANEL_MIN = 344;
/** The sidebar folded to its icons (views/SidebarColumn.tsx, its w-14). */
export const SIDEBAR_RAIL_WIDTH = 56;

/** A column's width: `first` until it is dragged, then the one asked for. A store of its own, not part of Layout: a new
 *  width redraws only the handle, not everything that reads the fold. `changed` hears of a width set or reset here. */
function keptWidth(key: string, first: number, min: number, max: number, changed?: () => void) {
  const clamp = (w: number) => Math.round(Math.max(min, Math.min(max, w)));
  const stored = () => {
    try {
      const n = Number(typeof localStorage === "undefined" ? null : localStorage.getItem(key));
      return n > 0 ? clamp(n) : first;
    } catch {
      return first;
    }
  };
  let width = stored();
  const subscribers = new Set<() => void>();
  const publish = (next: number) => {
    width = next;
    subscribers.forEach((f) => f());
  };
  const keep = (next: number, write: (storage: Storage) => void) => {
    try {
      write(localStorage);
    } catch {
      // storage refused (private mode): the width lasts this page only
    }
    publish(next);
    changed?.();
  };
  // another tab dragging it
  if (typeof addEventListener !== "undefined") {
    addEventListener("storage", (e) => {
      if ((e.key === key || e.key === null) && stored() !== width) publish(stored());
    });
  }
  const get = () => width;
  const subscribe = (f: () => void) => {
    subscribers.add(f);
    return () => void subscribers.delete(f);
  };
  return {
    key, first, min, max,
    /** The width asked for (dragged, or remembered); what is drawn is `fit`, which also fits the window. */
    get,
    use: () => useSyncExternalStore(subscribe, get, get),
    set: (w: number) => keep(clamp(w), (storage) => storage.setItem(key, String(clamp(w)))),
    /** Back to the first width (a double-click on the edge, or Enter on it): nothing is kept. */
    reset: () => keep(first, (storage) => storage.removeItem(key)),
    /** The width drawn for the one asked for: within its bounds and within `room`, what the window has left once the page
     *  and what stands on its other side have what they need. */
    fit: (want: number, room: number) => Math.round(Math.max(min, Math.min(want, max, room))),
  };
}
export type KeptWidth = ReturnType<typeof keptWidth>;

/** The full sidebar: narrower than this, the Agents filters no longer fit on one row. */
export const sidebarColumn = keptWidth("persona.sidebarWidth", 284, 240, 480, uiPrefChanged);
/** The task rail standing beside a conversation (views/cockpit/RailHost.tsx): at its least a question still has its choices. */
export const railColumn = keptWidth("persona.railWidth", 372, 300, 560);

/** Changes panel columns: preserve the former tree default and leave readable diff space (#10477). */
export const CHANGES_TREE_DEFAULT = 192;
export const CHANGES_TREE_MIN = 160;
export const CHANGES_TREE_MAX = 480;
export const CHANGES_DIFF_MIN = 160;
/** Deep indentation yields space to the file name and its count rather than hiding the entire name. */
export const CHANGES_TREE_INDENT = 12;
export const CHANGES_TREE_INDENT_MAX_SHARE = 0.4;
