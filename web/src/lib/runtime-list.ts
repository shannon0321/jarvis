import { refreshAgentsDisplay } from "./agents-display";
// The list transport stays separate from complete, subscribed chat details.
import { runtimeIdentity, runtimeOrder, runtimeRemoval } from "./session-identity";
import { SessionList } from "./session-list";
import type { Session } from "./types";

export { runtimeIdentity, runtimeOrder, runtimeRemoval } from "./session-identity";
export const SESSIONS_LOOKUP_FEATURE = "sessions_lookup";
export const SESSIONS_PAGE_COUNTS_FEATURE = "sessions_page_counts";
let pageCounts = false;
/** Set from hello: whether this hub reads a page's counts with it (`with_counts`, #4858). */
export function setRuntimePageCounts(on: boolean) { pageCounts = on; }
const changeListeners = new Set<(upsert: Session[], remove: string[]) => void>();
export function onRuntimeChanges(listener: (upsert: Session[], remove: string[]) => void) {
  changeListeners.add(listener);
  return () => { changeListeners.delete(listener); };
}
// Counts still drive notifications in a hidden tab. Only its extra
// display preference read can wait until the list becomes visible.
let displayDirty = false;
export function refreshListDisplay() {
  displayDirty = typeof document !== "undefined" && document.visibilityState === "hidden";
  if (!displayDirty) void refreshAgentsDisplay(true);
}
export function resumeListDisplay() {
  if (displayDirty) refreshListDisplay();
}
// One index hint wakes the root and the open chat's child list. Keep the
// leading read immediate, then budget 15 background refreshes per list per minute.
export const RUNTIME_HINT_WINDOW_MS = 4_000;
export const runtimeSessions = new SessionList<Session>("/sessions", runtimeIdentity, runtimeOrder, undefined, runtimeRemoval, {
  onDelta: (upsert, remove) => changeListeners.forEach((listener) => listener(upsert, remove)),
  onRefresh: refreshListDisplay,
  hintWindowMs: RUNTIME_HINT_WINDOW_MS,
  pageCounts: () => pageCounts,
});
