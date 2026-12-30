// What is on the screen, as the browser's history has it: the address says which page has the middle, and the entry's state says
// what lies under that page and what stands in the right column. An entry shows what it says, so Back, Forward and a reload are
// right by themselves, and nothing has to be remembered.
import { useSyncExternalStore } from "react";
import { overlayDepth, pageState, takeOverlayEntry } from "./back-close";
import { stripBase } from "./base";
import type { Panel } from "./panel";

export interface SessionStep { mid: string; sid: string }
export interface TaskStep { id: string; title: string }
/** A shared chat in the column: a quick look into it, or the tasks that came of it and who reads it. */
export interface ChatStep { id: string; view: "peek" | "tasks"; goal?: string }

/** The right column. `task`: the one it shows; null: the list of all; without it nobody has said, and an Agent's page
 *  shows its live inspector while resolving its task. `inspector`: the selected session, or true for the focused Agent, with
 *  `task` naming where Back leads. `chat`: a shared chat shown instead of both. `panel`: what stands on that. `over`: how many
 *  entries the column has put on its page's own; where it has no room beside the page, it lies over it while there are some.
 *  `was`: what the entry right under shows, while that is the same page's. `at`: how far down it was when something was opened
 *  from here. */
export interface Column { task?: TaskStep | null; inspector?: boolean | SessionStep; chat?: ChatStep; panel?: Panel; over?: number; was?: Omit<Column, "was">; at?: number }

/** What lies under a page: the address it was opened from, the task that stood beside that and what lay on it, or that this one was
 *  picked in the sidebar; and how many entries under the page's own both that and Main are. */
export interface Under { path: string; steps: number; main?: number; task?: TaskStep; chat?: ChatStep; on?: Panel["kind"] | "task" | "tasks" | "inspector" | "chat" | "sidebar" }

const COLUMN = "personaColumn", UNDER = "personaUnder", SIDEBAR = "personaSidebar";
type State = Record<string, unknown>;
const stateOf = (state: unknown): State => state && typeof state === "object" ? state as State : {};
const here = (): unknown => typeof history === "undefined" ? null : history.state;
/** The address in the app, without the sub-path it is served at. */
export const address = () => stripBase(location.pathname) + location.search;

export function underEntry(state = here()): Under | undefined {
  const under = stateOf(state)[UNDER] as Under | undefined;
  return under && typeof under === "object" && String(under.path).startsWith("/") ? under : undefined;
}

// the same objects for as long as they say the same, so that whoever holds one sees when it was asked for anew (openPanel)
let read: { state: unknown; said: string; column: Column } = { state: null, said: "{}", column: {} };
export function column(): Column {
  const state = here();
  if (state === read.state) return read.column;
  const now = stateOf(state)[COLUMN] as Column | undefined, said = JSON.stringify(now ?? {});
  read = said === read.said ? { ...read, state } : { state, said, column: now ?? {} };
  return read.column;
}

/** The sidebar of a phone is a page: it has an entry of its own over the page it was opened on, and what is picked there comes
 *  over it. */
export const onSidebar = () => Boolean(stateOf(here())[SIDEBAR]);
/** How many entries stand over the page's own. */
export const entriesOver = () => overlayDepth() + Number(onSidebar()) + (column().over ?? 0);
/** How far a new entry stands over the one showing now: it takes the place of a dialog or a menu that is open. */
const up = () => Math.max(1, overlayDepth());

let revision = 0;
const listeners = new Set<() => void>();
let moved: "on" | "back" | undefined;
/** Which way the last change went: on to something new, or back; undefined when an entry only says something else. */
export const lastMove = () => moved;
function changed(way: typeof moved) {
  moved = way;
  revision++;
  for (const listener of listeners) listener();
}
if (typeof addEventListener !== "undefined") addEventListener("popstate", () => changed("back"));

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};
/** Draws again whenever another entry is on, or this one says something else. */
export const useEntry = () => useSyncExternalStore(subscribe, () => revision);
export const useColumn = () => useSyncExternalStore(subscribe, column, column);

let scrolled: (() => number) | undefined;
/** Whoever draws the column can tell how far down it is. */
export const columnScroll = (read: typeof scrolled) => { scrolled = read; };

/** A new entry on top. From inside an open overlay (a drawer's link, a dialog's action) it takes the overlay's, so Back goes to the
 *  page under that, not to a dead copy of it (#1996). */
export function pushEntry(state: State, url?: string) {
  const at = overlayDepth() ? 0 : scrolled?.();
  if (at) history.replaceState({ ...stateOf(here()), [COLUMN]: { ...column(), at } }, "");
  if (takeOverlayEntry()) history.replaceState(state, "", url);
  else history.pushState(state, "", url);
  changed("on");
}
/** This entry says something else, or is another page's. It keeps the mark of an overlay that is open over it. */
export function changeEntry(state: State | null, url?: string, way?: "back") {
  history.replaceState(state, "", url);
  changed(way);
}

/** What a page opened from the one showing now says of it. `main`: that one is Main. `picked`: in the sidebar. */
export function openedHere(main: boolean, picked = onSidebar()): State {
  const { task, inspector, chat, panel, over = 0 } = column(), was = underEntry(), steps = up(), page = steps + Number(onSidebar()) + over;
  const down = main ? page : was?.main && was.main + page;
  const on = picked ? "sidebar" : over ? panel?.kind ?? (chat ? "chat" : inspector ? "inspector" : task ? "task" : "tasks") : undefined;
  return { [UNDER]: { path: address(), steps, ...(down && { main: down }), ...(task && { task }), ...(on === "chat" && { chat }), ...(on && { on }) } satisfies Under };
}
/** The same page at another place in it lies on what it lay on. */
export function samePage(): State {
  const under = underEntry(), by = up() + Number(onSidebar()) + (column().over ?? 0);
  return under ? { [UNDER]: { ...under, steps: under.steps + by, ...(under.main && { main: under.main + by }) } satisfies Under } : {};
}
/** What a new page's entry says of the column. */
export const withColumn = (next: Pick<Column, "task" | "inspector" | "chat" | "panel">): State => ({ [COLUMN]: next });

/** One step on in the column of the page showing now. */
export function stepColumn(next: Pick<Column, "task" | "inspector" | "chat" | "panel">) {
  const { was: _, ...was } = column();
  read = { ...read, said: "" };
  pushEntry({ ...pageState(here()), [COLUMN]: { ...next, over: (was.over ?? 0) + up(), was } satisfies Column });
}
/** What the column shows here is this, from now on. */
export function sayColumn(next: Pick<Column, "task" | "inspector" | "chat" | "panel">, way?: "back") {
  const { over, was } = column();
  read = { ...read, said: "" };
  changeEntry({ ...stateOf(here()), [COLUMN]: { ...next, ...(over && { over, was }) } satisfies Column }, undefined, way);
}

export function openSidebarPage() {
  if (!onSidebar()) pushEntry({ ...pageState(here()), [SIDEBAR]: true });
}
/** A page inside the one showing now, without one of its own (a category of Settings, an extension's inner page): Back takes it
 *  off. */
export function pushInner(state: State, url = location.href) {
  pushEntry({ ...pageState(here()), ...openedHere(false, false), ...withColumn({ task: column().task }), ...state }, url);
}
