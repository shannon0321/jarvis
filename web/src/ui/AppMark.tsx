// Persona's mark on the page: small at the head of the left column while there is no assistant to name, large on the sign-in page. It is
// the chosen look's (lib/look-icon.ts): the butler drawn by the page (ui/butler), his head where it is small and the app icon where
// it is large, or the picture of another look, light or dark by the page's theme (it can differ from the system's, so not a
// <picture>), one <img>, so only that file is fetched. views/theme.ts sets the class before the first render, so the first paint already
// has the right one.
import { useLookIcon } from "../lib/look-icon";
import { cx } from "./atoms";
import { Butler, ButlerIcon } from "./butler/Butler";
import { useDark } from "./use-dark";

/** From here on the mark is the app icon, its figure on its ground. */
const ICON_FROM = 64;

export function AppMark({ size, className }: { size: number; className?: string }) {
  const look = useLookIcon();
  const dark = useDark();
  if (!look) return size < ICON_FROM ? <Butler size={size} className={className} /> : <ButlerIcon size={size} className={className} />;
  return <img src={dark ? look.dark : look.light} alt="" aria-hidden draggable={false} width={size} height={size} className={cx("shrink-0 object-cover select-none", className)} style={{ width: size, height: size, borderRadius: "22%" }} />;
}
