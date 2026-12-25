// The tab's icon: the chosen look's (lib/look-icon.ts) from the first paint, under the "Needs you" badge the attention
// signals put on it once they are in (lib/attention-signals.ts).
import { BASE } from "./base";

const ICONS = 'link[rel="icon"]';
const SIZE = 64; // what a badge is drawn on: the 16 and the 32 px file of the tab go into it a whole number of times
const decoded = new Map<string, Promise<HTMLImageElement>>();
const drawn = new Map<string, string>();

function load(src: string): Promise<HTMLImageElement> {
  let p = decoded.get(src);
  if (!p) {
    p = new Promise((resolve, reject) => {
      const img = new Image();
      img.onload = () => resolve(img);
      img.onerror = () => reject(new Error("icon"));
      img.src = src;
    });
    decoded.set(src, p);
    p.catch(() => decoded.delete(src));
  }
  return p;
}

/** The icon with the "Needs you" badge at its top right: a red disc (the sidebar's --status-needs) with the count. */
async function badged(src: string, text: string): Promise<string> {
  const key = `${src}|${text}`;
  const hit = drawn.get(key);
  if (hit) return hit;
  const img = await load(src);
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = SIZE;
  const g = canvas.getContext("2d");
  if (!g) throw new Error("canvas");
  g.imageSmoothingEnabled = img.naturalWidth > SIZE; // a drawing in pixels keeps them whole
  g.drawImage(img, 0, 0, SIZE, SIZE);
  const css = getComputedStyle(document.documentElement);
  const r = SIZE * 0.34;
  const cx = SIZE - r;
  const cy = r;
  g.beginPath();
  g.arc(cx, cy, r, 0, Math.PI * 2);
  g.fillStyle = css.getPropertyValue("--status-needs").trim() || css.getPropertyValue("--red").trim() || "red";
  g.fill();
  g.lineWidth = SIZE * 0.05;
  g.strokeStyle = css.getPropertyValue("--surface").trim() || "white";
  g.stroke();
  g.fillStyle = "white";
  g.font = `700 ${text.length > 1 ? r * 1.05 : r * 1.35}px system-ui, sans-serif`;
  g.textAlign = "center";
  g.textBaseline = "middle";
  g.fillText(text, cx, cy + r * 0.06);
  const url = canvas.toDataURL("image/png");
  drawn.set(key, url);
  return url;
}

let faviconSeq = 0;
let badge = "";
let look: { light: string; dark: string } | null = null;

/** The look's icon (lib/look-icon.ts, #3200) under the badge: each link's original becomes the look's picture for its
 *  scheme (index.html's light and dark links), or the files index.html names again with null. */
export function setFaviconBase(icon: { light: string; dark: string } | null): void {
  look = icon;
  for (const link of document.querySelectorAll<HTMLLinkElement>(ICONS)) {
    link.dataset.file ??= link.dataset.original ?? link.getAttribute("href") ?? "";
    const dark = (link.getAttribute("media") ?? "").includes("dark");
    link.dataset.original = icon ? (dark ? icon.dark : icon.light) : link.dataset.file;
    link.setAttribute("href", link.dataset.original); // at once; a badge takes a moment to draw
  }
  setFaviconBadge(badge);
}

/** The butler wears no badge, which at a tab's size covers his face: he brings a letter, as in the left column, in files beside the
 *  tab's own. How many wait stands in the tab's title. */
const withLetter = (file: string) => file.replace("tab-", "tab-letter-");

/** Swaps the page's icon links (index.html has the sizes of a tab, light and dark, chosen by the browser's media query) for the
 *  badged copy of each, or back to the originals with "". The files themselves come through the service worker like any
 *  other icon (lib/sw-routes.ts "static": the hub's, else the cached one), so this also works offline; the drawn
 *  copies are data: URLs and never touch the network or the cache. */
export function setFaviconBadge(text: string): void {
  badge = text;
  const links = [...document.querySelectorAll<HTMLLinkElement>(ICONS)];
  const seq = ++faviconSeq;
  for (const link of links) {
    link.dataset.original ??= link.getAttribute("href") ?? "";
    const original = link.dataset.original;
    if (!text || !look) {
      link.setAttribute("href", text ? withLetter(original) : original);
      continue;
    }
    badged(original, text).then(
      (url) => seq === faviconSeq && link.setAttribute("href", url),
      () => seq === faviconSeq && link.setAttribute("href", original), // the icon can't be read: leave it as it is
    );
  }
}

/** The picture of a notification, which is shown larger than a tab's icon: the look's, or the app icon. */
export const notificationIcon = (): string => look?.light ?? `${BASE}/app-icon-192.png`;
