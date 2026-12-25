import { t } from "../../i18n";
import { BUSY_MOTION, spinStyle } from "../../lib/busy-motion";
import { cx } from "./cx";

// A light sweep across a label: work in progress.
export function Shimmer({ children, className = "" }: { children: React.ReactNode; className?: string }) {
  return (
    <span
      className={`bg-clip-text text-transparent ${BUSY_MOTION} ${className}`}
      style={{
        backgroundImage: "linear-gradient(90deg, var(--ink-3) 28%, var(--ink) 50%, var(--ink-3) 72%)",
        backgroundSize: "200% 100%",
        animation: "shimmer-text 1.65s linear infinite",
      }}
    >
      {children}
    </span>
  );
}

// role=status: a polite live region, so a screen reader reads the label when the loader appears
export function Loading({ label = t("common.loading") }: { label?: string }) {
  return (
    <div role="status" className="flex items-center gap-2.5">
      <Spinner size={15} />
      <Shimmer className="text-[13px] font-medium">{label}</Shimmer>
    </div>
  );
}

/** Turns with the page's clock from the moment it is drawn, so that one taking another's place goes on from its angle. */
function inStep(el: HTMLElement | null) {
  for (const turn of el?.getAnimations?.() ?? []) if (turn.playState === "running") turn.startTime = 0;
}

// Working blue, as the status mark's arc; inside a button it keeps the button's colour. `:where` leaves any colour a
// caller sets in charge. `still`: the mark without its turning, for work that has recorded nothing for a while.
export function Spinner({ size = 12, className = "", still }: { size?: number; className?: string; still?: boolean }) {
  return (
    <span
      ref={still ? undefined : inStep}
      aria-hidden
      data-spinner={still ? "still" : ""}
      className={cx("inline-flex shrink-0 items-center justify-center border-t-ink-2 [:where(&:not(button_*))]:text-status-working", !still && BUSY_MOTION, className)}
      style={{ width: size, height: size, ...(still ? {} : spinStyle(850)) }}
    >
      <svg width={size} height={size} viewBox="0 0 18 18" fill="none" shapeRendering="geometricPrecision" className="block size-full">
        <circle cx="9" cy="9" r="7" stroke="currentColor" strokeOpacity="0.2" strokeWidth="2.1" />
        <circle cx="9" cy="9" r="7" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" pathLength={100} strokeDasharray="30 70" />
      </svg>
    </span>
  );
}
