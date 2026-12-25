import { storedValue } from "../../../lib/compatibility";
import { NO_MODIFIERS, type Modifiers, type TerminalPalette } from "../../../lib/terminal";
import type { CellRow } from "../../../lib/terminal-cells";
import { parseMouseMode, type MouseMode } from "../../../lib/terminal-mouse";
import { parseCursorStyle, parseFlag, type CursorStyle } from "../../../lib/terminal-details";
import { readTerminalRenderer, type TerminalRenderer } from "../../../lib/labs";
import type { FindMarks } from "../../../lib/terminal-search";
import { viewChanged } from "./view-patch";

/** Driving: not asked (off), asked (starting), granted (active), another program holds it and the user is to say
 * whether to take it (busy), or watching although it wanted to drive (declined, `why`). */
type Control = "off" | "starting" | "active" | "busy" | "declined";
type Why = "" | "taken" | "lost" | "unsupported" | "chosen";

export interface FeedView {
  /** xterm is loaded and open. */
  ready: boolean;
  mode: "stream" | "poll";
  control: Control;
  why: Why;
  note: string;
  /** The user wants to drive it ("Take control") rather than watch ("View only"); remembered across terminals. */
  wants: boolean;
  /** xterm is the pane's size (watching): the panel scrolls over it instead of fitting it. */
  pinned: boolean;
  cols: number;
  rows: number;
  /** The first screen arrived (or the first read failed). */
  loaded: boolean;
  offline: boolean;
  /** What is shown may be old: the status bar is up and the screen dimmed. */
  stale: boolean;
  failure: string | null;
  /** A paste of several lines waiting for "Paste". */
  pasting: string | null;
  /** Files being sent to the computer to be pasted by path ("Uploading …"), null when none are. */
  uploading: string | null;
  /** Files are being dragged over the panel. */
  dropping: boolean;
  /** Text is selected in xterm (the key bar's copy). */
  selection: boolean;
  /** The key bar's ctrl / alt / shift: they apply to the next key, from the bar or typed. */
  mods: Modifiers;
  /** Who gets the mouse while driving: the program (via herdr, Shift selects here) or this page (Shift sends it on). */
  mouse: MouseMode;
  /** Pages of herdr's history above the screen, oldest first (watching only, iOS TerminalFeed.older). */
  older: CellRow[];
  /** Reading history: the screen stays as it was until "Back to latest". */
  paused: boolean;
  loadingOlder: boolean;
  hasOlder: boolean;
  /** The page reached the start of what herdr keeps (about 1000 lines). */
  atLimit: boolean;
  /** "Wrap": long rows fold at the panel's width while watching (remembered). */
  wrap: boolean;
  fontSize: number;
  /** The terminal's font stack (with Chinese scaled to two cells once that font loads). */
  fontFamily: string;
  /** The screen as rows the page draws ("Wrap" while watching); null while xterm draws it. */
  screen: ScreenRows | null;
  /** xterm's colors, for the rows the page draws (the terminal's Appearance: the page's light / dark, or its own). */
  palette: TerminalPalette | null;
  /** "Cursor style" / "Blinking cursor": options in "Terminal settings" (remembered). */
  cursorStyle: CursorStyle;
  cursorBlink: boolean;
  /** Settings › Labs › Terminal renderer as this view opened with it (lib/labs.ts): read once, when the view is made, so
   *  changing it in Labs leaves this view as it is and applies to the next terminal opened. */
  rendererChosen: TerminalRenderer;
  /** What draws this view right now: "standard" until the WebGL addon has loaded, and again after it failed. */
  renderer: TerminalRenderer;
  /** WebGL was chosen but failed in this view (no WebGL, or the GPU context was lost): it draws with the standard renderer. */
  rendererFellBack: boolean;
  /** The search: the current match (0-based, -1 when none is current) among `count`; null while not searching. */
  find: { index: number; count: number } | null;
  /** The page's own rows (history, and the screen when the page draws it) that hold a match. */
  marks: FindMarks | null;
}

export interface ScreenRows {
  rows: CellRow[];
  /** Where the cursor is, when the program shows it. */
  cursor: { row: number; col: number } | null;
}

export const WATCH_KEY = "persona.terminal.watch";
export const WRAP_KEY = "persona.terminal.wrap";
export const FONT_KEY = "persona.terminal.fontSize";
export const CURSOR_KEY = "persona.terminal.cursorStyle";
export const BLINK_KEY = "persona.terminal.cursorBlink";
export const MOUSE_KEY = "persona.terminal.mouse";
export const FONT_SIZES = { min: 9, max: 20, default: 13 };

function savedFontSize(): number {
  const n = Number(storedValue(FONT_KEY));
  return Number.isFinite(n) && n >= FONT_SIZES.min && n <= FONT_SIZES.max ? n : FONT_SIZES.default;
}

export class FeedState {
  private view: FeedView;
  private listeners = new Set<() => void>();

  constructor(drive?: boolean) {
    this.view = {
      ready: false,
      mode: "poll",
      control: "off",
      why: "",
      note: "",
      wants: drive ?? storedValue(WATCH_KEY) !== "1",
      pinned: false,
      cols: 0,
      rows: 0,
      loaded: false,
      offline: false,
      stale: false,
      failure: null,
      pasting: null,
      uploading: null,
      dropping: false,
      selection: false,
      mods: NO_MODIFIERS,
      mouse: parseMouseMode(storedValue(MOUSE_KEY)),
      older: [],
      paused: false,
      loadingOlder: false,
      hasOlder: true,
      atLimit: false,
      wrap: storedValue(WRAP_KEY) === "1",
      fontSize: savedFontSize(),
      fontFamily: "",
      screen: null,
      palette: null,
      cursorStyle: parseCursorStyle(storedValue(CURSOR_KEY)),
      cursorBlink: parseFlag(storedValue(BLINK_KEY)),
      rendererChosen: readTerminalRenderer().value,
      renderer: "standard",
      rendererFellBack: false,
      find: null,
      marks: null,
    };
  }

  subscribe = (l: () => void) => {
    this.listeners.add(l);
    return () => {
      this.listeners.delete(l);
    };
  };

  snapshot = () => this.view;

  patch(p: Partial<FeedView>) {
    // A disabled key cap may never get pointerup. Clear its modifiers as soon as control leaves.
    if (p.control !== undefined && p.control !== "active") p = { ...p, mods: NO_MODIFIERS };
    if (!viewChanged(this.view, p)) return;
    this.view = { ...this.view, ...p };
    this.listeners.forEach((l) => l());
  }

  dispose() {
    this.listeners.clear();
  }
}
