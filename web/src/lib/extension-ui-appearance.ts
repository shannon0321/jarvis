import { isHttps } from "./extension-ui-read";
import type { UITone } from "./extension-ui-model";

export function readTone(tone: unknown): UITone | undefined {
  switch (tone) {
    case "neutral":
    case "positive":
    case "caution":
    case "danger":
      return tone;
  }
}

/** A tone the web knows, else neutral. */
export const toneOf = (tone?: string): UITone => readTone(tone) ?? "neutral";

/** A ratio as a percentage the bar can draw: 0…100, whatever the extension sent. */
export function percent(ratio?: number): number {
  if (typeof ratio !== "number" || !Number.isFinite(ratio)) return 0;
  return Math.round(Math.min(1, Math.max(0, ratio)) * 1000) / 10;
}

/** The icons UI version 6 adds, on a row, a metric, a tile, a row action and a nav_page. */
export const NEW_ICONS_6 = [
  "home", "sofa", "light", "power", "fan", "thermometer", "droplet", "lock", "unlock", "door", "window", "camera", "video", "play",
  "pause", "stop", "speaker", "music", "tv", "plug", "battery", "bolt", "sun", "moon", "cloud", "rain", "snow", "wind", "leaf", "car",
  "location", "robot", "wifi", "shield", "trend_up", "trend_down", "wallet", "bank", "heart", "plus", "minus", "trash", "edit",
  "refresh", "share", "info",
] as const;

/** The fixed icons a row may have: each app draws its own; unknown ones are left out. */
const ROW_ICONS = [
  "extension", "plugin", "chart", "gauge", "list", "bell", "doc", "calendar", "money", "person", "chat", "mail", "link", "folder",
  "star", "check", "warning", "clock", "tag", "search", "settings", "branch", "commit", "code", "pull_request", "merge", "file",
  // UI version 6: the home's and the markets' meanings
  ...NEW_ICONS_6,
] as const;
export type RowIcon = (typeof ROW_ICONS)[number];

/** A row's icon the web knows; undefined (no icon) for any other. */
export const rowIcon = (name?: string): RowIcon | undefined => ROW_ICONS.find((icon) => icon === name);

/** Only https pictures load (no credentials go with them). */
export const imageURL = (url?: string): string | undefined => (url && isHttps(url) ? url : undefined);

/** The one or two letters a picture falls back on: the extension's, else the first letter of the title. */
export function initials(text?: string, title?: string): string {
  const t = (text ?? "").trim();
  if (t) return Array.from(t).slice(0, 2).join("");
  const first = Array.from((title ?? "").trim())[0];
  return first ? first.toUpperCase() : "";
}

/** A nav_page's icons; each app draws its own. `plugin` is `extension` under its name
 *  before #1844 (the hub still sends it). */
const UI_ICONS = ["extension", "plugin", "chart", "gauge", "list", "bell", "doc", "calendar", "money", "branch", "code", "pull_request", "merge", ...NEW_ICONS_6] as const;
export type UIIcon = (typeof UI_ICONS)[number];

/** An icon the web knows, else extension. */
export const uiIcon = (name?: string): UIIcon => UI_ICONS.find((icon) => icon === name) ?? "extension";
