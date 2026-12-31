// Unified neutral card shell (CardFrame) and single-line settled gray bar (StreamSettledBar).
// Kept separate from StreamCard's heavier AgentLinkCard so eager chat frames stay minimal on first paint.
import { type CSSProperties, type FocusEventHandler, type KeyboardEventHandler, type ReactNode, type Ref } from "react";
import { hanLang } from "../lib/fonts";
import { t } from "../i18n";
import { clock } from "../lib/format";
import { cx, Spinner } from "./atoms";
import { Icon } from "./icons";
import { Chevron } from "./icons/IconTurn";

export const CARD_SURFACE = "rounded-card bg-surface shadow-card";

export type CardKind = "ask" | "receipt" | "notice";

export interface CardFrameProps {
  kind?: CardKind;
  as?: "div" | "article" | "section";
  identity?: ReactNode;
  identityTrailing?: ReactNode;
  identityClassName?: string;
  title?: ReactNode;
  titleRef?: Ref<HTMLDivElement>;
  reason?: ReactNode;
  reasonData?: Record<string, string | undefined>;
  children?: ReactNode;
  evidence?: ReactNode;
  evidenceLabel?: string;
  evidenceTestId?: string;
  actions?: ReactNode;
  actionsBar?: boolean;
  actionsRef?: Ref<HTMLDivElement>;
  actionsClassName?: string;
  actionsData?: Record<string, string | undefined>;
  scrollBody?: boolean;
  bodyClassName?: string;
  endRef?: Ref<HTMLDivElement>;
  rootRef?: (el: HTMLElement | null) => void;
  className?: string;
  style?: CSSProperties;
  role?: string;
  tabIndex?: number;
  ariaLabel?: string;
  onKeyDown?: KeyboardEventHandler<HTMLElement>;
  onFocus?: FocusEventHandler<HTMLElement>;
  onBlur?: FocusEventHandler<HTMLElement>;
  data?: Record<string, string | boolean | undefined>;
}

/** Unified 4-part card skeleton: identity row -> full wrapping title + reason -> collapsible evidence -> actions. */
export function CardFrame({
  kind = "ask",
  as: Tag = "div",
  identity,
  identityTrailing,
  identityClassName,
  title,
  titleRef,
  reason,
  reasonData,
  children,
  evidence,
  evidenceLabel,
  evidenceTestId,
  actions,
  actionsBar = false,
  actionsRef,
  actionsClassName,
  actionsData,
  scrollBody = false,
  bodyClassName,
  endRef,
  rootRef,
  className,
  style,
  role,
  tabIndex,
  ariaLabel,
  onKeyDown,
  onFocus,
  onBlur,
  data,
}: CardFrameProps) {
  return (
    <Tag
      ref={rootRef}
      {...data}
      data-card-frame={kind}
      role={role}
      tabIndex={tabIndex}
      aria-label={ariaLabel}
      onKeyDown={onKeyDown}
      onFocus={onFocus}
      onBlur={onBlur}
      style={style}
      className={cx("min-w-0", CARD_SURFACE, className)}
    >
      <div
        data-docked-card-scroll={scrollBody || undefined}
        data-scroll-box={scrollBody || undefined}
        className={cx("px-3 py-2.5", scrollBody && "min-h-0 overflow-y-auto scroll-p-ring", bodyClassName)}
      >
        {(identity || identityTrailing || title) && (
          <div data-card-frame-head="" className={cx("flex min-w-0 items-start justify-between gap-2", identityClassName)}>
            <div className="min-w-0 flex-1">
              {identity}
              {title && (
                <div ref={titleRef} lang={hanLang(title)} data-card-frame-title className="text-meta font-medium leading-snug whitespace-pre-wrap break-words text-ink [overflow-wrap:anywhere]">
                  {title}
                </div>
              )}
            </div>
            {identityTrailing}
          </div>
        )}
        {reason && (
          <p lang={hanLang(reason)} data-card-frame-reason {...reasonData} className="mt-1 text-label leading-relaxed whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">
            {reason}
          </p>
        )}
        {children}
        {evidence && (
          <details data-card-evidence data-testid={evidenceTestId} className="group/evidence mt-2 text-label text-ink-3">
            <summary className="touch-hit flex w-fit cursor-pointer list-none items-center gap-1 font-medium text-ink-2 select-none hover:text-ink [&::-webkit-details-marker]:hidden">
              {evidenceLabel ?? t("ui-errornotice.details")}
              <Chevron from="down" className="text-ink-3 group-open/evidence:[--turn:180deg]" />
            </summary>
            <div className="mt-1.5">{evidence}</div>
          </details>
        )}
        {actions && !actionsBar && (
          <div ref={actionsRef} data-card-frame-actions="" {...actionsData} className={cx("mt-2 flex min-w-0 flex-wrap items-center justify-between gap-2 border-t border-line pt-2", actionsClassName)}>
            {actions}
          </div>
        )}
        {endRef && <div ref={endRef} aria-hidden className="h-0" />}
      </div>
      {actions && actionsBar && (
        <div ref={actionsRef} data-card-frame-actions="" {...actionsData} className={cx(actionsClassName, "flex items-center justify-between gap-2 border-t border-line bg-inset px-3 py-1.5")}>
          {actions}
        </div>
      )}
    </Tag>
  );
}

export interface SettledBadge {
  label?: string;
  value: string;
}

export interface StreamSettledBarProps {
  label: string;
  summary?: string;
  time?: string | number;
  badges?: SettledBadge[];
  tone?: "settled" | "pending" | "failed" | "managed";
  note?: string;
  action?: ReactNode;
  expanded?: boolean;
  onToggleExpand?: () => void;
  expandLabel?: string;
  data?: Record<string, string | undefined>;
  className?: string;
}

export function StreamSettledBar({
  label,
  summary,
  time,
  badges,
  tone = "settled",
  note,
  action,
  expanded,
  onToggleExpand,
  expandLabel,
  data,
  className,
}: StreamSettledBarProps) {
  const icon = tone === "pending"
    ? <Spinner size={12} className="shrink-0 text-ink-3" />
    : <Icon name={tone === "failed" ? "alertCircle" : tone === "managed" ? "clock" : "check"} size={12} className={cx("shrink-0", tone === "failed" ? "text-red" : tone === "managed" ? "text-ink-3" : "text-ink-2")} />;
  const stamp = time !== undefined ? clock(time) : "";
  const trailingNote = [note, stamp].filter(Boolean).join(" · ");
  const hasBadges = Boolean(badges?.length);
  const surface = tone === "failed" ? CARD_SURFACE : "rounded-card bg-inset shadow-hairline";
  const inner = (
    <>
      <span className={cx("flex shrink-0 items-center gap-1.5", hasBadges && "self-start pt-0.5")}>
        {icon}
        <span className={cx("shrink-0 text-label font-medium whitespace-nowrap", tone === "failed" ? "text-red" : "text-ink-2")}>
          {label}
        </span>
      </span>
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
        {summary && <span className="max-w-full min-w-0 truncate text-label font-medium text-ink" title={summary}>{summary}</span>}
        {hasBadges && (
          <span className="flex min-w-0 flex-wrap items-center gap-1">
            {badges!.map((b, i) => (
              <span key={i} title={b.label ? `${b.label}: ${b.value}` : b.value} className="inline-flex max-w-48 min-w-0 items-center gap-1 rounded-chip bg-surface px-1.5 py-px text-submeta text-ink-2 shadow-hairline">
                {b.label && <span className="shrink-0 text-ink-3">{b.label}:</span>}
                <span className="truncate font-medium text-ink">{b.value}</span>
              </span>
            ))}
          </span>
        )}
      </span>
      <span className={cx("ml-auto flex shrink-0 items-center gap-1.5 pl-1", hasBadges && "self-start pt-0.5")}>
        {trailingNote && <span data-settled-time={stamp || undefined} className="truncate text-submeta text-ink-3 tabular-nums">{trailingNote}</span>}
        {action}
        {onToggleExpand && <Chevron open={expanded} from="down" className="text-ink-3" />}
      </span>
    </>
  );

  const base = cx("flex min-h-8.5 w-full min-w-0 items-center gap-2 px-3 py-1.5", surface, className);
  if (onToggleExpand && !action) {
    return (
      <button type="button" role="status" aria-expanded={expanded} aria-label={expandLabel ?? label} onClick={onToggleExpand} data-settled-bar={tone} {...data}
        className={cx(base, "cursor-pointer text-left focus-ring-inset transition-colors duration-150 hover:bg-hover/65 [@media(pointer:coarse)]:min-h-11 motion-reduce:transition-none")}>
        {inner}
      </button>
    );
  }
  return <div role="status" data-settled-bar={tone} {...data} className={base}>{inner}</div>;
}
