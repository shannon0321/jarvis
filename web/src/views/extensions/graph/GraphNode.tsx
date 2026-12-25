import { memo } from "react";
import { t } from "../../../i18n";
import type { UIAction, UIGraphNode } from "../../../lib/extension-ui";
import { cx, EASE, Spinner } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ROW_ICON } from "../ViewBody";
import { Badge, gaugePercent, glyphOf } from "../ViewBody6";
import { NODE_H, NODE_W } from "./graph-layout";
import { nodeColor } from "./graph-color";

/** A node's label, as the doc reads it: the title, then the badge, subtitle, progress, then "under <parent>". */
function nodeLabel(n: UIGraphNode, parentTitle: string | undefined): string {
  const parts = [n.title, n.badge?.text, n.subtitle, n.progress !== undefined ? `${gaugePercent(n.progress)}%` : ""].filter(Boolean);
  if (parentTitle) parts.push(t("extensions-viewbody.graph_under", { title: parentTitle }));
  return parts.join(t("extensions-viewbody.read_sep"));
}

interface NodeProps {
  node: UIGraphNode;
  parentTitle?: string;
  x: number;
  y: number;
  still: boolean;
  busy: string;
  pressable: boolean;
  onPress: (a: UIAction) => void;
  onReveal: (id: string) => void;
  /** The control room's node to open in place, when this node carries readings, a summary or links. */
  rich: boolean;
  onInspect: (id: string) => void;
  /** The view's `selected` node or the control room's pick: drawn with the accent's ring, and read as the current one. */
  selected?: boolean;
  /** True when the previous committed render of this canvas drew this node differently (or not at all). */
  fade: boolean;
  foldCount?: number;
  foldGap: number;
  folded: boolean;
  down: boolean;
  onToggleFold: (id: string) => void;
}

/** One node: a card of the node token's size — the tone or color as a bar on the leading edge and a state dot,
 *  the icon at the start, the title one line with the badge at its end, the subtitle under, progress along the foot.
 *  Module-level and memoized, so a redraw re-renders a node in place instead of remounting all of them (keyboard
 *  focus included). A node without an action is a focusable group, so Tab reaches it too and a screen reader reads
 *  its whole label. The node being pressed stays enabled (as the row's own button, ViewBody's ItemButton): disabling
 *  it would blur it mid-action and the browser would drop the keyboard focus to the page. */
export const GraphNode = memo(function GraphNode({
  node: n, parentTitle, x, y, still, busy, pressable, onPress, onReveal, rich, onInspect, selected, fade,
  foldCount, foldGap, folded, down, onToggleFold,
}: NodeProps) {
  const id = n.id;
  const color = nodeColor(n);
  const glyph = glyphOf(n.icon, ROW_ICON);
  const label = nodeLabel(n, parentTitle);
  const act = still ? undefined : n.action; // a still preview presses nothing: it opens Full screen
  const isBusy = !!act && busy === act.id; // a slow action shows the row's own busy cue: a spinner and aria-busy
  // A rich node opens its inspector instead of pressing: a press on the card is the way in, and the pressable gate
  // waits inside the inspector. The card stays enabled whatever the action (the focused card never drops its focus).
  const inspect = !still && rich;
  const activate = inspect ? () => onInspect(id) : act && (() => onPress(act));
  const disabled = !inspect && act !== undefined && ((!!busy && !isBusy) || !pressable);
  const body = (
    <>
      {color && <span aria-hidden className="absolute inset-y-0 left-0 w-[3px] bg-current" style={{ color }} />}
      <span aria-hidden className={cx("flex items-center gap-2", color && "pl-1.5")}>
        {isBusy ? <Spinner size={12} /> : glyph ? <Icon name={glyph} size={14} className="shrink-0" style={color ? { color } : undefined} /> : null}
      </span>
      <span className={cx("flex min-w-0 flex-1 flex-col justify-center gap-0.5 py-1.5", color && "pl-1")}>
        <span className="flex min-w-0 items-center gap-1.5">
          {color && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-current" style={{ color }} />}
          <span className="min-w-0 flex-1 truncate text-meta font-medium text-ink" title={n.title}>{n.title}</span>
          {n.badge && <Badge badge={n.badge} />}
        </span>
        {n.subtitle && <span className="min-w-0 truncate text-submeta text-ink-3" title={n.subtitle}>{n.subtitle}</span>}
      </span>
      {n.progress !== undefined && (
        <span aria-hidden className="absolute inset-x-0 bottom-0 h-[3px]">
          <span
            className="h-full rounded-r-full transition-[width] duration-500"
            style={{ width: `${gaugePercent(n.progress)}%`, background: color ?? "var(--accent)", transitionTimingFunction: EASE }}
          />
        </span>
      )}
    </>
  );
  // The card fades in only when it is new or its fields changed since the last committed render (a move or a redraw
  // that only changes states does not replay it); reduced motion takes the animation itself away (styles.css).
  const anim = fade ? { animation: `fade-in 200ms ${EASE} both` } : undefined;
  const common = { "data-graph-node": id, "aria-label": label, title: label, "aria-current": selected || undefined };
  return (
    <div role="listitem" data-graph-at={id} className="absolute" style={{ left: x, top: y, width: NODE_W, height: NODE_H }}>
      {activate ? (
        <button
          type="button"
          {...common}
          disabled={disabled}
          aria-busy={isBusy || undefined}
          onFocus={() => onReveal(id)}
          onClick={activate}
          className={cx(
            // nodes lie on the canvas's own surface, so their one ring is the strong line
            "group flex h-full w-full items-center overflow-hidden rounded-card bg-surface pl-2.5 pr-2 text-left shadow-[0_0_0_1px_var(--line-strong)]",
            "transition-colors duration-300 enabled:hover:bg-hover focus-visible:z-10 disabled:opacity-60",
          )}
          style={anim}
        >
          {body}
        </button>
      ) : (
        <div
          {...common}
          role="group"
          tabIndex={still ? -1 : 0}
          onFocus={() => onReveal(id)}
          className="flex h-full w-full items-center overflow-hidden rounded-card bg-surface pl-2.5 pr-2 shadow-[0_0_0_1px_var(--line-strong)] transition-colors duration-300 focus-ring"
          style={anim}
        >
          {body}
        </div>
      )}
      {foldCount !== undefined && <FoldControl id={id} gap={foldGap} down={down} folded={folded} hidden={foldCount} onToggle={onToggleFold} />}
    </div>
  );
});

interface FoldProps {
  id: string;
  /** The gap between the node and its children on the side they leave it (pitch − node): the control centres in it. */
  gap: number;
  down: boolean;
  folded: boolean;
  hidden: number;
  onToggle: (id: string) => void;
}

/** The fold control: its own control inside the node's own wrapper, fully beside the node on the side where its
 *  children leave it (right for a right tree, below for a down one) — never over the node, whose badge stays whole —
 *  and never a press of the node. It counters the layer's zoom, so it stays its own size on screen with a 44 px hit at
 *  any zoom. Folded, it shows the hidden count: a chip as wide as the count needs (+8 stays the 24 px circle,
 *  +123 grows past it), still centred on the gap. */
const FoldControl = memo(function FoldControl({ id, gap, down, folded, hidden, onToggle }: FoldProps) {
  const label = folded ? t("extensions-viewbody.graph_show_hidden", { count: hidden }) : t("extensions-viewbody.graph_fold");
  // +NNN at the submeta size with tabular numerals: about 7 px a digit plus the plus and the padding
  const wide = folded && hidden >= 100;
  const size = wide ? Math.max(24, 14 + String(hidden).length * 7) : 24;
  return (
    <button
      type="button"
      data-graph-fold={id}
      aria-label={label}
      aria-expanded={!folded}
      title={label}
      onClick={() => onToggle(id)}
      className={cx(
        "touch-hit absolute z-[3] flex items-center justify-center rounded-full bg-surface text-ink-3 shadow-[0_0_0_1px_var(--line-strong)]",
        "transition-transform duration-150 hover:text-ink",
      )}
      style={{
        width: size,
        height: 24,
        transform: "scale(var(--graph-fold-scale, 1))",
        transformOrigin: "center",
        ...(down ? { left: NODE_W / 2 - size / 2, top: NODE_H + gap / 2 - 12 } : { left: NODE_W + gap / 2 - size / 2, top: NODE_H / 2 - 12 }),
      }}
    >
      {folded ? (
        <span className="px-1 text-submeta leading-none font-medium tabular-nums">+{hidden}</span>
      ) : (
        <Icon name={down ? "chevron" : "chevronRight"} size={11} />
      )}
    </button>
  );
});
