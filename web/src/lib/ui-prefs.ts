// The browser preferences every app of the owner follows (feature `ui_prefs_v1`, lib/ui-prefs-sync.ts): theme, terminal,
// layout, diff and list views, model favourites. Each is still kept in this browser under the key it always had, so a
// page draws them before the hub answers and keeps them where the hub has no such document. This module maps the
// hub's document onto those keys and back; the modules that own a key tell it of a change made here (uiPrefChanged).
//
// "This device only" (Settings › General) keeps this browser's own choices, its language included (lib/ui-language.ts).
import { useSyncExternalStore } from "react";
import { removeStoredValue, storedValue, storeValue } from "./compatibility";
import { panelStoreKey } from "./model-panel-key";
import type { UIModelFavorite, UIPrefs } from "./types";

export const UI_PREFS_FEATURE = "ui_prefs_v1";
export const UI_LANGUAGE_FEATURE = "ui_language_v1";

const DEVICE_ONLY_KEY = "persona.ui.deviceOnly";

type Value = string | number | boolean | UIModelFavorite[];

/** One leaf of the document: where it is (`group.name` or a top-level name) and the browser key that holds it. */
interface Leaf {
  path: string;
  key: () => string;
  /** The stored text as the document's value; undefined: not set. */
  read: (raw: string | null) => Value | undefined;
  /** The document's value as the text to store; null removes the key (the owner's default). */
  write: (v: Value | undefined) => string | null;
}

const oneOf = (path: string, key: string, values: string[], fallback?: string): Leaf => ({
  path,
  key: () => key,
  read: (raw) => (raw !== null && values.includes(raw) ? raw : undefined),
  write: (v) => (typeof v === "string" && values.includes(v) && v !== fallback ? v : null),
});
// On / off kept as "1", off removed (the owner's default).
const flag = (path: string, key: string): Leaf => ({
  path,
  key: () => key,
  read: (raw) => (raw === "1" ? true : undefined),
  write: (v) => (v === true ? "1" : null),
});
// On / off kept as "1" / "0", unset removed.
const bit = (path: string, key: string): Leaf => ({
  path,
  key: () => key,
  read: (raw) => (raw === "1" ? true : raw === "0" ? false : undefined),
  write: (v) => (v === true ? "1" : v === false ? "0" : null),
});
const whole = (path: string, key: string, min: number, max: number, fallback?: number): Leaf => ({
  path,
  key: () => key,
  read: (raw) => {
    const n = raw === null ? NaN : Number(raw);
    return Number.isInteger(n) && n >= min && n <= max ? n : undefined;
  },
  write: (v) => (typeof v === "number" && Number.isInteger(v) && v >= min && v <= max && v !== fallback ? String(v) : null),
});
const favorites = (scope: "agent" | "assistant"): Leaf => ({
  path: `model_favorites.${scope}`,
  key: () => panelStoreKey(scope, "favorites"),
  read: (raw) => {
    try {
      const list = raw ? (JSON.parse(raw) as unknown) : null;
      return Array.isArray(list) && list.length ? (list as UIModelFavorite[]) : undefined;
    } catch {
      return undefined;
    }
  },
  write: (v) => (Array.isArray(v) && v.length ? JSON.stringify(v) : null),
});

const LEAVES: Leaf[] = [
  oneOf("theme", "persona.theme", ["system", "light", "dark"]),
  whole("terminal.font_size", "persona.terminal.fontSize", 9, 20, 13),
  oneOf("terminal.cursor_style", "persona.terminal.cursorStyle", ["block", "bar", "underline"], "block"),
  flag("terminal.cursor_blink", "persona.terminal.cursorBlink"),
  flag("terminal.wrap", "persona.terminal.wrap"),
  oneOf("terminal.appearance", "persona.terminal.appearance", ["page", "light", "dark"], "page"),
  bit("terminal.key_bar", "persona.terminal.keyBar"),
  flag("layout.sidebar_collapsed", "persona.sidebarCollapsed"),
  whole("layout.sidebar_width", "persona.sidebarWidth", 240, 480),
  whole("layout.panel_width", "persona.panelWidth", 360, 3840),
  oneOf("diff.mode", "persona.diff.mode", ["unified", "split"]),
  bit("diff.whitespace", "persona.diff.whitespace"),
  bit("diff.code_wrap", "persona.code.wrap"),
  oneOf("lists.todos_grouping", "persona.todos.grouping", ["status", "folder", "request"]),
  oneOf("lists.machines_view", "persona.machines.view", ["cards", "capabilities", "toolchain", "services", "files", "storage"]),
  favorites("agent"),
  favorites("assistant"),
];

/** The leaves' paths, every one this browser keeps. */
export const UI_PREF_PATHS = LEAVES.map((l) => l.path);

/** A leaf's value in a document. */
export function prefAt(prefs: UIPrefs, path: string): Value | undefined {
  const [group, name] = path.split(".");
  const top = (prefs as Record<string, unknown>)[group];
  const v = name === undefined ? top : top && typeof top === "object" ? (top as Record<string, unknown>)[name] : undefined;
  return v === undefined || v === null ? undefined : (v as Value);
}

/** The document with a leaf set (undefined: left out), groups with nothing set dropped. */
export function withPref(prefs: UIPrefs, path: string, v: Value | undefined): UIPrefs {
  const [group, name] = path.split(".");
  const out = { ...prefs } as Record<string, unknown>;
  if (name === undefined) {
    if (v === undefined) delete out[group];
    else out[group] = v;
    return out as UIPrefs;
  }
  const inner = { ...((out[group] as Record<string, unknown> | undefined) ?? {}) };
  if (v === undefined) delete inner[name];
  else inner[name] = v;
  if (Object.keys(inner).length) out[group] = inner;
  else delete out[group];
  return out as UIPrefs;
}

const same = (a: Value | undefined, b: Value | undefined) => JSON.stringify(a) === JSON.stringify(b);
export const samePref = (a: UIPrefs, b: UIPrefs, path: string) => same(prefAt(a, path), prefAt(b, path));

function stored(key: string): string | null {
  try {
    return storedValue(key);
  } catch {
    return null;
  }
}

/** The document as this browser would keep it: what it cannot keep, or keeps as its default, left out. */
export function keptForm(prefs: UIPrefs): UIPrefs {
  let out: UIPrefs = {};
  for (const l of LEAVES) {
    const raw = l.write(prefAt(prefs, l.path));
    out = withPref(out, l.path, raw === null ? undefined : l.read(raw));
  }
  return out;
}

/** What this browser keeps, as the document. */
export function localPrefs(): UIPrefs {
  let out: UIPrefs = {};
  for (const l of LEAVES) out = withPref(out, l.path, l.read(stored(l.key())));
  return out;
}

/** Keeps the document's values in this browser, but at `except`, and tells the page what changed: the storage event the
 *  modules already follow for another tab's change. Returns the paths it changed. */
export function keepPrefs(prefs: UIPrefs, except: ReadonlySet<string> = new Set()): string[] {
  const changed: string[] = [];
  for (const l of LEAVES) {
    if (except.has(l.path)) continue;
    const key = l.key();
    const was = stored(key);
    const want = l.write(prefAt(prefs, l.path));
    if (want === was) continue;
    try {
      if (want === null) removeStoredValue(key);
      else storeValue(key, want);
    } catch {
      continue; // storage refused: this page keeps what it shows
    }
    changed.push(l.path);
    if (typeof window !== "undefined") window.dispatchEvent(new StorageEvent("storage", { key, oldValue: was, newValue: want }));
  }
  return changed;
}

// ── changes made here ──

const changeListeners = new Set<() => void>();
/** The modules that keep a preference call this after they stored a change the person made here. */
export function uiPrefChanged() {
  changeListeners.forEach((l) => l());
}
export function onUIPrefChange(l: () => void): () => void {
  changeListeners.add(l);
  return () => void changeListeners.delete(l);
}

// ── this device only ──

const deviceListeners = new Set<() => void>();
export function deviceOnly(): boolean {
  return stored(DEVICE_ONLY_KEY) === "1";
}
export function setDeviceOnly(on: boolean) {
  try {
    if (on) storeValue(DEVICE_ONLY_KEY, "1");
    else removeStoredValue(DEVICE_ONLY_KEY);
  } catch {
    return; // storage refused: the choice cannot outlive the page, so it is not made
  }
  deviceListeners.forEach((l) => l());
}
export function onDeviceOnly(l: () => void): () => void {
  deviceListeners.add(l);
  return () => void deviceListeners.delete(l);
}
export const useDeviceOnly = () => useSyncExternalStore(onDeviceOnly, deviceOnly);
