// The edges of the columns beside the page on a wide screen: the full sidebar's right one and the task rail's left one.
// Dragged (ui/ResizeHandle.tsx, like the side panel's left edge) each sets its column's width, kept in this browser
// (lib/layout.ts). The width reaches the column as a CSS variable this sets on it, so a drag moves only the column and the
// page beside it: the shell, the column's rows and the page are not rendered again on each pointer move.
import { useEffect, useLayoutEffect, useState } from "react";
import { CHAT_MIN, railColumn, SIDEBAR_RAIL_WIDTH, sidebarColumn, sidebarRail, useLayout, type KeptWidth } from "../lib/layout";
import { t } from "../i18n";
import { ResizeHandle } from "../ui/ResizeHandle";

/** The column's width, read by its `w-[var(--column-w,…)]`. */
export const COLUMN_VAR = "--column-w";

/** At its narrowest a sidebar's row has no room for its age beside its name (styles.css). */
function draw(column: string, width: number, least: number) {
  const el = document.getElementById(column);
  el?.style.setProperty(COLUMN_VAR, `${width}px`);
  el?.toggleAttribute("data-narrowest", width <= least);
}

function useWindowWidth(): number {
  const [width, setWidth] = useState(() => innerWidth);
  useEffect(() => {
    const resized = () => setWidth(innerWidth);
    addEventListener("resize", resized);
    return () => removeEventListener("resize", resized);
  }, []);
  return width;
}

/**
 * `column` is the id of the column (its handle's aria-controls too). Looked up by id, not by the column's ref: on the
 * first commit a child's layout effect runs before React attaches its parent's ref. `room`: what it can take at the most.
 */
function ColumnResize({ column, edge, of, room, label }: { column: string; edge: "left" | "right"; of: KeptWidth; room: number; label: string }) {
  const shown = of.fit(of.use(), room);
  // before paint, so the column never shows another width first; only when it changes, so another render in the middle
  // of a drag (a panel opening) leaves the dragged width alone
  useLayoutEffect(() => draw(column, shown, of.min), [column, shown, of]);
  return (
    <ResizeHandle
      edge={edge}
      value={shown}
      min={of.min}
      max={of.fit(Infinity, room)}
      onResize={(w) => draw(column, w, of.min)}
      onCommit={of.set}
      onReset={of.reset}
      label={label}
      title={t("sidebar.resize_title")}
      controls={column}
      className="hidden lg:block"
    />
  );
}

/** `beside`: what stands on the page's other side needs, the task rail's or a side panel's least; the page keeps what a
 *  conversation needs (#5148). */
export function SidebarResize({ column, beside }: { column: string; beside: number }) {
  return <ColumnResize column={column} edge="right" of={sidebarColumn} room={useWindowWidth() - CHAT_MIN - beside} label={t("sidebar.resize_label")} />;
}

/** The rail takes what the sidebar and the page leave it. While the sidebar's edge moves, the page's least width
 *  (App.tsx) has the rail give way; this is the same sum, for its own handle. */
export function RailResize({ column }: { column: string }) {
  const room = useWindowWidth() - CHAT_MIN;
  const asked = sidebarColumn.use();
  const sidebar = sidebarRail(useLayout()) ? SIDEBAR_RAIL_WIDTH : sidebarColumn.fit(asked, room - railColumn.min);
  return <ColumnResize column={column} edge="left" of={railColumn} room={room - sidebar} label={t("cockpit.rail_resize")} />;
}
