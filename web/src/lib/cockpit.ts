// How the owner has the cockpit laid out: whether the rail stands open or is folded to its strip (kept in this browser), what in it
// is listed whole, and which question the tray over the message box shows (views/cockpit/DecisionDock.tsx). What the
// rail shows is the history entry's to say (lib/entry.ts).
import { useSyncExternalStore } from "react";
import { storedValue, storeValue } from "./compatibility";

export type RailMode = "open" | "strip";
export const RAIL_KEY = "persona.rail";
/** Under this width the rail folds to its strip by itself, and stands again when there is room. */
export const RAIL_FITS = "(min-width: 1280px)";

export interface CockpitState {
  /** What the owner chose; a narrow window folds the rail whatever it says. */
  rail: RailMode;
  /** What the owner folded out, or back where it stands open by itself, by name: a zone of the rail, else it shows its first rows;
   *  a fold of the task tree, pressed open (`xo:`) or shut (`xs:`, UnifiedTree.tsx); a part of a task's details. */
  whole: readonly string[];
  /** The question standing open in the tray, by its key; none: the first. */
  openNeed?: string;
  /** The tray is one line, so that the owner can write first. */
  trayFolded: boolean;
  /** A question was asked for: the tray takes the keyboard as it shows it. */
  summoned: boolean;
}

function stored(): RailMode {
  try {
    return storedValue(RAIL_KEY) === "strip" ? "strip" : "open";
  } catch {
    return "open";
  }
}

let state: CockpitState = { rail: stored(), whole: [], trayFolded: false, summoned: false };
const listeners = new Set<() => void>();
const set = (patch: Partial<CockpitState>) => {
  if ((Object.keys(patch) as (keyof CockpitState)[]).every((key) => patch[key] === state[key])) return;
  state = { ...state, ...patch };
  for (const listener of listeners) listener();
};

/** Which question it is, whatever became of it since: a new version of it keeps its place. */
export const questionOf = (key: string | undefined) => key?.slice(0, key.lastIndexOf("@"));

/** The question the tray shows of those that wait: the one asked for, else its newer version, else the one at `place`, else the first. */
export function shownQuestion<T extends { key: string }>(needs: readonly T[], openNeed: string | undefined, place = 0): T | undefined {
  return needs.find(({ key }) => key === openNeed) ?? needs.find(({ key }) => questionOf(key) === questionOf(openNeed)) ?? needs[place] ?? needs[0];
}

export const getCockpit = () => state;
export const setWhole = (name: string, on: boolean) => set({ whole: on ? [...state.whole.filter((x) => x !== name), name] : state.whole.filter((x) => x !== name) });
/** Has the tray show `need`, and gives it the keyboard. */
export const showNeed = (need: string) => set({ openNeed: need, trayFolded: false, summoned: true });
export const needShown = () => set({ summoned: false });
export const setOpenNeed = (openNeed: string | undefined) => set({ openNeed });
export const foldTray = (trayFolded: boolean) => set({ trayFolded });

export function setRail(rail: RailMode) {
  set({ rail });
  try {
    storeValue(RAIL_KEY, rail);
  } catch {
    // storage refused (private mode): the choice lasts this page only
  }
}

if (typeof addEventListener !== "undefined") {
  // another tab folding or opening it
  addEventListener("storage", (e) => { if (e.key === RAIL_KEY || e.key === null) set({ rail: stored() }); });
}

export function useCockpit(): CockpitState {
  return useSyncExternalStore((listener) => {
    listeners.add(listener);
    return () => void listeners.delete(listener);
  }, getCockpit, getCockpit);
}
