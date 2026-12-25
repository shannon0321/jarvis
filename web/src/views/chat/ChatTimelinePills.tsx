import { useRef } from "react";
import { t } from "../../i18n";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useAnimatedPresence } from "../../ui/motion";

/** Keep the recovery action out of the scroll layout, aligned with the danger Notice tone and explicit retry step. */
export function EarlierFailure({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div role="alert" data-notice-tone="danger" className="pointer-events-none absolute inset-x-0 top-1 z-10 flex justify-center">
      <button type="button" data-retry-earlier title={error} onClick={onRetry}
        className="touch-hit pointer-events-auto inline-flex items-center gap-1.5 rounded-full border border-line bg-float px-3 py-1 text-label font-medium text-accent-ink shadow-float hover:underline">
        <Icon name="alertCircle" size={13} className="shrink-0 text-red" />
        <span>{t("chat-chatview.earlier_failed")}</span>
      </button>
    </div>
  );
}

/** After going to a search hit: back to where the reader was when the search opened (Android ReturnChip). */
export function ReturnPill({ open, onClick }: { open: boolean; onClick: () => void }) {
  const { mounted, leaving, ref } = useAnimatedPresence(open);
  if (!mounted) return null;
  return (
    <div className="pointer-events-none absolute inset-x-0 top-3 z-10 flex justify-center">
      <div ref={ref} inert={leaving} className="motion-arrive pointer-events-auto">
        <button
          type="button"
          onClick={onClick}
          data-search-return
          className="touch-hit flex h-8 items-center gap-1.5 rounded-full bg-float px-3 py-1.5 text-label leading-none font-medium whitespace-nowrap text-ink shadow-float transition-[background-color,box-shadow,translate,scale,transform] duration-200 ease-(--ease-out-strong) hover:-translate-y-0.5 hover:bg-surface active:translate-y-0 active:scale-[0.97] motion-reduce:hover:translate-y-0"
        >
          <Icon name="arrowLeft" size={14} className="shrink-0" />
          <span className="translate-y-[0.5px]">{t("chat-chatview.search_return")}</span>
        </button>
      </div>
    </div>
  );
}

/** Away from the end: "New messages" / "Jump to bottom" over the chat's bottom edge (the reference client's JumpToBottomChip). */
export function JumpPill({ open, label, onClick, inline }: { open: boolean; label: string; onClick: () => void; /** In a row (beside the plan's pill), not over the chat. */ inline?: boolean }) {
  const { mounted, leaving, ref } = useAnimatedPresence(open);
  const keptLabel = useRef(label);
  if (open) keptLabel.current = label;
  if (!mounted) return null;
  const shownLabel = open ? label : keptLabel.current;
  return (
    <div aria-live="polite" className={inline ? "shrink-0" : "pointer-events-none absolute inset-x-0 bottom-3 z-10 flex justify-center"}>
      <div ref={ref} inert={leaving} className={cx("motion-arrive", !inline && "pointer-events-auto")}>
        <button
          type="button"
          onClick={onClick}
          aria-label={shownLabel}
          data-jump-pill
          className="touch-hit flex h-8 items-center gap-1.5 rounded-full bg-float px-3 py-1.5 text-label leading-none font-medium whitespace-nowrap text-ink shadow-float transition-[background-color,box-shadow,translate,scale,transform] duration-200 ease-(--ease-out-strong) hover:-translate-y-0.5 hover:bg-surface active:translate-y-0 active:scale-[0.97] motion-reduce:hover:translate-y-0"
        >
          <Icon name="arrowDown" size={14} className="shrink-0" />
          <span className="translate-y-[0.5px]">{shownLabel}</span>
        </button>
      </div>
    </div>
  );
}
