import { useRef, type ReactNode } from "react";
import { cx } from "./atoms";
import { arrowKeys } from "./radio-keys";
import { SegmentedTrack, useThumb } from "./Segmented";

export interface UnderlineTabItem<K extends string = string> {
  key: K;
  label: ReactNode;
  ariaLabel?: string;
  count?: number;
  lead?: ReactNode;
  /** Subtle emphasis when unselected but has active items (e.g. working > 0). */
  emphasized?: boolean;
  /** Extra data-* attributes for tests/selectors (e.g. { "data-usage-filter": "all" }). */
  dataAttrs?: Record<string, string | undefined>;
}

/** One radio group: the choice is its one tab stop, the arrow keys move it, and pressing it again does nothing. */
function radios<K extends string>(items: readonly { key: K; ariaLabel?: string; dataAttrs?: Record<string, string | undefined> }[], value: K, onChange: (key: K) => void) {
  const at = items.findIndex((item) => item.key === value);
  return {
    onKeyDown: arrowKeys(items.length, at, "data-segment", (i) => onChange(items[i].key)),
    radio: (i: number) => ({
      type: "button",
      role: "radio",
      "aria-checked": i === at,
      "aria-label": items[i].ariaLabel,
      "data-selected": i === at,
      "data-segment": i,
      tabIndex: i === Math.max(at, 0) ? 0 : -1,
      onClick: () => i !== at && onChange(items[i].key),
      ...items[i].dataAttrs,
    }) as const,
  };
}

export function UnderlineTabs<K extends string = string>({
  items,
  value,
  onChange,
  ariaLabel,
  size = "sm",
  className,
  wrap = false,
}: {
  items: readonly UnderlineTabItem<K>[];
  value: K;
  onChange: (key: K) => void;
  /** Accepted for caller compatibility; it is always a radio group. */
  role?: "radiogroup" | "tablist" | "group";
  ariaLabel: string;
  size?: "xs" | "sm";
  className?: string;
  wrap?: boolean;
}) {
  const tabSize =
    size === "xs"
      ? "h-7 gap-1 text-submeta leading-none"
      : "h-8 gap-1.5 text-label leading-none";

  const { onKeyDown, radio } = radios(items, value, onChange);
  const ref = useRef<HTMLDivElement>(null);
  const { box, ready } = useThumb(ref);
  return (
    <div
      ref={ref}
      role="radiogroup"
      aria-label={ariaLabel}
      onKeyDown={onKeyDown}
      className={cx(
        "relative flex items-center border-b border-line/60",
        wrap
          ? size === "xs"
            ? "flex-wrap gap-x-3 gap-y-0.5"
            : "flex-wrap gap-x-3.5 gap-y-0.5"
          : size === "xs"
            ? "gap-3 overflow-x-auto scrollbar-none"
            : "gap-3.5 overflow-x-auto scrollbar-none",
        className,
      )}
    >
      {items.map((item, i) => {
        const selected = item.key === value;
        return (
          <button
            key={item.key}
            {...radio(i)}
            className={cx(
              "relative inline-flex shrink-0 items-center justify-center whitespace-nowrap transition-colors outline-none focus-visible:text-ink pointer-coarse:min-h-11 pointer-coarse:min-w-11",
              tabSize,
              selected
                ? "font-medium text-ink"
                : item.emphasized
                  ? "text-ink-2 hover:text-ink"
                  : "text-ink-3 hover:text-ink-2",
            )}
          >
            {item.lead}
            <span>{item.label}</span>
            {item.count !== undefined && (
              <span className={cx("text-submeta font-medium tabular-nums", selected ? "text-ink-2" : "text-ink-3")}>
                {item.count}
              </span>
            )}
          </button>
        );
      })}
      {/* one line under whichever tab is chosen: it is 100 px wide and scaled to the tab, so it moves by transform alone */}
      {box && (
        <span
          aria-hidden
          data-testid="underline-bar"
          className="pointer-events-none absolute top-0 left-0 h-[1.5px] w-[100px] origin-left rounded-full bg-accent transition-transform duration-(--dur-state) ease-out-strong motion-reduce:transition-none"
          style={{ transform: `translate(${box.x}px, ${box.y + box.h - 1.5}px) scaleX(${box.w / 100})`, transition: ready ? undefined : "none" }}
        />
      )}
    </div>
  );
}

export interface FloatingSegmentItem<K extends string = string> {
  key: K;
  label: ReactNode;
  ariaLabel?: string;
  dataAttrs?: Record<string, string | undefined>;
}

export function FloatingSegment<K extends string = string>({
  items,
  value,
  onChange,
  onReselect,
  ariaLabel,
  size = "xs",
  className,
}: {
  items: readonly FloatingSegmentItem<K>[];
  value: K;
  onChange: (key: K) => void;
  ariaLabel: string;
  onReselect?: (key: K) => void;
  size?: "xs" | "sm" | "md";
  className?: string;
}) {
  const itemSize =
    size === "xs"
      ? "h-5 px-2 text-submeta leading-tight"
      : size === "sm" ? "h-6 px-2.5 text-label leading-tight"
      : "h-7 px-2.5 text-label leading-tight pointer-coarse:min-h-11 pointer-coarse:min-w-11";

  const { onKeyDown, radio } = radios(items, value, onChange);
  return (
    <SegmentedTrack role="radiogroup" label={ariaLabel} onKeyDown={onKeyDown} className={cx("inline-flex items-center gap-0.5 rounded-control p-0.5", className)} thumbClassName="rounded-chip">
      {items.map((item, i) => {
        const selected = item.key === value;
        return (
          <button
            key={item.key}
            {...radio(i)}
            onClick={selected && onReselect ? () => onReselect(item.key) : radio(i).onClick}
            className={cx(
              "touch-hit relative z-[1] inline-flex shrink-0 items-center justify-center rounded-chip whitespace-nowrap transition-colors duration-150 outline-none focus-visible:text-ink",
              itemSize,
              selected ? "font-medium text-ink" : "text-ink-3 hover:text-ink",
            )}
          >
            {item.label}
          </button>
        );
      })}
    </SegmentedTrack>
  );
}
