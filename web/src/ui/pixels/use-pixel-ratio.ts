import { useSyncExternalStore } from "react";

const read = () => (typeof devicePixelRatio === "number" && devicePixelRatio > 0 ? devicePixelRatio : 1);

/** A query holds for one ratio only, so each change asks a new one. */
function subscribe(changed: () => void): () => void {
  if (typeof matchMedia !== "function") return () => undefined;
  let query: MediaQueryList | undefined;
  const watch = () => {
    query = matchMedia(`(resolution: ${read()}dppx)`);
    query.addEventListener("change", next, { once: true });
  };
  const next = () => {
    changed();
    watch();
  };
  watch();
  return () => query?.removeEventListener("change", next);
}

/** How many of the screen's pixels are one CSS pixel wide: it changes with the browser's zoom, and when the window goes to another
 *  screen. */
export const usePixelRatio = (): number => useSyncExternalStore(subscribe, read, () => 1);
