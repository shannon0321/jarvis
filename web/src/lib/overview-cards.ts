// The extensions' cards on /overview as the user arranged them (#9745): their order, the ones hidden, and each one's
// width, half a row, the default, or the whole row. Kept on the hub for every device of the user (`overview` of GET
// /api/v1/navigation; lib/navigation-sync.ts reads it at the hello and hears each push) and in this browser as its copy.
//
// Which cards there are is the hub's list (lib/extension-slots.ts, in its order: by extension, then the manifest's).
// A card the arrangement names comes in its place; one it does not name (an extension installed since) comes after
// them, half a row and shown, in the hub's order. An entry naming a card that is not there now is passed over, as is
// one of another shape (a stored arrangement may still name sections of the page that was here before).
import { useSyncExternalStore } from "react";
import { feedCacheScope, scopedKey } from "./feed-cache";

const KEY = "overview.cards";

/** A card's width: half a row (the default) or the whole row. */
export type CardSpan = "half" | "full";

/** One card as the user placed it: the extension's id and the card's (its overview_card's id), hidden or not, its width. */
export type OverviewEntry = { extension: string; id: string; hidden?: boolean; span?: CardSpan };

/** A card as the page draws it: the hub's card, whether it is hidden, its width. */
export type ArrangedCard<T> = { card: T; key: string; hidden: boolean; span: CardSpan };

/** A card's key: `<extension>/<id>`. */
export const cardKey = (c: { extension: string; id: string }) => `${c.extension}/${c.id}`;

/** An arrangement as stored or as the hub sends it (anything else is none; the hub checked its shape). */
export const readOverview = (v: unknown): OverviewEntry[] =>
  Array.isArray(v) ? v.filter((e) => typeof e?.extension === "string" && typeof e.id === "string") : [];

/** The cards in the user's arrangement: the named ones in their place, hidden and wide as chosen; the others after
 *  them, in the hub's order, half a row and shown. */
export function arrangeOverview<T extends { extension: string; id: string }>(cards: readonly T[], prefs: readonly OverviewEntry[]): ArrangedCard<T>[] {
  const byKey = new Map<string, T>();
  for (const c of cards) if (!byKey.has(cardKey(c))) byKey.set(cardKey(c), c);
  const out: ArrangedCard<T>[] = [];
  const placed = new Set<string>();
  for (const e of prefs) {
    const key = cardKey(e);
    const card = byKey.get(key);
    if (!card || placed.has(key)) continue; // not there now, or named twice
    out.push({ card, key, hidden: e.hidden === true, span: e.span === "full" ? "full" : "half" });
    placed.add(key);
  }
  for (const [key, card] of byKey) if (!placed.has(key)) out.push({ card, key, hidden: false, span: "half" });
  return out;
}

/** Whether the half-row cards go two to a row from a tablet's width: when two or more of them are drawn. A lone one
 *  fills the row until the page has room for two columns of rows (web audit item 76; ExtensionSlots' grid). */
export const halvesPaired = (cards: readonly { hidden: boolean; span: CardSpan }[]) => cards.filter((c) => !c.hidden && c.span === "half").length > 1;

// ── the stored arrangement ───────────────────────────────

const listeners = new Set<() => void>();
const changed = () => listeners.forEach((l) => l());
// This browser's copy, kept per hub and sign-in (lib/feed-cache.ts scopedKey, as the extensions' places list is; signing
// out removes it): another hub or account in this browser neither draws it nor hands it to its hub. `prefs` is the copy
// as read under `scope`, read again when the scope changes (null: not read yet).
let prefs: OverviewEntry[] | null = null;
let scope: string | null = null;
function read(key: string | null) {
  try {
    return key ? readOverview(JSON.parse(localStorage.getItem(key) ?? "[]")) : [];
  } catch {
    return []; // none, broken, or storage blocked: as they always were
  }
}

export function getOverviewPrefs(): OverviewEntry[] {
  const now = feedCacheScope();
  if (prefs === null || now !== scope) {
    scope = now;
    prefs = read(scopedKey(now, KEY));
  }
  return prefs;
}

/** Takes the hub's arrangement as this browser's. */
export function adoptOverview(v: unknown) {
  const p = readOverview(v);
  scope = feedCacheScope();
  prefs = p;
  const key = scopedKey(scope, KEY);
  try {
    if (key && p.length) localStorage.setItem(key, JSON.stringify(p));
    else if (key) localStorage.removeItem(key);
  } catch {
    // storage blocked: kept until the page reloads
  }
  changed();
}

if (typeof window !== "undefined") {
  // another tab changed it
  window.addEventListener("storage", (e) => {
    if (e.key !== null && !e.key.endsWith(`:${KEY}`)) return;
    prefs = null;
    changed();
  });
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => void listeners.delete(l);
};

export const useOverviewPrefs = () => useSyncExternalStore(subscribe, getOverviewPrefs, getOverviewPrefs);
