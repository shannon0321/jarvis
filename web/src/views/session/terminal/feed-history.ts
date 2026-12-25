import { api, errorText, isAbort, sessionPath } from "../../../lib/api";
import { HISTORY_PAGE, historyAnchor, type TerminalFrame } from "../../../lib/terminal";
import { parseAnsiRows, plainRow } from "../../../lib/terminal-cells";
import { toast } from "../../../ui/atoms";
import { t } from "../../../i18n";
import type { FeedScreen } from "./feed-screen";
import type { FeedState } from "./feed-view";

/** Frames held while history is read; past this the screen starts over from a whole frame instead. */
const HELD_MAX = 4 << 20;

export class FeedHistory {
  private pending: AbortController | null = null;
  /** The plain lines of `older` (what the next page is located by). */
  private olderPlain: string[] = [];
  /** Frames that arrived while history is read, applied on "Back to latest". */
  private held: { frame: TerminalFrame; bytes: Uint8Array }[] = [];
  private heldBytes = 0;
  /** Too much arrived meanwhile: start over from a whole frame. */
  private heldOverflow = false;

  constructor(
    private readonly state: FeedState,
    private readonly screen: FeedScreen,
    private readonly mid: string,
    private readonly sid: string,
    private readonly resumeOutput: () => void,
  ) {}

  plainLines(): string[] {
    return this.olderPlain;
  }

  accept(frame: TerminalFrame, bytes: Uint8Array) {
    if (this.state.snapshot().paused) this.hold(frame, bytes);
    else this.screen.draw(frame, bytes);
  }

  /** Reading history: the frame waits for "Back to latest" (a whole one makes the ones before it moot). */
  private hold(frame: TerminalFrame, bytes: Uint8Array) {
    if (frame.full) this.clearFrames();
    if (this.heldOverflow) return;
    this.held.push({ frame, bytes });
    this.heldBytes += bytes.length;
    if (this.heldBytes > HELD_MAX) {
      this.held = [];
      this.heldBytes = 0;
      this.heldOverflow = true;
    }
  }

  async loadOlder() {
    const v = this.state.snapshot();
    if (this.pending || !v.hasOlder || !v.loaded || !this.screen.mounted || v.control === "active" || v.control === "starting") return;
    const ctrl = new AbortController();
    this.pending = ctrl;
    this.state.patch({ loadingOlder: true, paused: true });
    const { anchor, loaded } = historyAnchor([...this.olderPlain, ...this.screen.plainLines()]);
    try {
      const r = await api<{ text?: string; has_more?: boolean; at_limit?: boolean }>(`${sessionPath(this.mid, this.sid)}/screen/before`, {
        method: "POST",
        json: { anchor, lines: HISTORY_PAGE, loaded, format: "ansi" },
        signal: ctrl.signal,
      });
      if (ctrl.signal.aborted) return;
      const rows = r.text ? parseAnsiRows(r.text) : [];
      const older = this.state.snapshot().older;
      if (rows.length) this.olderPlain = [...rows.map(plainRow), ...this.olderPlain];
      this.state.patch({ older: rows.length ? [...rows, ...older] : older, hasOlder: Boolean(r.has_more), atLimit: Boolean(r.at_limit) });
    } catch (e) {
      if (!ctrl.signal.aborted && !isAbort(e)) toast(t("session-terminal-feed.older_failed", { error: errorText(e) }), "error");
    } finally {
      if (this.pending === ctrl) {
        this.pending = null;
        this.state.patch({ loadingOlder: false });
        if (!this.state.snapshot().older.length && !v.paused) this.resume();
        else this.screen.search.recount();
      }
    }
  }

  /** Resumes the pane after history, with a fresh frame if the replay buffer overflowed. */
  resume() {
    this.cancelPage();
    this.olderPlain = [];
    this.screen.search.recount();
    const { paused, mode } = this.state.snapshot();
    this.state.patch({ older: [], hasOlder: true, atLimit: false, paused: false, loadingOlder: false });
    if (!paused) return;
    const held = this.held;
    const overflow = this.heldOverflow;
    this.clearFrames();
    if (mode === "stream" && !overflow) {
      for (const { frame, bytes } of held) this.screen.draw(frame, bytes);
    } else {
      this.resumeOutput();
    }
    this.screen.screenChanged();
  }

  leave() {
    const { paused, older } = this.state.snapshot();
    if (paused || older.length) this.resume();
  }

  dispose() {
    this.cancelPage();
    this.clearFrames();
  }

  private cancelPage() {
    this.pending?.abort();
    this.pending = null;
  }

  private clearFrames() {
    this.held = [];
    this.heldBytes = 0;
    this.heldOverflow = false;
  }
}
