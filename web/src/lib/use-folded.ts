// A fold kept per browser (`fold:<key>` is "1" or "0"): the groups of the sidebar and the "Terminal" page's tree.
import { useEffect, useState } from "react";
import { foldedNow } from "./fold";
import { onFoldAll } from "./sidebar-api";

/** Storage can be full or refused: the fold then lasts as long as the page. */
function keepFold(key: string, value: string) {
  try {
    localStorage.setItem(`fold:${key}`, value);
  } catch { /* this visit only */ }
}

/** `holds`: the section has the open conversation's row (#2283); it opens when it comes to hold it, without storing that, and can
 *  still be folded by hand after. */
export function useFolded(key: string, initial = false, { holds = false }: { holds?: boolean } = {}): [boolean, () => void] {
  const read = (k: string) => localStorage.getItem(`fold:${k}`);
  const [stored, setStored] = useState(() => read(key));
  const [opened, setOpened] = useState(holds);
  const [held, setHeld] = useState(holds);
  const [seen, setSeen] = useState(key);
  if (seen !== key) {
    // a mounted row given another key (a re-grouping, a renamed space) starts over from that key's fold, as on mount
    setSeen(key);
    setStored(read(key));
    setOpened(holds);
    setHeld(holds);
  } else if (held !== holds) {
    // adjusted while rendering, so the row is laid out (and scrolled to) in the same frame
    setHeld(holds);
    if (holds) setOpened(true);
  }
  const folded = !opened && foldedNow(stored, initial);
  const [choose] = useState(() => (k: string, next: boolean) => {
    keepFold(k, next ? "1" : "0");
    setStored(next ? "1" : "0");
    setOpened(false);
  });
  // "Collapse / expand all" (the keyboard shortcut, lib/sidebar-api.ts)
  useEffect(() => onFoldAll((next) => choose(key, next)), [key, choose]);
  return [folded, () => choose(key, !folded)];
}

/** The folds of all the groups of one list, those too that are not drawn now, under a closed one. Each is read once: what was chosen on
 *  this page holds here, also where the browser keeps nothing. `initial`: how a group stands that nobody has folded or opened yet. */
export function useFolds(): { folded: (key: string, initial?: boolean) => boolean; fold: (keys: readonly string[], folded: boolean) => void } {
  const [kept, setKept] = useState<{ folds: Map<string, string | null> }>(() => ({ folds: new Map() }));
  const folded = (key: string, initial = false) => {
    if (!kept.folds.has(key)) kept.folds.set(key, localStorage.getItem(`fold:${key}`));
    return foldedNow(kept.folds.get(key)!, initial);
  };
  // one for the list's life: a group that is drawn again only when it changes takes it as a prop
  const [fold] = useState(() => (keys: readonly string[], shut: boolean) => {
    const value = shut ? "1" : "0";
    for (const key of keys) keepFold(key, value);
    setKept(({ folds }) => ({ folds: new Map([...folds, ...keys.map((key) => [key, value] as const)]) }));
  });
  return { folded, fold };
}
