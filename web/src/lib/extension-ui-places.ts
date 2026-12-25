import { api } from "./api";
import { extIdOf, extRoot } from "./extension-api";
import { array, readBadge } from "./extension-ui-fields";
import { isObject } from "./extension-ui-read";
import { itemHeaders } from "./manager-choice";

/** Where an extension draws (GET /api/v1/extensions/-/ui, and an extension detail's `ui`). */
export interface UIPlace {
  extension: string;
  /** The extension's name (UI version 2). */
  extension_name?: string;
  id: string;
  title: string;
  placement: "plugin_page" | "launcher_section" | "nav_page" | "overview_card" | "machine_section" | "inbox_item" | string;
  /** compact (a card) or full (a page, a section). */
  size?: "compact" | "full" | string;
  /** A nav_page's icon, from UI_ICONS. */
  icon?: string;
  /** The page (nav_page or plugin_page of the same extension) an overview_card opens. */
  opens?: string;
  /** On a nav_page's entry; updated by the plugin_ui event. */
  badge?: UIBadge | null;
  /** The connector whose inbox items an inbox_item draws (the items' `source`). */
  connector?: string;
  /** The sidebar group a nav_page goes in unless the user put it elsewhere (#9071), its title in the app's language. */
  group?: { id: string; title: string };
  /** A nav_page's icon color (a named Color), drawn only with Colored sidebar icons (#10822); colorOf reads it. */
  icon_color?: string;
}

interface UIBadge {
  text: string;
  tone?: string;
}

/** Extension details can still use the legacy place names. */
export function placeOf(u: UIPlace & { plugin?: string; plugin_name?: string }): UIPlace {
  const { plugin, plugin_name, ...rest } = u;
  const name = u.extension_name ?? plugin_name;
  return { ...rest, extension: u.extension ?? plugin ?? "", ...(name ? { extension_name: name } : {}) };
}

export function readPlaces(raw: unknown, cached = false): UIPlace[] {
  if (!array(raw)) return [];
  const places: UIPlace[] = [];
  for (const entry of raw) {
    if (!isObject(entry) || typeof entry.id !== "string" || typeof entry.title !== "string" || typeof entry.placement !== "string") continue;
    if (cached && typeof entry.extension !== "string") continue;
    const place: UIPlace = {
      extension: extIdOf(entry), id: entry.id, title: entry.title, placement: entry.placement,
    };
    const name = typeof entry.extension_name === "string" ? entry.extension_name : entry.plugin_name;
    if (typeof name === "string" && (name || typeof entry.extension_name === "string")) place.extension_name = name;
    for (const field of ["size", "icon", "icon_color", "opens", "connector"] as const) {
      const value = entry[field];
      if (typeof value === "string") place[field] = value;
    }
    if (isObject(entry.group) && typeof entry.group.id === "string" && typeof entry.group.title === "string") {
      place.group = { id: entry.group.id, title: entry.group.title };
    }
    const badge = readBadge(entry.badge);
    if (entry.badge === null || badge) place.badge = entry.badge === null ? null : badge;
    places.push(place);
  }
  return places;
}

/** The extensions' places of a placement; no placement: every slot's but launcher sections' (nav, extension cards, machines).
 *  `manager`: whose extensions (several managers); none: the default's. */
export function uiPlaces(placement: string, launcher?: string, machine?: string, manager?: string): Promise<UIPlace[]> {
  const q = new URLSearchParams(placement ? { placement } : {});
  if (launcher) q.set("launcher", launcher);
  if (machine) q.set("machine", machine);
  return api<unknown>(`${extRoot()}/-/ui${q.size ? `?${q}` : ""}`, { headers: itemHeaders(manager) }).then((r) => readPlaces(isObject(r) ? r.ui : undefined));
}

/** The slots the web draws, besides an extension's own pages in its settings. */
const SLOTS = ["nav_page", "overview_card", "machine_section", "inbox_item"] as const;
export type SlotName = (typeof SLOTS)[number];

/** The places of one placement, in the hub's order; a placement the web does not know is never asked for. */
export const placesOf = (list: readonly UIPlace[], placement: SlotName) => list.filter((u) => u.placement === placement);

/** The plugin_ui event: a nav_page's badge changed (null clears it). */
export interface BadgeEvent {
  extension: string;
  id: string;
  badge?: UIBadge | null;
}

export function readBadgeEvent(raw: unknown): BadgeEvent | undefined {
  if (!isObject(raw) || raw.invalidate || typeof raw.id !== "string") return undefined;
  const extension = extIdOf(raw);
  if (!extension) return undefined;
  return { extension, id: raw.id, badge: readBadge(raw.badge) ?? null };
}

/** The list with one badge changed; the same list when nothing did. */
export function applyBadge(list: UIPlace[], ev: BadgeEvent): UIPlace[] {
  const badge = ev.badge && typeof ev.badge.text === "string" && ev.badge.text ? { text: ev.badge.text, ...(ev.badge.tone ? { tone: ev.badge.tone } : {}) } : null;
  let changed = false;
  const out = list.map((u) => {
    if (u.extension !== ev.extension || u.id !== ev.id) return u;
    if ((u.badge?.text ?? "") === (badge?.text ?? "") && (u.badge?.tone ?? "") === (badge?.tone ?? "")) return u;
    changed = true;
    return { ...u, badge };
  });
  return changed ? out : list;
}
