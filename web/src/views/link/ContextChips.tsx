// Chat and scheduled prompts share the same chip view. Only a non-empty selection loads it.
import { Suspense } from "react";
import { lazyPage } from "../../lib/lazy-page";
import { removeContext, useContexts, type ContextRef } from "../../lib/links";
import { isInlineMention } from "../../lib/inline-mentions";
import { t } from "../../i18n";
import { Icon } from "../../ui/icons";
import { OverlayBoundary } from "../../ui/LazyOverlay";
import { GrowingBox } from "../chat/GrowingBox";

const ChipList = lazyPage(() => import("./ContextChipList").then((m) => m.ContextChipList));
/** For who knows sooner than a render that a chip comes: it is drawn as itself at once. */
export const preloadContextChips = () => ChipList.preload();

/** Those of a message box, which opens its room for them on the way, so that the words over it glide. */
export function ContextChips({ draftKey }: { draftKey: string }) {
  const refs = useContexts(draftKey).filter((r) => r.kind !== "forward" && !isInlineMention(r));
  return (
    // the room under them is theirs, so that nothing of the box's gap stays while there are none
    <GrowingBox shape={refs.map((r) => r.id).join("|")} className="-mb-1.5" data-context-room>
      <div className="pb-1.5"><ContextChipList refs={refs} onRemove={(id) => removeContext(draftKey, id)} /></div>
    </GrowingBox>
  );
}

export function ContextChipList({ refs, onRemove }: { refs: ContextRef[]; onRemove: (id: string) => void }) {
  if (!refs.length) return null;
  // as high as the chip that takes its place, so that nothing moves when that comes
  const fallback = (
    <div className="flex flex-wrap gap-1.5 px-0.5 pt-0.5">
      {refs.map((ref) => {
        const tall = ref.kind === "skill" || ref.kind === "file";
        return <span key={ref.id} className={`flex ${tall ? "h-8 pointer-coarse:min-h-11" : "h-7"} max-w-[280px] min-w-0 items-center gap-1.5 rounded-full bg-accent-tint pr-1 pl-2.5 text-label text-ink`}>
          <span className="truncate">{ref.title || ref.text}</span>
          <button type="button" className={`touch-hit flex ${tall ? "size-7 pointer-coarse:size-11" : "size-5"} shrink-0 items-center justify-center text-ink-3`} aria-label={t("link-contextchips.remove_label")} onClick={() => onRemove(ref.id)}><Icon name="x" size={11} /></button>
        </span>;
      })}
    </div>
  );
  return (
    <OverlayBoundary open onClose={() => {}} fallback={fallback}>
      <Suspense fallback={fallback}><ChipList refs={refs} onRemove={onRemove} /></Suspense>
    </OverlayBoundary>
  );
}
