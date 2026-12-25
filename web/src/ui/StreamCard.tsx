// Shared compact stream card primitives (DESIGN_SYSTEM.md 3.2):
// Re-exports CardFrame + StreamSettledBar from ./CardFrame, and defines AgentLinkCard + StreamCardGroup lazily.
import type { ReactNode } from "react";
import { cx } from "./atoms";
import { CARD_SURFACE } from "./CardFrame";
import { Icon } from "./icons";

export { CARD_SURFACE, CardFrame, StreamSettledBar, type CardFrameProps, type CardKind, type SettledBadge, type StreamSettledBarProps } from "./CardFrame";

export function StreamCardGroup({ children, data }: { children: ReactNode; data?: Record<string, string | number | undefined> }) {
  return (
    <div className="flex w-full min-w-0 flex-col gap-1.5" {...data}>
      {children}
    </div>
  );
}

const cardSurface = CARD_SURFACE;
const cardHeader = "flex w-full min-w-0 gap-2.5 px-3 py-2 text-left";
const cardAction = "group/linkcard cursor-pointer focus-ring-inset transition-colors duration-150 hover:bg-hover/65 [@media(pointer:coarse)]:min-h-11 motion-reduce:transition-none";

export interface AgentLinkCardProps {
  /** Leading 24×24 tile content (AgentMark / SessionMark or a 13px semantic glyph). */
  lead: ReactNode;
  /** Target Agent session or task title. */
  title: string;
  wrapTitle?: boolean;
  jumpIcon?: "arrowUpRight" | "chevronRight";
  /** Trailing status mark + word before the jump arrow. */
  status?: ReactNode;
  /** Optional custom second-line content (e.g. start failure recovery instructions). */
  detail?: ReactNode;
  /** Opens the target Agent session or task. Absent when the card is non-interactive. */
  onClick?: () => void;
  tooltip?: string;
  ariaLabel?: string;
  current?: boolean;
  data?: Record<string, string | undefined>;
}

export function AgentLinkCard({
  lead,
  title,
  wrapTitle,
  jumpIcon = "arrowUpRight",
  status,
  detail,
  onClick,
  tooltip,
  ariaLabel,
  current,
  data,
}: AgentLinkCardProps) {
  const interactive = Boolean(onClick);
  const headContent = (
    <>
      <span
        className={cx(
          "flex size-6 shrink-0 items-center justify-center rounded-chip bg-field text-ink-2 transition-colors duration-150 group-hover/linkcard:text-ink motion-reduce:transition-none",
          Boolean(detail) && "mt-0.5",
        )}
      >
        {lead}
      </span>
      <span className="min-w-0 flex-1">
        <span className={cx("block min-w-0 text-meta font-medium text-ink", wrapTitle ? "[overflow-wrap:anywhere]" : "truncate")}>{title}</span>
        {detail && <span className="mt-1 block min-w-0 text-label leading-snug text-ink-2">{detail}</span>}
      </span>
      {(status || interactive) && (
        <span className={cx("ml-auto flex shrink-0 items-center gap-1.5 pl-1", Boolean(detail) && "mt-0.5")}>
          {status}
          {interactive && (
            <Icon
              name={jumpIcon}
              size={13}
              className="shrink-0 text-ink-3 transition-[color,transform] duration-(--dur-state) ease-(--ease-out-strong) group-hover/linkcard:text-ink motion-reduce:transition-none"
            />
          )}
        </span>
      )}
    </>
  );

  const shell = cx(cardHeader, cardSurface, detail ? "items-start" : "items-center");
  if (!interactive) return <div {...data} className={shell}>{headContent}</div>;
  return (
    <button
      type="button"
      {...data}
      title={tooltip ?? title}
      aria-label={ariaLabel}
      aria-current={current || undefined}
      onClick={onClick}
      className={cx(shell, cardAction, current !== undefined && "ring-1 ring-inset ring-transparent transition-[background-color,color,box-shadow] aria-[current=true]:bg-accent-tint/70 aria-[current=true]:ring-accent/35")}
    >
      {headContent}
    </button>
  );
}

/** Connected stream rows share a single surface and use inset focus rings. */
export function StreamCardPanel({ children }: { children: ReactNode }) {
  return <div className="mt-2 min-w-0 divide-y divide-line overflow-clip rounded-card bg-surface shadow-card">{children}</div>;
}
