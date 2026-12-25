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
  // one line, centred on its words alone; a label in a span keeps room below for its letters' tails, which a cut one
  // would clip at leading-none
  const base = cx("touch-hit inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-[9px] px-3 text-meta leading-none font-medium transition-[background-color,color,box-shadow,scale,transform,opacity] duration-(--dur-touch) ease-out-strong [&>span]:leading-snug", size === "sm" ? "h-7" : "h-8");
  if (href && !disabled && !busy) {
    // an <a> is never :enabled, so the link has its own hover / press
    const links: Record<BtnTone, string> = {
      primary: "bg-ink text-page hover:opacity-90",
      accent: "bg-accent-ink text-page hover:opacity-90",
      secondary: "bg-field text-ink shadow-[inset_0_0_0_1px_var(--line)] hover:bg-hover-2 hover:shadow-[inset_0_0_0_1px_var(--line-strong)]",
      quiet: "text-ink-2 hover:bg-hover hover:text-ink",
      danger: "bg-danger-fill text-white hover:opacity-90",
    };
    return (
      <a href={href} target="_blank" rel="noopener noreferrer" title={title} data-testid={testId} onClick={onClick} className={cx(base, "motion-safe:active:scale-[0.98]", links[tone], className)}>
        {icon ? <Icon name={icon} size={14} /> : null}
        {children}
      </a>
    );
  }
  const tones: Record<BtnTone, string> = {
    primary: "bg-ink text-page enabled:hover:opacity-90",
    accent: "bg-accent-ink text-page enabled:hover:opacity-90",
    secondary: "bg-field text-ink shadow-[inset_0_0_0_1px_var(--line)] enabled:hover:bg-hover-2 enabled:hover:shadow-[inset_0_0_0_1px_var(--line-strong)] dark:disabled:bg-transparent dark:disabled:text-ink-3 dark:disabled:shadow-none",
    quiet: "text-ink-2 enabled:hover:bg-hover enabled:hover:text-ink",
    danger: "bg-danger-fill text-white enabled:hover:opacity-90",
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
