// Holds freshly finished rows in place for 700 ms (tick 120 + 220 ms + 360 ms to read) before they descend to Completed.
// Batches concurrent completions (at most 1200 ms after the first), defers while any held row matches `:hover` or
// `:focus-within` (already resting there or arriving after finish, at most 2300 ms), and skips waiting when the tab is
// hidden or the row is out of view. Reduced motion keeps the 700 ms stay while skipping motion.
import { useEffect, useRef, useState, type RefObject } from "react";
import { DONE_HOLD_MS, DONE_HOVER_MAX_MS, DONE_MAX_BATCH_MS } from "./motion";

export type OpenTier = "run" | "wait";

export interface HeldFinish {
  id: string;
  from: OpenTier;
  since: number;
}

const escapeAttr = (value: string) =>
  typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(value) : value.replace(/["\\]/g, "\\$&");

function findRow(root: HTMLElement | null, id: string): HTMLElement | null {
  return root ? root.querySelector<HTMLElement>(`[data-flip="${escapeAttr(id)}"]`) : null;
}

function rowVisible(root: HTMLElement | null, id: string): boolean {
  if (typeof document !== "undefined" && document.visibilityState === "hidden") return false;
  const el = findRow(root, id);
  if (!el) return false;
  const r = el.getBoundingClientRect();
  if (r.height <= 0) return false;
  const scroller = root?.closest<HTMLElement>("[data-task-scroll], [data-rail-scroll]");
  if (!scroller) return true;
  const sr = scroller.getBoundingClientRect();
  return r.bottom > sr.top && r.top < sr.bottom;
}

function isRowPinned(root: HTMLElement | null, id: string): boolean {
  const el = findRow(root, id);
  if (!el) return false;
  try {
    return el.matches(":hover") || el.matches(":focus-within");
  } catch {
    return false;
  }
}

/**
 * Tracks rows that just moved from an open tier (`run` | `wait`) to `done`.
 * Returns the map of currently held IDs (`from` tier they stay in while showing DrawnTick).
 */
export function useFinishedHold(
  openTiers: ReadonlyMap<string, OpenTier>,
  doneIds: ReadonlySet<string>,
  rootRef: RefObject<HTMLElement | null>,
): ReadonlyMap<string, HeldFinish> {
  const prevOpen = useRef<ReadonlyMap<string, OpenTier> | null>(null);
  const [held, setHeld] = useState<ReadonlyMap<string, HeldFinish>>(() => new Map());

  // Detect open -> done transitions synchronously during render so the row never flashes into Completed for a frame.
  let active = held;
  const prev = prevOpen.current;
  if (prev) {
    const newlyDone: HeldFinish[] = [];
    const now = Date.now();
    for (const [id, tier] of prev) {
      if (doneIds.has(id) && !openTiers.has(id) && !active.has(id) && rowVisible(rootRef.current, id)) {
        newlyDone.push({ id, from: tier, since: now });
      }
    }
    let changed = newlyDone.length > 0;
    const next = new Map(active);
    for (const entry of newlyDone) next.set(entry.id, entry);
    for (const id of next.keys()) {
      if (!doneIds.has(id) || openTiers.has(id)) {
        next.delete(id);
        changed = true;
      }
    }
    if (changed) {
      active = next;
      setHeld(next);
    }
  }
  prevOpen.current = openTiers;

  useEffect(() => {
    if (!active.size) return;
    const entries = [...active.values()];
    const firstSince = Math.min(...entries.map((e) => e.since));
    const lastSince = Math.max(...entries.map((e) => e.since));
    const baseDue = Math.min(lastSince + DONE_HOLD_MS, firstSince + DONE_MAX_BATCH_MS);
    const maxDue = firstSince + DONE_HOVER_MAX_MS;

    let timer: ReturnType<typeof setTimeout> | undefined;
    const checkRelease = () => {
      const now = Date.now();
      const pinned = entries.some((e) => isRowPinned(rootRef.current, e.id));
      if (!pinned || now >= maxDue) {
        setHeld(new Map());
        return;
      }
      timer = setTimeout(checkRelease, Math.min(80, Math.max(16, maxDue - now)));
    };

    timer = setTimeout(checkRelease, Math.max(0, baseDue - Date.now()));
    const onVis = () => { if (document.visibilityState === "hidden") setHeld(new Map()); };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      if (timer !== undefined) clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
    };
  }, [active, rootRef]);

  return active;
}
