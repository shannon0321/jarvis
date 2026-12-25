import { useEffect, useMemo, useState, type RefObject } from "react";
import { gaps, reveal, type Gap, type LineCache, type Shown } from "../../lib/code-review";
import type { Hunk } from "../../lib/code-view";
import type { UIAction } from "../../lib/extension-ui";
import { HIDDEN_GAP, projectGaps, type GapDirection } from "./diff-projection";
import { useNativeState, type NativeLocal } from "./native-state";
import type { ReviewApi } from "./review-context";

const NO_CONTEXT_SHOWN: Readonly<Record<number, Shown>> = {};

export function useDiffContext(hunks: Hunk[], cache: LineCache, context: UIAction | undefined, path: string, fetch: ReviewApi["fetch"], local?: NativeLocal) {
  const [shown, setShown] = useNativeState(local, "shown", NO_CONTEXT_SHOWN);
  const [loadingGap, setLoadingGap] = useState<number | null>(null);
  const total = cache.total;
  const visible = useMemo(() => context ? projectGaps(gaps(hunks, total), shown, cache) : [], [hunks, total, context, shown, cache]);

  const show = async (gap: Gap, direction: GapDirection) => {
    if (!context) return;
    const update = reveal(gap, shown[gap.at] ?? HIDDEN_GAP, direction);
    const { need } = update;
    let knownEnd = cache.total;
    if (need && !cache.has(need.from, need.to)) {
      setLoadingGap(gap.at);
      const result = await fetch(context, {
        path, side: "new", from: String(need.from), to: need.to === undefined ? "end" : String(need.to),
      });
      setLoadingGap(null);
      if (!result?.lines) return;
      const { start, lines, total } = result.lines;
      cache.put(start, lines, total);
      knownEnd = total ?? start + lines.length - 1;
    }
    // Native view state is JSON. Store the returned extent when the trailing gap had no known end.
    const next = local && !Number.isFinite(update.shown.top)
      ? { ...update.shown, top: Math.max(0, (knownEnd ?? gap.from - 1) - gap.from + 1) }
      : update.shown;
    setShown((previous) => ({ ...previous, [gap.at]: next }));
  };
  return { visible, loadingGap, show };
}

export function useDiffLoad(
  root: RefObject<HTMLDivElement | null>,
  load: UIAction | undefined,
  path: string,
  fetch: ReviewApi["fetch"],
  autoLoad: boolean,
  busy: string,
  local?: NativeLocal,
  canFetch?: () => boolean,
) {
  const actionKey = JSON.stringify(load);
  const [state, setState] = useNativeState<"" | "loading" | "failed" | "asked">(local, `load/${actionKey}`, "");
  useEffect(() => {
    const el = root.current;
    if (!autoLoad || !load || !el || state || local && busy || typeof IntersectionObserver === "undefined") return;
    const observation = `observed-load/${actionKey}`;
    const io = new IntersectionObserver((entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      if (local && (busy || canFetch?.() === false || local.get<boolean>(observation))) return;
      local?.set(observation, true);
      io.disconnect();
      setState("loading");
      void fetch(load, { path }).then((result) => setState(result ? local ? "asked" : "" : "failed"));
    }, { rootMargin: "800px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [actionKey, autoLoad, load, path, fetch, state, busy, local, canFetch, root]);
  return state;
}
