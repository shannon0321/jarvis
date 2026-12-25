// The pages of a phone, which lie on each other: it shows the one on top and names the one under it. A wide window has the same in
// columns: the last page with an address in the middle, and what was opened last beside it on the right.
import type { Column, Under } from "./entry";
import { placeAt, type Place } from "./page-name";
import { pageKey, type Route } from "./router";

/** What an entry has on the screen. `sidebar`: the phone's is open; `overview`: an Agent's. */
export interface Screen { route: Route; under?: Under; column: Column; sidebar: boolean; overview?: boolean }

export const isMain = (place: Place) => "route" in place && place.route.name === "persona";

/** What the column shows. */
export const placeOf = ({ task, panel }: Pick<Column, "task" | "panel">): Place => panel ? { panel: panel.kind } : task ? { task: task.id, title: task.title } : { panel: "tasks" };

/** The page on top. */
const pageOver = ({ route, sidebar, overview }: Screen): Place => overview ? { panel: "overview" } : sidebar ? { panel: "sidebar" } : { route };
export const pageOn = (screen: Screen): Place => screen.column.over ? placeOf(screen.column) : pageOver(screen);

/** Where the way back from the page on top leads, and how many entries that is. Main is the bottom, and what a phone starts on
 *  lies on it. */
export function pageUnder(screen: Screen): { place: Place; steps: number } | undefined {
  const { route, under, column, sidebar, overview } = screen;
  if (column.over) return { place: column.was?.over ? placeOf(column.was) : pageOver(screen), steps: 1 };
  if (sidebar || overview) return { place: { route }, steps: 1 };
  return route.name === "persona" ? undefined : openedOn(under) ?? { place: placeAt("/"), steps: 1 };
}
function openedOn(under: Under | undefined) {
  if (!under) return undefined;
  const { path, steps, task, on } = under;
  return { place: on === "task" ? placeOf({ task }) : on ? { panel: on } : placeAt(path), steps };
}

const keyOf = (place: Place) => "route" in place ? pageKey(place.route) : JSON.stringify("task" in place ? [place.task] : place.panel);

/** How the phone gets from one screen to another: not at all while the page on top is the same one, nor when the sidebar comes
 *  over it from the left or goes back there, nor for the overview, which turns by itself (views/chat/ChatOverview.tsx). `moved`:
 *  which way the entries went. */
export function turnBetween(...[from, to, moved]: [Screen, Screen, "on" | "back" | undefined]) {
  [from, to] = [from, to].map((screen) => ({ ...screen, overview: false }));
  if (keyOf(pageOn(from)) === keyOf(pageOn(to))) return undefined;
  const slides = from.sidebar !== to.sidebar && !from.column.over && !to.column.over && pageKey(from.route) === pageKey(to.route);
  return slides ? undefined : moved;
}
