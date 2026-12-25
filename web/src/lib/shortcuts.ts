// The keyboard shortcuts of the web client: the registry of commands (id, label, default chord,
// scope), chord parsing / formatting per platform, the user's rebindings (localStorage), the reserved chords, and the
// dispatcher that App.tsx's keydown listener and the terminal's key handler call.
//
// Every chord carries Mod (⌘ on a Mac, Ctrl elsewhere): a bare key is never a shortcut, so typing and the terminal's own
// keys are never swallowed. Pure apart from the small store of rebindings, so it is tested without a DOM.
import { t } from "../i18n";
import type { IconName } from "../ui/icons";
import { herdrOwnsKey, inFullSurface } from "./terminal-conflicts";

// ── platform ─────────────────────────────────────────────

export type Platform = "mac" | "other";

/** ⌘ is Mod on Apple platforms (Mac, iPad Safari asking for the desktop site), Ctrl everywhere else. */
export function platformOf(nav?: { platform?: string; userAgent?: string; userAgentData?: { platform?: string } }): Platform {
  const hint = nav?.userAgentData?.platform || nav?.platform || nav?.userAgent || "";
  return /mac|iphone|ipad|ipod/i.test(hint) ? "mac" : "other";
}

let detected: Platform | null = null;
export function currentPlatform(): Platform {
  detected ??= platformOf(typeof navigator === "undefined" ? undefined : navigator);
  return detected;
}

/** What the modifier is called on this platform, for messages: "needs Ctrl" / "needs ⌘". */
export const modName = (p: Platform) => (p === "mac" ? "⌘" : "Ctrl");

// ── chords ───────────────────────────────────────────────

/**
 * A chord is written platform-independently, modifiers in a fixed order and then the key: "Mod+Alt+Shift+Up".
 * Mod is required. A key is a letter, a digit, one of `,./;'[]\-=\``, Up / Down / Left / Right, Enter, Space, Home / End /
 * PageUp / PageDown or F1–F12. "1-9" stands for the digits 1 to 9 together (the one command that takes a number).
 */
export interface Chord {
  alt: boolean;
  shift: boolean;
  key: string;
}

export const DIGITS = "1-9";

const PUNCTUATION = ",./;'[]\\-=`";
const NAMED = ["Up", "Down", "Left", "Right", "Enter", "Space", "Home", "End", "PageUp", "PageDown"];

function normalKey(raw: string): string | null {
  if (raw === DIGITS) return DIGITS;
  if (raw.length === 1) {
    if (/[a-z]/i.test(raw)) return raw.toUpperCase();
    if (/[0-9]/.test(raw) || PUNCTUATION.includes(raw)) return raw;
    return null;
  }
  const named = NAMED.find((n) => n.toLowerCase() === raw.toLowerCase());
  if (named) return named;
  const f = raw.match(/^f([1-9]|1[0-2])$/i);
  return f ? `F${f[1]}` : null;
}

/** "Mod+Shift+P" → its parts; null when it is not a chord (no Mod, no key, an unknown key or modifier). */
export function parseChord(text: string): Chord | null {
  const parts = text.split("+").map((s) => s.trim());
  const key = normalKey(parts.pop() ?? "");
  if (!key || !parts.length) return null;
  let mod = false;
  const c: Chord = { alt: false, shift: false, key };
  for (const p of parts) {
    const m = p.toLowerCase();
    if (m === "mod" || m === "ctrl" || m === "control" || m === "cmd" || m === "command" || m === "meta") mod = true;
    else if (m === "alt" || m === "option" || m === "opt") c.alt = true;
    else if (m === "shift") c.shift = true;
    else return null;
  }
  return mod ? c : null;
}

const chordText = (c: Chord) => ["Mod", c.alt && "Alt", c.shift && "Shift", c.key].filter(Boolean).join("+");

/** The chords a binding stands for: itself, or the nine of "Mod+1-9". */
export function expandChord(text: string): string[] {
  const c = parseChord(text);
  if (!c) return [];
  return c.key === DIGITS ? Array.from({ length: 9 }, (_, i) => chordText({ ...c, key: String(i + 1) })) : [chordText(c)];
}

const ARROWS: Record<string, string> = { Up: "↑", Down: "↓", Left: "←", Right: "→" };

/** A chord as the keycaps it is drawn with: ["Ctrl", "Alt", "B"] on Windows / Linux, ["⌥", "⌘", "B"] on a Mac. */
export function chordParts(text: string, platform: Platform = currentPlatform()): string[] {
  const c = parseChord(text);
  if (!c) return [];
  const key = c.key === DIGITS ? "1–9" : (ARROWS[c.key] ?? c.key);
  return platform === "mac" ? [c.alt && "⌥", c.shift && "⇧", "⌘", key].filter((s): s is string => Boolean(s)) : ["Ctrl", c.alt && "Alt", c.shift && "Shift", key].filter((s): s is string => Boolean(s));
}

/** One line of text for a chord: "⌥⌘B" or "Ctrl+Alt+B". */
export function formatChord(text: string, platform: Platform = currentPlatform()): string {
  return chordParts(text, platform).join(platform === "mac" ? "" : "+");
}

const ARIA_KEYS: Record<string, string> = { Up: "ArrowUp", Down: "ArrowDown", Left: "ArrowLeft", Right: "ArrowRight", Space: "Space" };

/** A chord as `aria-keyshortcuts` writes it ("Meta+Alt+P" on a Mac, "Control+Alt+P" elsewhere); "" for none or 1–9. */
export function ariaKeyshortcuts(text: string, platform: Platform = currentPlatform()): string {
  const c = parseChord(text);
  if (!c || c.key === DIGITS) return "";
  return [platform === "mac" ? "Meta" : "Control", c.alt && "Alt", c.shift && "Shift", ARIA_KEYS[c.key] ?? c.key].filter(Boolean).join("+");
}

// ── keyboard events → chords ─────────────────────────────

/** The parts of a KeyboardEvent the shortcuts read (so they are tested with plain objects). */
export interface KeyEventLike {
  type?: string;
  key: string;
  code?: string;
  keyCode?: number;
  isComposing?: boolean;
  repeat?: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  getModifierState?: (key: string) => boolean;
}

// event.key spellings of the keys chords use (when there is no code to go by)
const KEY_NAMES: Record<string, string> = { ArrowUp: "Up", ArrowDown: "Down", ArrowLeft: "Left", ArrowRight: "Right", " ": "Space" };

const CODE_KEYS: Record<string, string> = {
  Comma: ",", Period: ".", Slash: "/", Semicolon: ";", Quote: "'", BracketLeft: "[", BracketRight: "]", Backslash: "\\", Minus: "-", Equal: "=", Backquote: "`",
  ArrowUp: "Up", ArrowDown: "Down", ArrowLeft: "Left", ArrowRight: "Right", Enter: "Enter", NumpadEnter: "Enter", Space: "Space",
  Home: "Home", End: "End", PageUp: "PageUp", PageDown: "PageDown",
};

/** The key an event is for, in the chord's spelling; null for a modifier on its own or a key chords do not use (Esc, Tab…). */
function eventKey(e: Pick<KeyEventLike, "key" | "code">): string | null {
  const code = e.code ?? "";
  // digits and punctuation by position: Shift (or a layout) changes what they type, not which key they are
  const digit = code.match(/^(?:Digit|Numpad)([0-9])$/);
  if (digit) return digit[1]!;
  // a letter by what it types (a Dvorak or AZERTY keyboard follows its labels), or by its key when Option / Alt composed
  // it into another character (⌥B types ∫)
  if (e.key.length === 1 && /[a-z]/i.test(e.key)) return e.key.toUpperCase();
  const letter = code.match(/^Key([A-Z])$/);
  if (letter) return letter[1]!;
  if (CODE_KEYS[code]) return CODE_KEYS[code]!;
  return normalKey(KEY_NAMES[e.key] ?? e.key);
}

/**
 * The chord an event presses, with whatever modifiers it holds: `mod` says whether Mod (and nothing that stands in for
 * it: Ctrl on a Mac is the terminal's, the Windows key is the system's) is down. null while only modifiers are down.
 */
export function eventChord(e: KeyEventLike, platform: Platform = currentPlatform()): (Chord & { mod: boolean }) | null {
  const key = eventKey(e);
  if (!key) return null;
  // AltGr (Ctrl+Alt on some Windows layouts) types characters: it is not Mod+Alt
  if (e.getModifierState?.("AltGraph")) return { alt: e.altKey, shift: e.shiftKey, key, mod: false };
  const mod = platform === "mac" ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
  return { alt: e.altKey, shift: e.shiftKey, key, mod };
}

/** The canonical chord of a keydown that has Mod; null for anything else (a bare key is never a shortcut). */
export function chordOfEvent(e: KeyEventLike, platform: Platform = currentPlatform()): string | null {
  const c = eventChord(e, platform);
  return c?.mod ? chordText(c) : null;
}

// ── the commands ─────────────────────────────────────────

/** Where a command works: everywhere, on a conversation / terminal page, or on the sidebar. */
export type ShortcutScope = "global" | "session" | "sidebar";

export const SCOPE_LABEL: Record<ShortcutScope, string> = { global: t("lib-shortcuts.scope_global"), session: t("lib-shortcuts.scope_session"), sidebar: t("lib-shortcuts.scope_sidebar") };

export interface ShortcutDef {
  id: string;
  /** What the settings, the help overlay and the command palette call it. */
  label: string;
  /** The default chord (platform-independent, see Chord). */
  chord: string;
  scope: ShortcutScope;
  /** Still works with a dialog or the palette open: the ones that open those, and the next question, which leaves a
   *  task's window itself (views/cockpit/RailHost.tsx). */
  overlay?: boolean;
  /** Fires again while held (walking the sidebar's rows). */
  repeat?: boolean;
  icon?: IconName;
}

/** The app's commands, each with a chord of its own. */
export const SHORTCUTS: readonly ShortcutDef[] = [
  { id: "jump", label: t("lib-shortcuts.cmd_jump"), chord: "Mod+K", scope: "global", overlay: true, icon: "search" },
  { id: "commands", label: t("lib-shortcuts.cmd_commands"), chord: "Mod+Shift+P", scope: "global", overlay: true, icon: "run" },
  { id: "help", label: t("lib-shortcuts.cmd_help"), chord: "Mod+/", scope: "global", overlay: true, icon: "keyboard" },
  { id: "settings", label: t("lib-shortcuts.cmd_settings"), chord: "Mod+,", scope: "global", overlay: true, icon: "gear" },
  // Mod+Alt+P: P for Persona, free in Chrome / Safari / Firefox and not a terminal's control key (Mod+Shift+P is the
  // palette, Mod+P the browser's print)
  { id: "persona", label: t("lib-shortcuts.cmd_persona"), chord: "Mod+Alt+P", scope: "global", icon: "chat" },
  { id: "machine", label: t("lib-shortcuts.cmd_machine"), chord: `Mod+${DIGITS}`, scope: "global", icon: "machine" },
  { id: "left-sidebar", label: t("lib-shortcuts.cmd_left_sidebar"), chord: "Mod+Alt+B", scope: "global", icon: "sidebar" },
  { id: "rail", label: t("lib-shortcuts.cmd_rail"), chord: "Mod+\\", scope: "global", icon: "sidebar" },
  { id: "maximize", label: t("lib-shortcuts.cmd_maximize"), chord: "Mod+Shift+Enter", scope: "global", icon: "layers" },
  { id: "terminal-chat", label: t("lib-shortcuts.cmd_terminal_chat"), chord: "Mod+Alt+J", scope: "session", icon: "terminal" },
  { id: "terminal-mode", label: t("terminal-full.cmd_terminal_mode"), chord: "Mod+Alt+F", scope: "session", icon: "sidebar" },
  { id: "right-panel", label: t("lib-shortcuts.cmd_right_panel"), chord: "Mod+B", scope: "session", icon: "sidebar" },
  { id: "focus-input", label: t("lib-shortcuts.cmd_focus_input"), chord: "Mod+I", scope: "session", icon: "keyboard" },
  // Persona's own: the first waiting card answers from the keyboard while it has focus (lib/card-keys.ts). Mod+Alt+Enter
  // is free — Mod+Enter is the dialogs' (reserved above), Mod+Shift+Enter maximizes, and ⌘⌥⏎ / Ctrl+Alt+Enter is no
  // browser or system key
  { id: "focus-card", label: t("lib-shortcuts.cmd_focus_card"), chord: "Mod+Alt+Enter", scope: "session", icon: "enter" },
  { id: "prev-tab", label: t("lib-shortcuts.cmd_prev_tab"), chord: "Mod+Alt+Left", scope: "session", icon: "arrowLeft" },
  { id: "next-tab", label: t("lib-shortcuts.cmd_next_tab"), chord: "Mod+Alt+Right", scope: "session", icon: "arrowRight" },
  { id: "prev-row", label: t("lib-shortcuts.cmd_prev_row"), chord: "Mod+Alt+Up", scope: "sidebar", repeat: true, icon: "up" },
  { id: "next-row", label: t("lib-shortcuts.cmd_next_row"), chord: "Mod+Alt+Down", scope: "sidebar", repeat: true, icon: "arrowDown" },
  { id: "collapse-tree", label: t("lib-shortcuts.cmd_collapse_tree"), chord: "Mod+Alt+Shift+Up", scope: "sidebar", icon: "chevron" },
  { id: "expand-tree", label: t("lib-shortcuts.cmd_expand_tree"), chord: "Mod+Alt+Shift+Down", scope: "sidebar", icon: "chevron" },
  { id: "next-need", label: t("lib-shortcuts.cmd_next_need"), chord: "Mod+J", scope: "global", overlay: true, icon: "ask" },
];

/**
 * Keys a component handles itself, where it is the one that knows if they apply (the terminal's find bar defers to the
 * browser's own find when nothing is being driven). They are not in the registry, so they are not rebound and the
 * dispatcher never sees them; they are reserved (so no command is bound to them) and listed in the help and the settings.
 */
export interface LocalShortcut {
  id: string;
  label: string;
  /** The chord on each platform. */
  chord: Record<Platform, string>;
  /** What else to know, one line. */
  note?: string;
}

export const LOCAL_SHORTCUTS: readonly LocalShortcut[] = [
  { id: "terminal-find", label: t("lib-shortcuts.local_terminal_find"), chord: { mac: "Mod+F", other: "Mod+Shift+F" }, note: t("lib-shortcuts.local_terminal_find_note") },
];

// ── the bindings ─────────────────────────────────────────

/** Command id → chord. The defaults are the bindings: the web client has no rebinding. */
export type Bindings = Record<string, string>;

export const BINDINGS: Bindings = Object.fromEntries(SHORTCUTS.map((s) => [s.id, s.chord]));

/** A command's chord in a line of text, for a control's tooltip. */
export const chordKeys = (id: string) => formatChord(BINDINGS[id] ?? "");

// ── handlers and the dispatcher ──────────────────────────

/** Where the key was pressed: in a terminal (xterm's helper textarea), in a text field, or on the page. */
export type FocusKind = "terminal" | "input" | "page";

/** Elements that type; whoever reads them (the dispatcher's focusKind, a card's own keys) needs the same list. */
export const EDITABLE = "input, textarea, select, [contenteditable=''], [contenteditable='true']";

interface ElementLike {
  closest?: (selector: string) => unknown;
  tagName?: string;
  isContentEditable?: boolean;
}

export function focusKind(target: unknown): FocusKind {
  const el = target as ElementLike | null;
  if (!el || typeof el.closest !== "function") return "page";
  if (el.closest(".xterm")) return "terminal";
  if (el.closest(EDITABLE) || el.isContentEditable) return "input";
  return "page";
}

export interface ShortcutCall {
  /** Where the key was pressed. */
  focus: FocusKind;
  /** The digit of the chord, for the command that takes 1–9. */
  digit?: number;
  /** Set when the key started it; undefined when the command palette runs it. */
  event?: KeyEventLike;
}

/** Returns false when the command does not apply here (no conversation on the page…): the key is then left alone. */
export type ShortcutHandler = (call: ShortcutCall) => boolean | void;

const handlers = new Map<string, ShortcutHandler>();

/** Registers what a command does (the shell does, while it is mounted); returns the way to take it back. */
export function registerShortcut(id: string, run: ShortcutHandler): () => void {
  handlers.set(id, run);
  return () => {
    if (handlers.get(id) === run) handlers.delete(id);
  };
}

export const handlerOf = (id: string): ShortcutHandler | undefined => handlers.get(id);

/** Runs a command by its id (the command palette): false when it has no handler here or the handler says it does not apply. */
export function runShortcut(id: string, call: Partial<ShortcutCall> = {}): boolean {
  const run = handlers.get(id);
  if (!run) return false;
  return run({ focus: "page", ...call }) !== false;
}

/** The commands a key press is for, in the registry's order, and the digit for 1–9. */
export function matchShortcuts(e: KeyEventLike, bindings: Bindings = BINDINGS, platform: Platform = currentPlatform()): { def: ShortcutDef; digit?: number }[] {
  const chord = e.isComposing || e.keyCode === 229 ? null : chordOfEvent(e, platform);
  if (!chord) return [];
  return SHORTCUTS.flatMap((def) => {
    const bound = bindings[def.id] ?? def.chord;
    if (!expandChord(bound).includes(chord)) return [];
    return [{ def, digit: parseChord(bound)?.key === DIGITS ? Number(chord.split("+").pop()) : undefined }];
  });
}

/**
 * The terminal's key handler asks this first: true when the key is one of the app's shortcuts (the app takes it, xterm
 * must not send it to the program). One call is all the terminal needs: `if (passesToApp(e)) return false`.
 */
export function passesToApp(e: KeyEventLike, bindings: Bindings = BINDINGS, platform: Platform = currentPlatform()): boolean {
  return matchShortcuts(e, bindings, platform).some(({ def }) => handlers.has(def.id));
}

export interface Dispatchable extends KeyEventLike {
  target?: unknown;
  defaultPrevented?: boolean;
  preventDefault(): void;
  stopPropagation(): void;
}

export interface DispatchEnv {
  platform?: Platform;
  bindings?: Bindings;
  /** A dialog or the palette is open: only the commands that work over them run. */
  overlay?: boolean;
}

/** Runs the command a keydown is for. true: it did, and the event is consumed (no browser action, no one else sees it). */
export function dispatchKey(e: Dispatchable, env: DispatchEnv = {}): boolean {
  if (e.defaultPrevented) return false;
  // herdr's own key in its full surface (Ctrl+B, its prefix, where Mod is Ctrl) is not a shortcut there (lib/terminal-conflicts.ts)
  if (herdrOwnsKey(e) && inFullSurface(e.target)) return false;
  for (const { def, digit } of matchShortcuts(e, env.bindings, env.platform)) {
    const run = handlers.get(def.id);
    if (!run || env.overlay && !def.overlay) continue;
    // held down: one toggle, not a flicker (the browser's own action for the chord is still held off)
    if ((!e.repeat || def.repeat) && run({ focus: focusKind(e.target), digit, event: e }) === false) continue;
    e.preventDefault();
    e.stopPropagation();
    return true;
  }
  return false;
}
