import { keepChoice } from "../../../lib/compatibility";
import type { Terminal as XTerm } from "@xterm/xterm";
import type { FitAddon as XFit } from "@xterm/addon-fit";
import { subscribeAppearance } from "../../../lib/terminal-appearance";
import { parseAnsiRows, plainRow } from "../../../lib/terminal-cells";
import { DEFAULT_CURSOR, type CursorStyle } from "../../../lib/terminal-details";
import { writeTerminalRenderer } from "../../../lib/labs";
import { usableGrid, type TerminalFrame } from "../../../lib/terminal";
import { toast } from "../../../ui/atoms";
import { t } from "../../../i18n";
import { cjkFontStack, terminalFontReady } from "./cjk";
import { terminalColors } from "./colors";
import { FeedSearch } from "./feed-search";
import { BLINK_KEY, CURSOR_KEY, FONT_KEY, FONT_SIZES, WRAP_KEY, type FeedState, type ScreenRows } from "./feed-view";
import { readTerminalLines, readTerminalScreen, terminalScreenElement } from "./xterm-buffer";
import { FIND_LIMIT } from "../../../lib/terminal-search";
import { uiPrefChanged } from "../../../lib/ui-prefs";

const RESIZE_MS = 250;

/** Disposes a renderer addon that may already be gone (a lost context disposes parts of it itself). */
function disposeQuietly(addon: { dispose(): void }) {
  try {
    addon.dispose();
  } catch {
    // already disposed
  }
}

export class FeedScreen {
  private term: XTerm | null = null;
  private fit: XFit | null = null;
  private cleanup: (() => void)[] = [];
  private disposed = false;
  private gridTimer = 0;
  private grid: { cols: number; rows: number } | null = null;
  private fontFrame = 0;
  private screenFrame = 0;
  private pollText = "";
  private lastPoll: string | null = null;
  private webglAddon: { dispose(): void } | null = null;
  readonly search: FeedSearch;

  constructor(
    private readonly state: FeedState,
    private readonly onGrid: (grid: { cols: number; rows: number }) => void,
    historyLines: () => string[],
  ) {
    this.search = new FeedSearch(state, {
      history: historyLines,
      screen: () => this.plainLines(),
      drawn: () => this.drawn(),
    });
  }

  get mounted() {
    return this.term !== null;
  }

  get rows() {
    return this.term?.rows;
  }

  focus() {
    this.term?.focus();
  }

  blur() {
    this.term?.blur();
  }

  get fittingGrid() {
    return this.grid;
  }

  private get view() {
    return this.state.snapshot();
  }

  async open(host: HTMLElement, openLink: (uri: string) => void, copyFromProgram: (text: string) => void) {
    let mod: typeof import("./xterm");
    try {
      mod = await import("./xterm");
    } catch {
      if (!this.disposed) this.state.patch({ loaded: true, failure: t("session-terminal-feed.load_failed"), stale: true });
      return;
    }
    if (this.disposed) return;
    const { Terminal, FitAddon, ClipboardAddon, WebLinksAddon, SearchAddon, matchTerminalWidths } = mod;
    const family = getComputedStyle(host).fontFamily;
    await terminalFontReady(this.view.fontSize, family); // xterm measures a cell when it opens: not before the font is there
    if (this.disposed) return;
    this.state.patch({ palette: terminalColors() });
    const term = new Terminal({
      fontFamily: family,
      fontSize: this.view.fontSize,
      lineHeight: 1.15,
      scrollback: 0, // herdr redraws the grid in place: nothing ever scrolls into xterm's history
      cursorBlink: this.view.cursorBlink,
      cursorStyle: this.view.cursorStyle,
      cursorInactiveStyle: "outline",
      disableStdin: true,
      allowProposedApi: true, // the search addon marks its matches with decorations
      macOptionIsMeta: true,
      theme: this.view.palette ?? undefined,
      linkHandler: {
        activate: (_e, uri) => {
          openLink(uri); // OSC 8 links from the program
        },
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon((_e, uri) => openLink(uri))); // plain URLs in the output
    const search = new SearchAddon({ highlightLimit: FIND_LIMIT });
    term.loadAddon(search);
    // OSC 52 from the program (herdr's streams do not carry it): a write goes to the clipboard, a read
    // is refused — a program must not read what the user copied, so it is told the clipboard is empty.
    term.loadAddon(new ClipboardAddon(undefined, { readText: () => "", writeText: (_selection, text) => copyFromProgram(text) }));
    matchTerminalWidths(term);
    term.open(host);
    this.term = term;
    this.fit = fit;

    this.search.mount(term, search);
    const resized = term.onResize(() => this.sizeElement());
    const parsed = term.onWriteParsed(() => this.screenChanged());
    const selected = term.onSelectionChange(() => this.state.patch({ selection: term.hasSelection() }));
    const colors = new MutationObserver(this.recolor);
    colors.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    const appearance = subscribeAppearance(this.recolor);
    this.cleanup.push(
      () => resized.dispose(),
      () => parsed.dispose(),
      () => selected.dispose(),
      () => colors.disconnect(),
      appearance,
    );
    return { term, family };
  }

  start(viewport: HTMLElement, family: string) {
    const sizes = new ResizeObserver(() => this.measure());
    sizes.observe(viewport);
    this.cleanup.push(() => sizes.disconnect());
    this.measure(true);
    this.state.patch({ ready: true, fontFamily: family });
    if (this.view.rendererChosen === "webgl") void this.enableWebgl();
    void cjkFontStack(family).then((stack) => {
      if (!stack || this.disposed || !this.term) return;
      this.term.options.fontFamily = stack; // the cell is the same width: nothing resizes
      this.state.patch({ fontFamily: stack });
    });
  }

  dispose() {
    this.disposed = true;
    clearTimeout(this.gridTimer);
    cancelAnimationFrame(this.fontFrame);
    cancelAnimationFrame(this.screenFrame);
    this.search.dispose();
    this.cleanup.forEach((f) => f());
    this.cleanup = [];
    this.term?.dispose();
    this.term = null;
    this.fit = null;
    this.webglAddon = null;
  }

  private recolor = () => {
    const palette = terminalColors();
    this.state.patch({ palette });
    if (this.term) this.term.options.theme = palette;
  };

  /** The panel changed size (dragged, the window): the first grid at once, later ones once they settle. */
  private measure(now = false) {
    clearTimeout(this.gridTimer);
    const run = () => {
      const grid = this.fit?.proposeDimensions();
      if (!grid || !Number.isFinite(grid.cols) || !Number.isFinite(grid.rows) || !usableGrid(grid) || (grid.cols === this.grid?.cols && grid.rows === this.grid.rows)) return;
      this.grid = grid;
      this.onGrid(grid);
    };
    if (now || !this.grid) run();
    else this.gridTimer = window.setTimeout(run, RESIZE_MS);
  }

  resize(cols: number, rows: number) {
    const t = this.term;
    if (!t || cols < 1 || rows < 1) return;
    if (t.cols !== cols || t.rows !== rows) t.resize(cols, rows); // onResize sizes the element
    this.state.patch({ cols, rows });
  }

  /** Watching, xterm keeps the pane's size and the panel scrolls over it; otherwise it fills the panel. */
  private sizeElement() {
    const v = this.view;
    const pinned = v.mode === "stream" && v.control !== "active" && v.control !== "starting";
    const el = this.term?.element;
    const screen = terminalScreenElement(this.term);
    if (el) {
      el.style.width = pinned && screen ? screen.style.width : "";
      el.style.height = pinned && screen ? screen.style.height : "";
    }
    this.state.patch({ pinned });
  }

  // ── input ─────────────────────────────────────────────

  syncInput() {
    const t = this.term;
    if (!t) return;
    t.options.disableStdin = this.view.control !== "active";
    this.sizeElement();
    this.screenChanged();
  }

  draw(frame: TerminalFrame, bytes: Uint8Array) {
    const term = this.term;
    if (!term) return;
    if (frame.full) term.reset();
    if (frame.cols && frame.rows) this.resize(frame.cols, frame.rows);
    term.write(bytes);
  }

  invalidatePoll() {
    this.lastPoll = null;
  }

  drawPoll(text: string) {
    if (!this.term || text === this.lastPoll) return;
    this.lastPoll = text;
    this.pollText = text;
    this.term.reset();
    // A screen read has no cursor. Older nodes send plain text with LF endings.
    this.term.write("\x1b[?25l" + text.replace(/\r?\n/g, "\r\n").replace(/(\r\n)+$/, ""));
    this.screenChanged();
  }

  plainLines(): string[] {
    if (this.view.mode === "poll") return parseAnsiRows(this.pollText).map(plainRow);
    return this.term ? readTerminalLines(this.term) : [];
  }

  setCursorStyle(style: CursorStyle) {
    keepChoice(CURSOR_KEY, style === DEFAULT_CURSOR ? null : style);
    uiPrefChanged();
    this.state.patch({ cursorStyle: style });
    if (this.term) this.term.options.cursorStyle = style;
  }

  setCursorBlink(on: boolean) {
    keepChoice(BLINK_KEY, on ? "1" : null);
    uiPrefChanged();
    this.state.patch({ cursorBlink: on });
    if (this.term) this.term.options.cursorBlink = on;
  }

  // ── the renderer (Settings › Labs › Terminal renderer, lib/labs.ts) ─────────

  /** WebGL instead of the DOM renderer, for a view opened with it chosen. The addon loads on first use (its own chunk).
   *  A browser without WebGL, or a lost GPU context, goes back to the default renderer: see webglFailed. */
  private async enableWebgl() {
    if (this.webglAddon || !this.term) return;
    let gl: { dispose(): void } | null = null;
    try {
      const { WebglAddon } = await import("@xterm/addon-webgl");
      if (this.disposed || !this.term || this.webglAddon || this.view.rendererFellBack) return;
      const addon = new WebglAddon();
      gl = addon;
      addon.onContextLoss(() => this.webglFailed("webgl_lost"));
      this.term.loadAddon(addon);
      this.webglAddon = addon;
      this.state.patch({ renderer: "webgl" });
    } catch {
      if (gl && !this.webglAddon) disposeQuietly(gl);
      if (!this.disposed) this.webglFailed("webgl_unavailable");
    }
  }

  /** WebGL failed in this view: let go of the GL context so xterm draws with the DOM again (the screen's contents are
   *  xterm's buffer, untouched by the renderer, so nothing typed or shown is lost), and go back to the standard renderer
   *  in Labs too, so the next terminal doesn't fail the same way. Terminals already open keep theirs. */
  private webglFailed(why: "webgl_lost" | "webgl_unavailable") {
    if (this.view.rendererFellBack) return;
    this.dropWebgl();
    this.state.patch({ renderer: "standard", rendererFellBack: true });
    const kept = writeTerminalRenderer("standard").ok;
    if (why === "webgl_lost") toast(kept ? t("session-terminal-feed.webgl_lost") : t("session-terminal-feed.webgl_lost_unsaved"));
    else toast(kept ? t("session-terminal-feed.webgl_unavailable") : t("session-terminal-feed.webgl_unavailable_unsaved"));
  }

  /** Lets go of the GL context (lost, or the view closing): xterm draws with the DOM again and repaints what it holds. */
  private dropWebgl() {
    const gl = this.webglAddon;
    this.webglAddon = null;
    if (!gl) return;
    disposeQuietly(gl);
    const term = this.term;
    if (term && !this.disposed) {
      try {
        term.refresh(0, term.rows - 1);
      } catch {
        // xterm is closing
      }
    }
  }

  setWrap(on: boolean) {
    keepChoice(WRAP_KEY, on ? "1" : null);
    uiPrefChanged();
    this.state.patch({ wrap: on });
    this.screenChanged();
  }

  setFontSize(size: number) {
    const n = Math.max(FONT_SIZES.min, Math.min(FONT_SIZES.max, Math.round(size)));
    if (n === this.view.fontSize) return;
    keepChoice(FONT_KEY, n === FONT_SIZES.default ? null : String(n));
    uiPrefChanged();
    this.state.patch({ fontSize: n });
    if (this.term) {
      this.term.options.fontSize = n;
      this.measure(true); // a new grid: driving, the pane takes it
      this.sizeElement();
      cancelAnimationFrame(this.fontFrame);
      this.fontFrame = requestAnimationFrame(() => this.sizeElement()); // xterm sizes its screen for the new cells as it renders
    }
  }

  // ── the screen the page draws ("Wrap" while watching) ────

  /** The page draws the screen (rather than xterm): "Wrap" is on and the user only watches. */
  private drawn() {
    const c = this.view.control;
    return this.view.wrap && c !== "active" && c !== "starting";
  }

  /** Something was written (or what draws the screen changed): read the rows again, once per frame. */
  screenChanged() {
    this.search.screenChanged();
    if (!this.drawn()) {
      if (this.view.screen) this.state.patch({ screen: null });
      return;
    }
    if (this.screenFrame) return;
    this.screenFrame = requestAnimationFrame(() => {
      this.screenFrame = 0;
      if (this.disposed || !this.drawn()) return;
      this.state.patch({ screen: this.readScreen() });
    });
  }

  private readScreen(): ScreenRows {
    if (this.view.mode === "poll") {
      const rows = parseAnsiRows(this.pollText);
      while (rows.length && !plainRow(rows[rows.length - 1])) rows.pop();
      return { rows, cursor: null };
    }
    return this.term ? readTerminalScreen(this.term) : { rows: [], cursor: null };
  }
}
