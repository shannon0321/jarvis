// The measured heights of windowed rows, kept outside the virtualizer: it forgets them when its window unmounts (a group
// closed, an exchange scrolled off, the chat left), and coming back over estimates moved what the reader was looking at.

/** Windows remembered at once; the ones used longest ago go first. */
const MAX_WINDOWS = 128;
const windows = new Map<string, Map<string, number>>();

/** The heights of the window `scope` names (its conversation and the group in it), by row id. A stored height stands in
 *  for the estimate until the row is measured again, so one from another width or an older state corrects itself. */
export function rowHeights(scope: string): Map<string, number> {
  const heights = windows.get(scope) ?? new Map<string, number>();
  windows.delete(scope);
  windows.set(scope, heights);
  if (windows.size > MAX_WINDOWS) windows.delete(windows.keys().next().value!);
  return heights;
}

/** For tests, whose windows reuse the same ids. */
export function forgetRowHeights() {
  windows.clear();
}
