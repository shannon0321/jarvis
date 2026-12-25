import { cx } from "./cx";
import { Icon, NavIcon, type IconName } from "../icons";
import { CopyMark, RefreshMark } from "../icons/IconTurn";

export function IconButton({
  icon,
  nav,
  label,
  onClick,
  onKeyDown,
  active,
  size = 28,
  className = "",
  disabled,
  busy,
  iconSize = 15,
  pressed,
  buttonRef,
}: {
  icon: IconName;
  /** It leads to a place of the app, and is drawn as the sidebar draws one. */
  nav?: boolean;
  label: string;
  onClick?: (e: React.MouseEvent<HTMLElement>) => void;
  onKeyDown?: React.KeyboardEventHandler<HTMLButtonElement>;
  active?: boolean;
  size?: number;
  className?: string;
  disabled?: boolean;
  /** What it was pressed for is on its way: it takes no second press, and an arrow that refreshes goes on turning. */
  busy?: boolean;
  iconSize?: number;
  /** A button that turns a mode on and off: whether it is on (aria-pressed, drawn as `active`). */
  pressed?: boolean;
  /** The button itself (not forwarded through `ref`: these buttons are plain, and a named prop keeps the call sites explicit). */
  buttonRef?: React.Ref<HTMLButtonElement>;
}) {
  return (
    <button
      type="button"
      ref={buttonRef}
      aria-label={label}
      aria-pressed={pressed}
      title={label}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      onClick={onClick}
      onKeyDown={onKeyDown}
      className={cx(
        "touch-hit flex shrink-0 items-center justify-center rounded-control transition-[background-color,color,scale,transform] duration-(--dur-touch) ease-out-strong motion-safe:enabled:active:scale-[0.94] disabled:opacity-40",
        active || pressed ? "bg-hover text-ink" : "text-ink-3 enabled:hover:bg-hover enabled:hover:text-ink",
        className,
      )}
      style={{ width: size, height: size }}
    >
      {nav ? <NavIcon name={icon} /> : icon === "copy" ? <CopyMark size={iconSize} /> : icon === "retry" ? <RefreshMark busy={busy} size={iconSize} /> : <Icon name={icon} size={iconSize} />}
    </button>
  );
}
