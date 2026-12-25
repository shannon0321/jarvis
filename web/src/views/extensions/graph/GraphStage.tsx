import type { RefObject } from "react";
import { t } from "../../../i18n";
import type { UIAction } from "../../../lib/extension-ui";
import { cx } from "../../../ui/atoms";
import { GraphNode } from "./GraphNode";
import { NODE_H, NODE_W, type CanvasLayout } from "./graph-layout";
import type { GraphRow } from "./graph-projection";

interface StageProps {
  stage: RefObject<HTMLDivElement | null>;
  layer: RefObject<HTMLDivElement | null>;
  layout: CanvasLayout;
  rows: GraphRow[];
  still: boolean;
  busy: string;
  selectedId?: string;
  folds: ReadonlySet<string>;
  fades: (id: string) => boolean;
  onReveal: (id: string) => void;
  onInspect: (id: string) => void;
  onToggleFold: (id: string) => void;
  onPress: (action: UIAction) => void;
  canPress?: (action: UIAction) => boolean;
}

export function GraphStage({
  stage, layer, layout, rows, still, busy, selectedId, folds, fades, onReveal, onInspect, onToggleFold, onPress, canPress,
}: StageProps) {
  const { width, height, curves, frames, down, foldGap, at } = layout;
  const selected = selectedId ? at(selectedId) : undefined;
  return (
    <div
      ref={stage}
      role="group"
      aria-label={t("extensions-viewbody.graph")}
      tabIndex={still ? -1 : 0}
      data-graph-stage=""
      className={cx(
        "relative h-full w-full touch-none overflow-hidden overscroll-none select-none rounded-card focus-ring focus-ring-inset",
        !still && "cursor-grab active:cursor-grabbing",
      )}
    >
      <div ref={layer} data-graph-layer="" className="absolute top-0 left-0 origin-top-left" style={{ width, height }}>
        <svg aria-hidden className="absolute top-0 left-0 text-ink-3" width={width} height={height} viewBox={`0 0 ${width} ${height}`}>
          {curves.map(({ from, to, path }, i) => (
            <path key={i} data-graph-edge={`${from} ${to}`} d={path} fill="none" stroke="currentColor" strokeWidth={1} />
          ))}
        </svg>
        {frames.map(({ group, ...box }, i) => (
          <div key={i} data-graph-frame={group} className="absolute rounded-card bg-inset" style={box}>
            <span className="absolute top-1.5 left-3 text-submeta text-ink-3">{group}</span>
          </div>
        ))}
        {selected && (
          <span
            aria-hidden
            data-graph-selected=""
            className="pointer-events-none absolute z-[1] rounded-[calc(var(--radius-card)+2px)] shadow-[0_0_0_2px_var(--accent)]"
            style={{ left: selected[0] - 2, top: selected[1] - 2, width: NODE_W + 4, height: NODE_H + 4 }}
          />
        )}
        <div role="list" className="absolute top-0 left-0">
          {rows.map(({ node, parentTitle, hidden, rich }) => {
            const id = node.id;
            const [x, y] = at(id);
            const action = still ? undefined : node.action;
            return (
              <GraphNode
                key={id}
                node={node}
                parentTitle={parentTitle}
                x={x}
                y={y}
                still={still}
                busy={busy}
                pressable={action !== undefined && (canPress?.(action) ?? true)}
                onPress={onPress}
                onReveal={onReveal}
                rich={rich}
                onInspect={onInspect}
                selected={id === selectedId}
                fade={fades(id)}
                foldCount={still ? undefined : hidden}
                foldGap={foldGap}
                down={down}
                folded={folds.has(id)}
                onToggleFold={onToggleFold}
              />
            );
          })}
        </div>
      </div>
    </div>
  );
}
