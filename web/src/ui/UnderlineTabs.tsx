import type { ReactNode } from "react";
import { cx } from "./atoms";
import { arrowKeys } from "./radio-keys";
import { SegmentedTrack } from "./Segmented";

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
      ? "gap-1 py-1.5 text-submeta leading-none"
      : "gap-1.5 py-2 text-label leading-none";

  const { onKeyDown, radio } = radios(items, value, onChange);
  return (
    <div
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
              "touch-hit relative inline-flex shrink-0 items-center whitespace-nowrap transition-colors duration-150 outline-none focus-visible:text-ink max-sm:min-h-11 max-sm:flex-wrap max-sm:content-end",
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
            {selected && <span aria-hidden className="absolute inset-x-0 bottom-0 h-[1.5px] rounded-full bg-accent" />}
          </button>
        );
      })}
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
  ariaLabel,
  size = "xs",
  className,
}: {
  items: readonly FloatingSegmentItem<K>[];
  value: K;
  onChange: (key: K) => void;
  ariaLabel: string;
  size?: "xs" | "sm";
  className?: string;
}) {
  const itemSize =
    size === "xs"
      ? "px-2 py-1 text-submeta leading-none"
      : "px-2.5 py-1.5 text-label leading-none";

  const { onKeyDown, radio } = radios(items, value, onChange);
  return (
    <SegmentedTrack role="radiogroup" label={ariaLabel} onKeyDown={onKeyDown} className={cx("inline-flex items-center gap-0.5 rounded-control p-0.5", className)} thumbClassName="rounded-[7px]">
      {items.map((item, i) => {
        const selected = item.key === value;
        return (
          <button
            key={item.key}
            {...radio(i)}
            className={cx(
              "touch-hit relative z-[1] inline-flex shrink-0 items-center justify-center rounded-[7px] whitespace-nowrap transition-colors duration-150 outline-none focus-visible:text-ink",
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
