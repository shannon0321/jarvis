// What the keyboard shortcuts ask of the lists: fold or open every group (each follows through useFolded), and walk the sidebar's rows
// (views/Sidebar.tsx marks them `data-sidebar-rows`). Kept out of the views so they only gain the few lines that listen.
const foldListeners = new Set<(folded: boolean) => void>();

export function onFoldAll(listener: (folded: boolean) => void): () => void {
  foldListeners.add(listener);
  return () => void foldListeners.delete(listener);
}

export function setAllFolded(folded: boolean) {
  foldListeners.forEach((f) => f(folded));
}

/** The row after (`dir` 1) or before (-1) `current` among `count`, wrapping round; none is current → the first / last. */
export function stepIndex(count: number, current: number, dir: 1 | -1): number {
  if (count <= 0) return -1;
  if (current < 0) return dir === 1 ? 0 : count - 1;
  return (current + dir + count) % count;
}

/** Opens the previous / next conversation of the sidebar's rows, of those you can see (not under a closed line). */
export function stepSidebarRow(dir: 1 | -1, root: ParentNode = document): boolean {
  const rows = [...root.querySelectorAll<HTMLAnchorElement>("[data-sidebar-rows] a.sidebar-row")].filter((a) => !a.closest("[inert]") && a.getClientRects().length > 0);
  if (!rows.length) return false;
  const to = rows[stepIndex(rows.length, rows.findIndex((a) => a.getAttribute("aria-current") === "page"), dir)];
  if (!to) return false;
  // the row's own click opens it (and closes a drawer), as a tap would
  to.click();
  to.scrollIntoView({ block: "nearest" });
  return true;
}
