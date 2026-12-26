import { t } from "../../i18n";
import { Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import type { UIAction } from "../../lib/extension-ui";
import type { CodeHandlers } from "./CodeViews";
import type { GapDirection } from "./diff-projection";

/** The bar over lines hidden between hunks: show 20 more below the hunk before, above the one after, or all. */
export function GapBar({ hidden, first, last, header, loading, onShow }: { hidden: number; first: boolean; last: boolean; header?: string; loading: boolean; onShow: (d: GapDirection) => void }) {
  const few = hidden <= 20;
  const dirs: GapDirection[] = few ? ["all"] : [...(first ? [] : (["down"] as const)), ...(last ? [] : (["up"] as const)), "all"];
  const label = (d: GapDirection) => (d === "up" ? t("extensions-codeviews.expand_up") : d === "down" ? t("extensions-codeviews.expand_down") : t("extensions-review.expand_all"));
  return (
    // on touch the buttons are 44 px boxes of their own (4 px apart, a touch-hit square would cover the next one) and
    // fill the bar, so their ring goes inside
    <div className="flex h-8 items-center bg-accent-tint/50 font-sans text-[11.5px] text-accent-ink pointer-coarse:h-11">
      <span className="sticky left-0 flex min-w-0 items-center gap-1 px-2">
        {dirs.map((d) => (
          <button key={d} type="button" disabled={loading} onClick={() => onShow(d)} aria-label={label(d)} title={label(d)} className="flex size-6 shrink-0 items-center justify-center rounded-[6px] transition-colors enabled:hover:bg-hover pointer-coarse:size-11 pointer-coarse:focus-ring-inset">
            <Icon name={d === "up" ? "up" : d === "down" ? "arrowDown" : "unfold"} size={12} />
          </button>
        ))}
        {loading && <Spinner size={11} />}
        <span className="truncate whitespace-nowrap text-ink-3">
          {Number.isFinite(hidden) ? t("extensions-codeviews.hidden_lines", { count: hidden }) : t("extensions-review.rest_of_file")}
          {header && <span className="ml-2 font-mono whitespace-pre">{header}</span>}
        </span>
      </span>
    </div>
  );
}

export function HunkHeading({ text }: { text: string }) {
  return (
    <div className="flex h-7 items-center bg-accent-tint/40 text-[11.5px] text-ink-3">
      <span className="sticky left-0 truncate px-3 whitespace-pre">{text}</span>
    </div>
  );
}

export function LegacyExpand({ hidden, hunk, path, action, busy, act }: {
  hidden?: number; hunk: number; path: string; action: UIAction;
} & Pick<CodeHandlers, "act" | "busy">) {
  const directions: ("up" | "down")[] = hidden === undefined ? ["down"] : hunk > 0 && hidden > 20 ? ["up", "down"] : ["up"];
  return (
    <div className="flex h-8 items-center bg-accent-tint/50 font-sans text-[11.5px] text-accent-ink pointer-coarse:h-11">
      <span className="sticky left-0 flex items-center gap-1 px-2">
        {directions.map((direction) => {
          const label = direction === "up" ? t("extensions-codeviews.expand_up") : t("extensions-codeviews.expand_down");
          return (
            <button
              key={direction}
              type="button"
              disabled={!!busy}
              onClick={() => act(action, { path, hunk: String(hunk), direction })}
              aria-label={label}
              title={label}
              className="flex size-6 items-center justify-center rounded-[6px] transition-colors enabled:hover:bg-hover pointer-coarse:size-11 pointer-coarse:focus-ring-inset"
            >
              <Icon name={direction === "up" ? "up" : "arrowDown"} size={12} />
            </button>
          );
        })}
        {hidden !== undefined && <span className="whitespace-nowrap text-ink-3">{t("extensions-codeviews.hidden_lines", { count: hidden })}</span>}
      </span>
    </div>
  );
}
