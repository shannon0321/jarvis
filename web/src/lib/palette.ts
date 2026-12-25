// The palette's state (views/Palette.tsx): open, what is typed, and its two modes. ⌘K jumps to a conversation or a
// terminal pane, `>` (or ⌘⇧P) lists commands. Other modules add commands through `registerContextCommands`. What it
// lists is worked out in palette-search.ts.
import { useSyncExternalStore } from "react";
import type { Route } from "./router";
import type { IconName } from "../ui/icons";

// ── state ────────────────────────────────────────────────

export type PaletteMode = "jump" | "command";

export interface PaletteState {
  open: boolean;
  query: string;
}

/** `>` first (spaces before it allowed) is command mode; the rest is what is searched for. */
export function parseQuery(query: string): { mode: PaletteMode; text: string } {
  const q = query.trimStart();
  return q.startsWith(">") ? { mode: "command", text: q.slice(1).trim() } : { mode: "jump", text: query.trim() };
}

let state: PaletteState = { open: false, query: "" };
const subscribers = new Set<() => void>();

function set(next: PaletteState) {
  if (next.open === state.open && next.query === state.query) return;
  state = next;
  subscribers.forEach((f) => f());
}

export const getPalette = () => state;
export const openPalette = (mode: PaletteMode = "jump") => set({ open: true, query: mode === "command" ? ">" : "" });
export const closePalette = () => set({ open: false, query: "" });
/** Opens on `query` to change it: the Agents list's query chip (#6589). */
export const openPaletteWith = (query: string) => set({ open: true, query });
export const setPaletteQuery = (query: string) => set({ open: state.open, query });

/** The key of a mode: opens that mode; pressed again in it, closes (⌘K ⌘K, ⌘⇧P ⌘⇧P); the other mode's key switches. */
export function togglePalette(mode: PaletteMode) {
  if (state.open && parseQuery(state.query).mode === mode) closePalette();
  else openPalette(mode);
}

export function usePalette(): PaletteState {
  return useSyncExternalStore(
    (f) => {
      subscribers.add(f);
      return () => void subscribers.delete(f);
    },
    getPalette,
    getPalette,
  );
}

// ── commands ─────────────────────────────────────────────

/** What a command needs to know about where the user is. */
export interface PaletteContext {
  route: Route;
  /** The conversation on the page (a session's, or the pane a tab opens on). */
  pane?: { mid: string; sid: string };
}

export interface PaletteCommand {
  /** Unique among commands; a provider's own ids are prefixed by the provider. */
  id: string;
  title: string;
  /** Drawn quieter after the title: what it acts on ("Go back to the previous conversation": that conversation's title). */
  detail?: string;
  /** The group it is listed under: a heading in the list, also searched. */
  section?: string;
  /** The section holds a name (the pane's, the space's): its heading is drawn as written, not in a label's capitals. */
  sectionAsWritten?: boolean;
  icon?: IconName;
  /** Its shortcut, in the chord spelling (shortcuts.ts); drawn as keycaps on its row. */
  chord?: string;
  /** More words that find it. */
  keywords?: string;
  /** A destructive one is drawn in the danger colour. */
  danger?: boolean;
  run: () => void;
}

/**
 * Other modules add commands to the palette's command mode (`>`, ⌘⇧P) here — for example the actions of the node the
 * user is on. A provider is called each time the palette lists commands, with where the user is, and returns that
 * moment's commands (none is fine); one that throws is skipped. Returns the way to take the provider back:
 *
 *   useEffect(() => registerContextCommands((ctx) => ctx.pane ? [{ id: "agent:rename", section: "Agent", title: "Rename…", run: … }] : []), []);
 */
export type ContextCommandProvider = (ctx: PaletteContext) => PaletteCommand[];

const providers = new Set<ContextCommandProvider>();

export function registerContextCommands(provider: ContextCommandProvider): () => void {
  providers.add(provider);
  return () => void providers.delete(provider);
}

/** The commands the providers offer for this context, in the order the providers registered; the first of a repeated id wins. */
export function contextCommands(ctx: PaletteContext): PaletteCommand[] {
  const seen = new Set<string>();
  const out: PaletteCommand[] = [];
  for (const provider of providers) {
    let list: PaletteCommand[] = [];
    try {
      list = provider(ctx) ?? [];
    } catch {
      continue;
    }
    for (const c of list) {
      if (seen.has(c.id)) continue;
      seen.add(c.id);
      out.push(c);
    }
  }
  return out;
}
