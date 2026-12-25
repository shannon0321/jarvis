// Coordinates the single-pane terminal and exposes its actions and snapshots to React.
import type { ModifierKey } from "../../../lib/terminal";
import type { CursorStyle } from "../../../lib/terminal-details";
import type { MouseMode } from "../../../lib/terminal-mouse";
import { FeedConnection } from "./feed-connection";
import { FeedHistory } from "./feed-history";
import { FeedInput } from "./feed-input";
import { FeedPointer } from "./feed-pointer";
import { FeedScreen } from "./feed-screen";
import { FeedState } from "./feed-view";

export { FONT_SIZES, type FeedView, type ScreenRows } from "./feed-view";

export class TerminalFeed {
  private readonly state: FeedState;
  private readonly connection: FeedConnection;
  private readonly history: FeedHistory;
  private readonly screen: FeedScreen;
  private readonly input: FeedInput;
  private readonly pointer: FeedPointer;
  private disposed = false;
  /** Set while xterm's code would not download: where `retry` builds it. */
  private unloaded: [host: HTMLElement, viewport: HTMLElement] | null = null;

  readonly subscribe: FeedState["subscribe"];
  readonly snapshot: FeedState["snapshot"];

  /** drive lets an interaction ask for control without changing the remembered preference. */
  constructor(readonly mid: string, readonly sid: string, opts: { drive?: boolean } = {}) {
    this.state = new FeedState(opts.drive);
    this.subscribe = this.state.subscribe;
    this.snapshot = this.state.snapshot;
    this.input = new FeedInput(this.state, mid, sid);
    this.pointer = new FeedPointer(this.state, mid, sid);
    this.screen = new FeedScreen(this.state, (grid) => this.connection.gridChanged(grid), () => this.history.plainLines());
    this.history = new FeedHistory(this.state, this.screen, mid, sid, () => this.connection.resumeOutput());
    this.connection = new FeedConnection(this.state, this.screen, this.history, mid, sid);
  }

  async mount(host: HTMLElement, viewport: HTMLElement) {
    this.unloaded = null;
    const opened = await this.screen.open(host, this.pointer.openWebLink, this.input.programCopied);
    if (this.disposed) return;
    if (!opened) return void (this.unloaded = [host, viewport]);
    this.input.mount(opened.term, host, viewport);
    this.pointer.mount(opened.term, host);
    this.connection.mount();
    this.screen.start(viewport, opened.family);
    this.connection.tick();
  }

  dispose() {
    if (this.disposed) return;
    this.disposed = true;
    this.connection.dispose();
    this.history.dispose();
    this.input.dispose();
    this.pointer.dispose();
    this.screen.dispose();
    this.state.dispose();
  }

  get cwd() { return this.input.cwd; }
  set cwd(value: string) { this.input.cwd = value; }
  get driving() { return this.input.driving; }

  link() { return this.connection.link(); }
  setWants(on: boolean) { this.connection.setWants(on); }
  takeOver() { this.connection.takeOver(); }
  watchOnly() { this.connection.watchOnly(); }
  retry() {
    if (!this.unloaded) return this.connection.retry();
    this.state.patch({ loaded: false, failure: null, stale: false });
    void this.mount(...this.unloaded);
  }

  loadOlder() { return this.history.loadOlder(); }
  resume() { this.history.resume(); }
  find(query: string, caseSensitive: boolean, dir: 0 | 1 | -1) { this.screen.search.find(query, caseSensitive, dir); }
  clearFind() { this.screen.search.clearFind(); }

  setWrap(on: boolean) { this.screen.setWrap(on); }
  setFontSize(size: number) { this.screen.setFontSize(size); }
  setCursorStyle(style: CursorStyle) { this.screen.setCursorStyle(style); }
  setCursorBlink(on: boolean) { this.screen.setCursorBlink(on); }

  pressKey(name: string) { this.input.pressKey(name); }
  pressBare(name: string) { this.input.pressBare(name); }
  tapModifier(key: ModifierKey, quick: boolean) { this.input.tapModifier(key, quick); }
  holdModifier(key: ModifierKey) { this.input.holdModifier(key); }
  releaseModifier(key: ModifierKey) { this.input.releaseModifier(key); }
  typeText(text: string, run: boolean) { this.input.typeText(text, run); }
  pasteClipboard() { return this.input.pasteClipboard(); }
  confirmPaste(ok: boolean) { this.input.confirmPaste(ok); }
  focus() { this.screen.focus(); }
  copySelection() { this.input.copySelection(); }
  hasSelection() { return this.input.hasSelection(); }
  selectedText() { return this.input.selectedText(); }
  selectAll() { this.input.selectAll(); }
  clearSelection() { this.input.clearSelection(); }
  copyText(text: string) { this.input.copyText(text); }
  wantsMenu(event: MouseEvent, pointerType?: string) { return this.pointer.wantsMenu(event, pointerType); }
  setMouse(mode: MouseMode) { this.pointer.setMouse(mode); }
}
