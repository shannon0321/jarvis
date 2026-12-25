import type { Terminal } from "@xterm/xterm";
import type { SearchAddon } from "@xterm/addon-search";
import { findIndex, findInLines, marksFor, stepFind, type FindPos, type RowMatch } from "../../../lib/terminal-search";
import { findDecorations } from "./colors";
import type { FeedState } from "./feed-view";

interface SearchRows {
  history(): string[];
  screen(): string[];
  drawn(): boolean;
}

export class FeedSearch {
  private term: Terminal | null = null;
  private search: SearchAddon | null = null;
  private unsubscribe?: () => void;
  /** The search: what is looked for, the matches the page's rows hold, what xterm's screen holds, and which is current. */
  private found: { query: string; cs: boolean; pos: FindPos | null; rows: RowMatch[]; base: number; drawn: boolean; busy: boolean; screen: { index: number; count: number } } = {
    query: "",
    cs: false,
    pos: null,
    rows: [],
    base: 0,
    drawn: false,
    busy: false,
    screen: { index: -1, count: 0 },
  };
  private recountFrame = 0;

  constructor(private readonly state: FeedState, private readonly rows: SearchRows) {}

  mount(term: Terminal, search: SearchAddon) {
    this.term = term;
    this.search = search;
    const results = search.onDidChangeResults((r) => this.screenResults(r.resultIndex, r.resultCount));
    this.unsubscribe = () => results.dispose();
  }

  dispose() {
    cancelAnimationFrame(this.recountFrame);
    this.unsubscribe?.();
    this.search = null;
    this.term = null;
  }

  screenChanged() {
    if (this.found.query) this.recountSoon();
  }

  private findLines(): string[] {
    return this.rows.drawn() ? [...this.rows.history(), ...this.rows.screen()] : this.rows.history();
  }

  /** xterm's grid is searched by its addon, except while the page draws the screen (xterm is hidden then). */
  private screenCount(): number {
    return this.search && !this.rows.drawn() ? this.found.screen.count : 0;
  }

  private searchOptions() {
    return { caseSensitive: this.found.cs, decorations: findDecorations() };
  }

  /**
   * Looks for `query`. dir 0 starts afresh and lands on the match nearest the bottom (the newest output); 1 / -1 step to
   * the next / previous one, wrapping around, through the page's rows first and then xterm's screen.
   */
  find(query: string, caseSensitive: boolean, dir: 0 | 1 | -1) {
    const f = this.found, t = this.term, search = this.search;
    if (!query || !t || !search) return this.clearFind();
    const fresh = dir === 0 || query !== f.query || caseSensitive !== f.cs || !f.pos;
    f.query = query;
    f.cs = caseSensitive;
    f.busy = true;
    try {
      if (fresh) {
        f.drawn = this.rows.drawn();
        f.rows = findInLines(this.findLines(), query, caseSensitive);
        f.base = this.rows.history().length;
        f.screen = { index: -1, count: 0 };
        t.clearSelection();
        search.clearDecorations(); // also forgets the last term: the addon does not notice a changed "Match case" on its own
        if (!f.drawn) search.findPrevious(query, this.searchOptions()); // selects the last match on screen and reports how many there are
        f.pos = stepFind(null, -1, f.rows.length, this.screenCount());
        if (f.pos?.seg === "rows") {
          t.clearSelection();
          search.clearActiveDecoration();
        }
      } else if (f.pos) {
        const next = stepFind(f.pos, dir === -1 ? -1 : 1, f.rows.length, this.screenCount());
        if (next?.seg === "screen") {
          if (f.pos.seg !== "screen") t.clearSelection(); // coming from the rows: start from the top (or the bottom) of the screen
          if (dir === -1) search.findPrevious(query, this.searchOptions());
          else search.findNext(query, this.searchOptions());
          if (f.screen.index >= 0) next.i = f.screen.index;
        } else if (next) {
          t.clearSelection();
          search.clearActiveDecoration();
        }
        f.pos = next;
      }
    } finally {
      f.busy = false;
    }
    this.publishFind();
  }

  /** Closes the search: highlights go (the selected match stays selected, to copy). */
  clearFind() {
    const f = this.found;
    f.query = "";
    f.pos = null;
    f.rows = [];
    f.screen = { index: -1, count: 0 };
    this.search?.clearDecorations();
    this.state.patch({ find: null, marks: null });
  }

  /** The addon counted the matches on xterm's screen (also when output changed them). */
  private screenResults(index: number, count: number) {
    const f = this.found;
    f.screen = { index, count };
    if (!f.query) return;
    if (!f.busy) {
      if (f.pos?.seg === "screen") f.pos.i = Math.max(0, index);
      else if (f.pos) {
        this.term?.clearSelection(); // the current match is among the page's rows: the addon's refresh must not select another
        this.search?.clearActiveDecoration();
      }
    }
    this.publishFind();
  }

  private publishFind() {
    const f = this.found;
    if (!f.query) return void this.state.patch({ find: null, marks: null });
    const total = f.rows.length + this.screenCount();
    this.state.patch({
      find: { index: f.pos && total ? findIndex(f.pos, f.rows.length) : -1, count: total },
      marks: marksFor(f.rows, f.pos?.seg === "rows" ? f.pos.i : null),
    });
  }

  private recountSoon() {
    if (this.recountFrame) return;
    this.recountFrame = requestAnimationFrame(() => {
      this.recountFrame = 0;
      this.recount();
    });
  }

  /** The page's rows changed (a page of history above, the drawn screen, "Wrap" switched): the same match, new numbers. */
  recount() {
    const f = this.found;
    if (!f.query) return;
    if (this.rows.drawn() !== f.drawn) return void this.find(f.query, f.cs, 0);
    const old = f.pos?.seg === "rows" ? f.rows[f.pos.i] : undefined;
    const shift = this.rows.history().length - f.base;
    const rows = findInLines(this.findLines(), f.query, f.cs);
    const same = rows.length === f.rows.length && shift === 0 && rows.every((m, i) => m.row === f.rows[i].row && m.start === f.rows[i].start);
    if (same) return;
    f.rows = rows;
    f.base = this.rows.history().length;
    if (old) {
      const i = rows.findIndex((m) => m.row === old.row + shift && m.start === old.start);
      f.pos = i >= 0 ? { seg: "rows", i } : null; // the match is gone ("Back to latest"): the next step starts afresh
    }
    this.publishFind();
  }
}
