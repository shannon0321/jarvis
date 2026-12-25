import { cx } from "./cx";

/** The one on/off switch, iOS-style (#3675): a terracotta or grey track and a white knob with a soft shadow and no ring
 *  (`--switch-on`, `--switch-off`, `--shadow-knob`). The `switch` class gives it a pill-shaped ring on keyboard focus only. */
export function Switch({ on, onChange, disabled, label, className, describedBy, title }: { on: boolean; onChange: (on: boolean) => void; disabled?: boolean; label: string; className?: string; describedBy?: string; title?: string }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      onClick={() => onChange(!on)}
      disabled={disabled}
      aria-label={label}
      aria-describedby={describedBy}
      title={title}
      className={cx("switch touch-hit relative inline-flex h-[22px] w-[38px] shrink-0 items-center rounded-full transition-colors duration-200 ease-out-strong disabled:opacity-50", on ? "bg-switch-on" : "bg-switch-off", className)}
    >
      <span
        aria-hidden
        className="absolute left-[2px] size-[18px] rounded-full bg-white shadow-knob transition-transform duration-[220ms]"
        style={{ transform: on ? "translateX(16px)" : "translateX(0)", transitionTimingFunction: "cubic-bezier(0.34, 1.32, 0.64, 1)" }}
      />
    </button>
  );
}
