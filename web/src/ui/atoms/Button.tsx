import { cx } from "./cx";
import { Icon, type IconName } from "../icons";
import { CopyMark, RefreshMark } from "../icons/IconTurn";
import { Spinner } from "./Loading";

type BtnTone = "primary" | "secondary" | "quiet" | "danger" | "accent";

export function Button({
  children,
  tone = "secondary",
  onClick,
  disabled,
  type = "button",
  className = "",
  icon,
  busy,
  title,
  href,
  expanded,
  testId,
  size,
  ref,
  ...aria
}: {
  children: React.ReactNode;
  tone?: BtnTone;
  onClick?: () => void;
  disabled?: boolean;
  type?: "button" | "submit";
  className?: string;
  icon?: IconName;
  busy?: boolean;
  title?: string;
  /** Opens this in a new tab, as a link (noopener, noreferrer: the page gets no handle on this one, nor its address). */
  href?: string;
  /** A button that shows or hides something: whether it is shown (aria-expanded). */
  expanded?: boolean;
  /** The id of what it shows or hides. */
  "aria-controls"?: string;
  /** A fuller name for screen readers, starting with the visible words, as "Show 2 more in Export". */
  "aria-label"?: string;
  /** `data-testid`, for the tests and screenshot scripts that press it. */
  testId?: string;
  [key: `data-${string}`]: string | boolean | undefined;
  /** "sm": 28 px tall (a row of actions inside a card, as the error notice's). A height in `className` does not win
   *  over the 32 px one here: the classes are joined, not merged, and the stylesheet's order decides. */
  size?: "sm";
  /** The button, for a page that hands the focus back to it (not the link's: `href` draws an <a>). */
  ref?: React.Ref<HTMLButtonElement>;
}) {
  // one line, centred on its words alone, at leading-tight: a line box of the words' own size rounds them off the middle
  // on CJK fonts. A label that is cut takes leading-snug, or it would lose its letters' tails. The side with a glyph has
  // 2 px less padding: a glyph already has air of its own
  const lead = Boolean(icon || busy);
  const base = cx(
    "touch-hit inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap text-meta leading-tight font-medium transition-[background-color,color,box-shadow,scale,transform,opacity] duration-(--dur-touch) ease-out-strong [&_.truncate]:leading-snug",
    size === "sm" ? "h-7 rounded-[7px]" : "h-8 rounded-control",
    size === "sm" ? (lead ? "pl-2 pr-2.5" : "px-2.5") : lead ? "pl-2.5 pr-3" : "px-3",
  );
  if (href && !disabled && !busy) {
    // an <a> is never :enabled, so the link has its own hover / press
    const links: Record<BtnTone, string> = {
      primary: "bg-ink text-page hover:bg-(--ink-hover) active:bg-(--ink-active)",
      accent: "bg-accent-ink text-page hover:opacity-90 active:opacity-80",
      secondary: "bg-(--btn-bg) text-ink shadow-[inset_0_0_0_1px_var(--btn-border)] hover:bg-(--btn-bg-hover) hover:shadow-[inset_0_0_0_1px_var(--btn-border-hover)] active:bg-(--btn-bg-active)",
      quiet: "text-ink-2 hover:bg-hover hover:text-ink active:bg-hover-2",
      danger: "bg-danger-fill text-white hover:opacity-90 active:opacity-80",
    };
    return (
      <a href={href} target="_blank" rel="noopener noreferrer" title={title} data-testid={testId} onClick={onClick} className={cx(base, "motion-safe:active:scale-[0.98]", links[tone], className)}>
        {icon ? <Icon name={icon} size={14} /> : null}
        {children}
      </a>
    );
  }
  const tones: Record<BtnTone, string> = {
    primary: "bg-ink text-page enabled:hover:bg-(--ink-hover) enabled:active:bg-(--ink-active)",
    accent: "bg-accent-ink text-page enabled:hover:opacity-90 enabled:active:opacity-80",
    secondary: "bg-(--btn-bg) text-ink shadow-[inset_0_0_0_1px_var(--btn-border)] enabled:hover:bg-(--btn-bg-hover) enabled:hover:shadow-[inset_0_0_0_1px_var(--btn-border-hover)] enabled:active:bg-(--btn-bg-active) disabled:shadow-[inset_0_0_0_1px_var(--line)]",
    quiet: "text-ink-2 enabled:hover:bg-hover enabled:hover:text-ink enabled:active:bg-hover-2",
    danger: "bg-danger-fill text-white enabled:hover:opacity-90 enabled:active:opacity-80",
  };
  return (
    <button
      {...aria}
      ref={ref}
      type={type}
      title={title}
      disabled={disabled || busy}
      // the spinner is aria-hidden, so without this a busy button just reads as disabled
      aria-busy={busy || undefined}
      aria-expanded={expanded}
      data-testid={testId}
      onClick={onClick}
      className={cx(
        base,
        "motion-safe:enabled:active:scale-[0.98] disabled:opacity-45",
        tones[tone],
        className,
      )}
    >
      {icon === "retry" ? <RefreshMark busy={busy} size={14} /> : busy ? <Spinner /> : icon === "copy" ? <CopyMark size={14} /> : icon ? <Icon name={icon} size={14} /> : null}
      {children}
    </button>
  );
}
