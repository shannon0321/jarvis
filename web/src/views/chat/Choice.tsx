// Shared option row syntax used across chat questions, Needs-you decisions, and to-do answer panels.
import { optionDisplay } from "../../lib/tool-detail";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { RecommendedTag } from "../../ui/RecommendedTag";

/** A digit the card's own keys pick (lib/card-keys.ts), drawn on an option. */
export function DigitHint({ n }: { n: number }) {
  return <span aria-hidden data-key-hint className="mt-[2px] flex size-4 shrink-0 items-center justify-center rounded-chip bg-field font-mono text-submeta text-ink-2 shadow-hairline tabular-nums">{n}</span>;
}

/** The digit an option is chosen by, which is its mark too: filled once it is chosen, and `tick`, a tick in the digit's place. */
export function KeyMark({ n, on, danger, tick }: { n: number; on: boolean; danger?: boolean; tick?: boolean }) {
  return <span aria-hidden data-key-hint data-choice-mark data-danger={danger || undefined} className={cx("mt-px flex size-4.5 shrink-0 items-center justify-center rounded-full font-mono text-submeta tabular-nums transition-colors duration-200", on ? danger ? "bg-danger-fill text-white" : "bg-ink text-canvas" : "text-ink-2 shadow-[inset_0_0_0_1.5px_var(--line-strong)]")}>
    {on && tick ? <Icon name="check" size={11} /> : n}
  </span>;
}

export function Choice({
  on,
  multi,
  label,
  desc,
  pick,
  recommended,
  danger = false,
  wrap = true,
  hint,
  disabled = false,
  tick = false,
  marker = false,
  testId,
  ariaExpanded,
  data,
  labelData,
  onClick,
}: {
  on: boolean;
  multi?: boolean;
  label: string;
  desc?: string;
  /** The assistant recommends it (`delegate.recommend`). */
  pick?: boolean;
  /** Explicit recommendation tag from a structured decision card. */
  recommended?: boolean;
  /** Destructive choice styling (red mark/text only, neutral row surface). */
  danger?: boolean;
  /** Wraps long multi-clause labels cleanly without truncation. */
  wrap?: boolean;
  /** Digit shortcut shown beside the option. */
  hint?: number;
  disabled?: boolean;
  /** Chosen, it has a tick in place of its digit or its dot. */
  tick?: boolean;
  /** Marks guarded answers for tap-guard. */
  marker?: boolean;
  testId?: string;
  ariaExpanded?: boolean;
  data?: Record<string, string | undefined>;
  labelData?: Record<string, string | undefined>;
  onClick: () => void;
}) {
  const shown = optionDisplay(label);
  const showRecommended = Boolean(recommended || shown.recommended);
  // the digit that picks one of several is its mark too, filled once chosen
  const numbered = hint !== undefined && !multi;
  const chosen = danger ? "bg-danger-fill text-white" : "bg-ink text-canvas";
  return (
    <button
      type="button"
      aria-pressed={on}
      aria-expanded={ariaExpanded}
      data-testid={testId}
      disabled={disabled}
      onClick={onClick}
      {...(marker ? { "data-tap-answer": "" } : {})}
      data-recommended={showRecommended || pick || undefined}
      {...data}
      className={cx(
        "touch-hit -mx-2 flex min-h-8 w-[calc(100%+1rem)] min-w-0 items-start gap-2 rounded-control px-2 py-1.5 pointer-coarse:min-h-11 pointer-coarse:py-3 text-left transition-[background-color,color,opacity] duration-100 enabled:hover:bg-hover",
        // while the answer is on its way what was chosen stays plain to see
        on ? "bg-hover/70" : "disabled:opacity-40",
      )}
    >
      {numbered ? <KeyMark n={hint} on={on} danger={danger} tick={tick} /> : <>
        {hint !== undefined && <DigitHint n={hint} />}
        <span
          data-choice-mark
          data-danger={danger || undefined}
          className={cx(
            "mt-[3px] flex size-3.5 shrink-0 items-center justify-center transition-colors duration-200",
            multi ? "rounded-[4px]" : "rounded-full",
            on ? chosen : "text-transparent shadow-[inset_0_0_0_1.5px_var(--line-strong)]",
          )}
        >
          {multi || tick ? <Icon name="check" size={10} /> : <span className="size-1.5 rounded-full bg-canvas transition-transform duration-200" style={{ transform: on ? "scale(1)" : "scale(0)" }} />}
        </span>
      </>}
      <span className="min-w-0 flex-1">
        <span className={cx("block min-w-0 text-meta leading-snug transition-colors", danger ? "text-red" : on ? "font-medium text-ink" : "text-ink-2")}>
          <span {...labelData} className={cx(wrap && "whitespace-normal break-words [overflow-wrap:anywhere]")}>
            {shown.text}
          </span>
          {showRecommended && <RecommendedTag />}
          {pick && <RecommendedTag assistant />}
        </span>
        {desc && <span className="mt-0.5 block whitespace-pre-wrap break-words text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">{desc}</span>}
      </span>
    </button>
  );
}
