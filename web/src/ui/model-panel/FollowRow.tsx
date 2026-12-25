import { cx } from "../atoms";
import { Icon } from "../icons";
import type { ModelPanelProps } from "./ModelPanel";

export function FollowRow({ follow, frozen, onPick }: { follow: NonNullable<ModelPanelProps["follow"]>; frozen: boolean; onPick: () => void }) {
  return (
    <>
      <div
        role="button"
        aria-pressed={follow.active}
        aria-disabled={frozen || undefined}
        tabIndex={0}
        data-panel-row="follow"
        data-follow-row
        // followed: the list opens at the top, where this row is (the panel scrolls to the first row marked current)
        data-current={follow.active || undefined}
        onClick={() => !frozen && onPick()}
        onKeyDown={(e) => {
          if (e.target !== e.currentTarget || e.nativeEvent.isComposing || (e.key !== "Enter" && e.key !== " ")) return;
          e.preventDefault();
          if (!frozen) onPick();
        }}
        className={cx(
          "group/row relative z-[1] flex w-full items-center gap-2 rounded-control px-3 py-2 text-[14px] leading-[1.43] text-ink select-none",
          "focus-ring focus-ring-inset",
          follow.active && "bg-hover-2 data-[glide]:bg-transparent",
          frozen ? "cursor-not-allowed" : "cursor-pointer",
        )}
      >
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate leading-5 font-medium">{follow.label}</span>
          {(follow.detail || follow.warning) && (
            <span title={[follow.detail, follow.warning].filter(Boolean).join(" · ")} className="flex min-w-0 items-center gap-1 pt-px text-[12px] leading-[1.4] text-ink-2">
              {follow.warning && <Icon name="warning" size={11} className="shrink-0 text-orange" />}
              <span className="truncate">{follow.detail || follow.warning}</span>
            </span>
          )}
        </span>
        {follow.active && <Icon name="check" size={14} className="shrink-0 text-ink" />}
      </div>
      <div aria-hidden className="mx-1 my-1 h-px bg-line" />
    </>
  );
}
