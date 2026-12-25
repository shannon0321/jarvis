// Ported from cindy's components/ui/error-notice.tsx (Apache-2.0) and modified; see NOTICE.
// Unified three-tone Notice surface (DESIGN_SYSTEM.md 3.2 & 3.8): info (neutral), attention (amber mark), danger (red mark).
// Always uses a neutral ground (border-line, bg-surface; bg-inset in a card), never a full-card orange or red fill; pairs the message
// with an explicit next-step action and optional collapsible details or dismiss control. ErrorNotice defaults to tone="danger".
import { useState, type HTMLAttributes, type ReactNode } from "react";
import { Button, cx } from "./atoms";
import { Icon, type IconName } from "./icons";
import { Chevron } from "./icons/IconTurn";
import { t } from "../i18n";

export type NoticeTone = "info" | "attention" | "danger";

const TONE_STYLE: Record<NoticeTone, { icon: IconName; color: string }> = {
  info: { icon: "info", color: "text-ink-3" },
  attention: { icon: "warning", color: "text-attention" },
  danger: { icon: "alertCircle", color: "text-red" },
};

export type NoticeProps = {
  /** Visual severity: neutral info, warm amber attention, or red failure/danger. */
  tone?: NoticeTone;
  /** Single-row dock layout that wraps cleanly on narrow screens. */
  compact?: boolean;
  /** What happened, in plain words. */
  message: ReactNode;
  /** What helps, or what is safe. */
  description?: ReactNode;
  /** Next-step controls, in order; the row is not drawn when there are none and no details. */
  actions?: ReactNode;
  /** What only someone digging needs (raw errors, ids): folded until details is toggled. */
  details?: ReactNode;
  detailsLabel?: string;
  hideDetailsLabel?: string;
  /** Replaces the default tone mark when a caller needs a specific glyph. */
  icon?: ReactNode;
  /** A ✕ at the top end that puts the notice away; the caller decides what that means. */
  onDismiss?: () => void;
  /** The ✕'s spoken label and hover text. */
  dismissLabel?: string;
  dismissDisabled?: boolean;
  role?: "status" | "alert" | "note";
  className?: string;
} & Omit<HTMLAttributes<HTMLDivElement>, "children" | "role" | "className">;

export function Notice({
  tone = "info",
  compact = false,
  message,
  description,
  actions,
  details,
  detailsLabel,
  hideDetailsLabel,
  icon,
  onDismiss,
  dismissLabel,
  dismissDisabled,
  className,
  ...rest
}: NoticeProps) {
  const [open, setOpen] = useState(false);
  const spec = TONE_STYLE[tone];
  const close = dismissLabel ?? t("ui-errornotice.dismiss");
  // The mark is centred on the first line of the words (both sizes have 20 px lines), however many lines follow.
  const mark = (
    <span aria-hidden className={cx("flex h-5 shrink-0 items-center", spec.color)}>
      {icon ?? <Icon name={spec.icon} size={compact ? 14 : 16} />}
    </span>
  );
  const words = (
    <div className={cx("min-w-0 flex-1", compact && Boolean(details) && "flex flex-wrap items-center gap-x-3")}>
      <div className={cx(compact ? "text-label" : "text-meta", "leading-5 [overflow-wrap:anywhere] text-ink")}>{message}</div>
      {description && <div className={cx(compact ? "mt-0.5 basis-full leading-snug" : "mt-1 leading-5", "text-label text-ink-2")}>{description}</div>}
      {/* a bar has no row of its own for it: it stands after what happened, and the actions keep their place */}
      {compact && details && (
        <>
          <button type="button" aria-expanded={open} onClick={() => setOpen((o) => !o)} className="touch-hit flex items-center gap-1 font-medium leading-5 whitespace-nowrap text-ink-2 transition-colors hover:text-ink">
            <Chevron open={open} size={11} />
            {open ? (hideDetailsLabel ?? t("ui-errornotice.hide_details")) : (detailsLabel ?? t("ui-errornotice.details"))}
          </button>
          {open && <div className="mt-0.5 basis-full leading-snug text-ink-2 [overflow-wrap:anywhere]" data-error-details>{details}</div>}
        </>
      )}
      {!compact && (
        <>
          <div className="mt-2 flex flex-wrap items-center gap-2 empty:hidden">
            {actions}
            {details && (
              <Button tone="quiet" size="sm" className="touch-hit" expanded={open} onClick={() => setOpen((o) => !o)}>
                <Chevron open={open} />
                {open ? (hideDetailsLabel ?? t("ui-errornotice.hide_details")) : (detailsLabel ?? t("ui-errornotice.details"))}
              </Button>
            )}
          </div>
          {details && open && <div className="mt-2" data-error-details>{details}</div>}
        </>
      )}
    </div>
  );
  return (
    <div
      {...rest}
      data-notice
      data-notice-tone={tone}
      className={cx(
        // In a card or dialog (bg-surface) a notice steps in to bg-inset, so that it has an edge in dark; a bare one (bg-transparent) stays bare.
        "flex gap-2 rounded-card border border-line bg-surface [.bg-surface_&:not(.bg-transparent)]:bg-inset",
        compact ? "flex-wrap items-center gap-y-1.5 px-3 py-2 text-label" : "items-start p-3",
        className,
      )}
    >
      {compact ? <div className="flex min-w-0 flex-1 basis-46 items-start gap-2">{mark}{words}</div> : <>{mark}{words}</>}
      {compact && actions && <div className="flex shrink-0 flex-wrap items-center gap-1.5">{actions}</div>}
      {onDismiss && (
        <button
          type="button"
          onClick={onDismiss}
          disabled={dismissDisabled}
          aria-label={close}
          title={close}
          data-error-dismiss
          className={cx(
            "touch-hit",
            !compact && "-mt-1 -mr-1",
            "flex size-7 shrink-0 items-center justify-center rounded-full text-ink-2 transition-colors hover:bg-hover hover:text-ink disabled:opacity-40",
          )}
        >
          <Icon name="x" size={14} />
        </button>
      )}
    </div>
  );
}

/** Failure notice (danger tone default) keeping data-error-notice for existing callers and tests. */
export function ErrorNotice({ tone = "danger", ...props }: NoticeProps) {
  return <Notice data-error-notice tone={tone} {...props} />;
}

/** The raw error inside a notice's details: its own scrolling well, every character kept. */
export function ErrorDetailsText({ text }: { text: string }) {
  return <pre className="max-h-40 overflow-auto rounded-control bg-inset p-2 font-mono text-label leading-5 break-all whitespace-pre-wrap text-ink-2">{text}</pre>;
}
