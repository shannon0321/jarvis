import { useRef, type KeyboardEvent } from "react";
import { t } from "../../../i18n";
import { cx } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Badge } from "../ViewBody6";
import { nodeColor } from "./graph-color";
import type { GraphRow } from "./graph-projection";

interface OutlineProps {
  rows: GraphRow[];
  selectedId?: string;
  activeId?: string;
  onCollapse: () => void;
  onClearSelection: () => void;
  onNavigate: (row: GraphRow) => void;
  onClickRow: (row: GraphRow) => void;
  onActivate: (row: GraphRow) => void;
}

export function GraphOutline({
  rows, selectedId, activeId, onCollapse, onClearSelection, onNavigate, onClickRow, onActivate,
}: OutlineProps) {
  const outline = useRef<HTMLDivElement>(null);
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const target = e.target;
    if (e.nativeEvent.isComposing || e.metaKey || e.ctrlKey || e.altKey
      || (target instanceof Element && target.closest("input, textarea, select, [contenteditable='true']"))) return;
    const focusedId = document.activeElement?.getAttribute("data-graph-outline-node");
    const focused = rows.findIndex(({ node }) => node.id === focusedId);
    const current = focused >= 0 ? focused : rows.findIndex(({ node }) => node.id === selectedId);
    if (e.key === "j" || e.key === "ArrowDown" || e.key === "k" || e.key === "ArrowUp") {
      const step = e.key === "j" || e.key === "ArrowDown" ? 1 : -1;
      const row = rows[Math.min(rows.length - 1, Math.max(0, current + step))];
      e.preventDefault();
      onNavigate(row);
      const control = [...(outline.current?.querySelectorAll<HTMLElement>("[data-graph-outline-node]") ?? [])]
        .find((el) => el.dataset.graphOutlineNode === row.node.id);
      control?.focus();
    } else if (e.key === "Escape" && activeId !== undefined) {
      e.preventDefault();
      e.stopPropagation();
      onClearSelection();
    } else if (e.key === "Enter") {
      const row = focused >= 0 ? rows[focused] : rows.find(({ node }) => node.id === activeId);
      if (!row) return;
      e.preventDefault();
      onActivate(row);
    }
  };

  return (
    <aside className="hidden w-[208px] shrink-0 flex-col border-r border-line bg-surface md:flex md:h-full">
      <div className="flex shrink-0 items-center gap-2 border-b border-line px-3 py-2">
        <span className="min-w-0 flex-1 truncate text-meta font-semibold text-ink">{t("extensions-viewbody.graph_outline")}</span>
        <span className="shrink-0 text-submeta text-ink-3 tabular-nums">{rows.length}</span>
        <button
          type="button"
          data-graph-outline-toggle=""
          aria-expanded={true}
          aria-label={t("extensions-viewbody.graph_outline")}
          title={t("extensions-viewbody.graph_outline")}
          onClick={onCollapse}
          className="touch-hit flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors hover:bg-hover hover:text-ink"
        >
          <Icon name="chevronLeft" size={13} />
        </button>
      </div>
      <div ref={outline} data-graph-outline="" tabIndex={0} onKeyDown={onKeyDown} className="min-h-0 flex-1 overflow-y-auto py-1 focus-ring focus-ring-inset">
        {rows.map((row, i) => {
          const { node, depth } = row;
          const { id, group, title, badge } = node;
          const showGroup = group && group !== rows[i - 1]?.node.group;
          const selected = id === selectedId;
          return (
            <div key={id}>
              {showGroup && <div className="px-3 pt-2 pb-0.5 text-submeta font-medium text-ink-3">{group}</div>}
              <button
                type="button"
                data-graph-outline-node={id}
                onClick={() => onClickRow(row)}
                className={cx(
                  "flex w-full items-center gap-1.5 py-1 pr-2 text-left transition-colors hover:bg-hover",
                  selected && "bg-hover",
                )}
                style={{ paddingLeft: 12 + Math.min(depth, 4) * 10 }}
              >
                <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: nodeColor(node) ?? "var(--ink-3)" }} />
                <span className={cx("min-w-0 flex-1 truncate text-submeta text-ink", selected && "font-medium")} title={title}>{title}</span>
                {badge && <Badge badge={badge} />}
              </button>
            </div>
          );
        })}
      </div>
    </aside>
  );
}
