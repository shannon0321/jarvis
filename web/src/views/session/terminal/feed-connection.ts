import { keepChoice } from "../../../lib/compatibility";
import { api, errorText, isAbort, sessionPath } from "../../../lib/api";
import { getState, isOpen, onHubEvent, send } from "../../../lib/store";
import { ANSWER_LIMIT_MS, FrameOrder, backoff, decodeBase64, isStale, parseTerminalPush } from "../../../lib/terminal";
import { toast } from "../../../ui/atoms";
import { t } from "../../../i18n";
import type { FeedHistory } from "./feed-history";
import type { FeedScreen } from "./feed-screen";
import { WATCH_KEY, type FeedState } from "./feed-view";

const TICK_MS = 250;
const POLL_MS = 1000;
const LINK_DOWN = t("session-terminal-feed.hub_unreachable");

export class FeedConnection {
  private cleanup: (() => void)[] = [];
  private disposed = false;
  private order = new FrameOrder();
  private subscribed = false;
  private everSubscribed = false;
  /** This session cannot stream (old node / herdr): stay on polling. */
  private unsupported = false;
  private takeover = false;
  private failures = 0;
  private lastOK: number | null = null;
  private nextTry = 0;
  /** When the wait for the first screen started. */
  private since: number | null = Date.now();
  /** When the subscription still waiting for its answer went out (its first frame, and the hub's word on taking the
   * terminal over when it asked to); null: answered, or nothing asked. Past ANSWER_LIMIT_MS it is given up (#6327). */
  private asked: number | null = null;
  /** The screen the last subscription builds on is there: its first frame came, or it continues the frames the page has. */
  private framed = false;
  /** The computer was offline at the last tick: once it is back, subscribe again at once. */
  private computerWasOffline = false;
  private polling: AbortController | null = null;
  private focusedOnce = false;

  constructor(
    private readonly state: FeedState,
    private readonly screen: FeedScreen,
    private readonly history: FeedHistory,
    private readonly mid: string,
    private readonly sid: string,
  ) {}

  mount() {
    const offs = [onHubEvent("terminal", this.onTerminal), onHubEvent("terminal_control", this.onControl), onHubEvent("hello", this.onHello)];
    const tick = window.setInterval(this.tick, TICK_MS);
    this.cleanup.push(...offs, () => clearInterval(tick));
  }

  dispose() {
    this.disposed = true;
    if (this.everSubscribed && this.view.mode === "stream") send({ type: "terminal_unsubscribe", ...this.ids() });
    this.polling?.abort();
    this.cleanup.forEach((f) => f());
    this.cleanup = [];
  }

  private get view() {
    return this.state.snapshot();
  }

  /** The link's health right now, for the status bar's countdown. */
  link() {
    return { lastOK: this.lastOK, failure: this.view.failure, nextTry: this.nextTry };
  }

  private ids() {
    return { machine_id: this.mid, session_id: this.sid };
  }

  private has(feature: string) {
    return getState().features.includes(feature);
  }

  /** The socket is up and the hub said hello. */
  private live() {
    return isOpen() && getState().conn === "online";
  }

  tick = () => {
    if (!this.screen.mounted || this.disposed) return;
    const now = Date.now();
    const v = this.view;
    if (v.mode === "poll" && !this.unsupported && this.has("terminal_stream") && this.live()) {
      if (v.wants && this.has("terminal_control") && v.control === "off" && !this.screen.fittingGrid) return; // the first layout tells the size
      this.polling?.abort();
      this.polling = null;
      this.state.patch({ mode: "stream" });
      this.subscribeNow(false);
    } else if (v.mode === "stream") {
      if (!this.live()) {
        this.subscribed = false; // the hub's hello subscribes again
        this.asked = null;
        this.linkLost();
        if (!v.failure) this.state.patch({ failure: LINK_DOWN });
      } else {
        if (v.failure === LINK_DOWN) this.state.patch({ failure: null }); // back: an idle pane sends nothing, that is not a failure
        const offline = this.machine()?.online === false;
        if (offline !== this.computerWasOffline) {
          this.computerWasOffline = offline;
          if (!offline) {
            // its node is back: subscribe (and take the terminal over) again now, not at the backoff's turn
            this.failures = 0;
            this.nextTry = 0;
          }
        }
        if (this.asked !== null && now - this.asked > ANSWER_LIMIT_MS) this.unanswered();
        else if (!this.subscribed && now >= this.nextTry) this.subscribeNow(true);
        else if (this.subscribed && this.view.loaded && !this.view.failure) this.lastOK = now;
      }
    } else if (now >= this.nextTry && !this.polling && !v.paused) {
      void this.poll();
    }
    this.state.patch({ stale: isStale(this.lastOK, this.view.failure, now, this.since) });
  };

  private willDrive() {
    const v = this.view;
    return v.wants && this.has("terminal_control") && v.control !== "declined" && v.control !== "busy";
  }

  private subscribeNow(continuing: boolean) {
    this.subscribed = this.everSubscribed = true;
    const msg: Record<string, unknown> = { type: "terminal_subscribe", ...this.ids() };
    const fresh = !(continuing && this.order.epoch);
    if (!fresh) {
      msg.epoch = this.order.epoch;
      msg.after_seq = this.order.seq;
    } else {
      this.order.restart(Date.now());
    }
    const grid = this.screen.fittingGrid;
    if (grid && this.willDrive()) {
      msg.control = grid;
      if (this.view.control === "off") this.state.patch({ control: "starting" });
    }
    // Answered for sure: a stream from its whole frame, and taking it over (terminal_control). One continuing from the
    // frame it has may hear nothing of an idle pane, which is no failure.
    if (this.asked === null && (fresh || this.view.control === "starting")) this.asked = Date.now();
    this.framed = !fresh;
    if (this.takeover) msg.takeover = true;
    this.takeover = false;
    send(msg);
    this.screen.syncInput();
  }

  /** The subscription's answer is in: a frame, and the hub's word on taking the terminal over when it asked to. */
  private answeredIfSo() {
    if (this.framed && this.view.control !== "starting") this.asked = null;
  }

  /** Nothing answered the subscription within ANSWER_LIMIT_MS: it goes, at the hub too, and the terminal says why; the
   * next one goes at the backoff's turn, or at once when the computer comes back. */
  private unanswered() {
    this.drop(); // still taking it over (the label says so): the next try asks again
    this.state.patch({ loaded: true }); // the reason, not a spinner
    this.failed(this.notAnswering());
    this.screen.syncInput();
  }

  /** Unsubscribes at the hub (the next subscription has it ask the node again) and starts over from a whole frame. */
  private drop() {
    send({ type: "terminal_unsubscribe", ...this.ids() });
    this.subscribed = false;
    this.asked = null;
    this.order.reset();
  }

  private machine() {
    return getState().machines.find((m) => m.id === this.mid);
  }

  /** Why the terminal hasn't come: its computer is offline, or isn't answering. */
  private notAnswering() {
    const m = this.machine();
    if (!m) return t("lib-terminal.not_answered_yet");
    return m.online ? t("lib-terminal.not_answering", { name: m.name }) : t("lib-terminal.offline", { name: m.name });
  }

  private onHello = () => {
    if (this.view.mode !== "stream" || this.disposed) return;
    this.subscribed = false;
    this.asked = null;
    this.failures = 0;
    this.nextTry = 0;
    this.linkLost();
    if (this.live()) this.subscribeNow(true);
  };

  /** The link went (or the hub started over): it no longer knows who drives. Keep the wish, so subscribing asks for
   * control again, but let no key in until the hub's terminal_control says active. */
  private linkLost() {
    if (this.view.control !== "active") return;
    this.state.patch({ control: "starting" });
    this.screen.syncInput();
  }

  // ── frames ────────────────────────────────────────────

  private onTerminal = (msg: Record<string, unknown>) => {
    if (msg.machine_id !== this.mid || msg.session_id !== this.sid || !this.screen.mounted) return;
    const p = parseTerminalPush(msg);
    if (!p) return;
    if (p.kind === "ended") return this.ended(p.error, p.unsupported);
    if (this.view.mode !== "stream") return;
    const bytes = decodeBase64(p.frame.data);
    if (!bytes) return; // the next diff will not follow: a gap
    const now = Date.now();
    switch (this.order.accept(p.frame, now)) {
      case "apply":
        this.history.accept(p.frame, bytes);
        this.healthy(now);
        this.state.patch({ offline: false, loaded: true });
        this.framed = true;
        this.answeredIfSo();
        break;
      case "gap":
        this.subscribeNow(false);
        break;
    }
  };

  private ended(error: string, unsupported: boolean) {
    this.subscribed = false;
    this.asked = null;
    this.order.reset();
    const c = this.view.control;
    const taking = c === "active" || c === "starting";
    if (unsupported) {
      this.unsupported = true;
      this.nextTry = 0;
      this.state.patch({ mode: "poll", control: taking ? "off" : c }); // a screen read can't be driven: it only watches
    } else {
      const offline = error.includes("not running");
      // Nothing runs it: nothing to take over. Otherwise it still takes the terminal over, and the label says so until the
      // next try is answered ("View only" between tries read as a mirror that had given up, #6327).
      this.state.patch({ offline, loaded: true, control: taking ? (offline ? "off" : "starting") : c });
      // An offline computer in the page's words, whatever the hub's error says (it may name the machine by id).
      this.failed(offline ? t("session-terminal-feed.not_in_herdr") : this.machine()?.online === false ? this.notAnswering() : error);
    }
    this.screen.syncInput();
  }

  private onControl = (msg: Record<string, unknown>) => {
    if (msg.machine_id !== this.mid || msg.session_id !== this.sid || !this.screen.mounted) return;
    const why = typeof msg.error === "string" ? msg.error : "";
    switch (msg.state) {
      case "active":
        this.history.leave();
        this.state.patch({ control: "active", why: "", note: "" });
        if (!this.focusedOnce) {
          this.focusedOnce = true;
          this.screen.focus();
        }
        break;
      case "busy":
        this.screen.blur(); // the question's buttons take the keys, not the terminal (Esc would reach the program)
        this.state.patch({ control: "busy" });
        break;
      case "unsupported":
        this.state.patch({ control: "declined", why: "unsupported", note: why || t("session-terminal-feed.watch_only_computer") });
        toast(this.view.note);
        break;
      case "taken":
        this.state.patch({ control: "declined", why: "taken", note: why || t("session-terminal-feed.taken") });
        break;
      default: // lost: the node let go on its own
        this.state.patch({ control: "declined", why: "lost", note: why || t("session-terminal-feed.lost") });
    }
    this.answeredIfSo();
    this.screen.syncInput();
  };

  gridChanged(g: { cols: number; rows: number }) {
    const c = this.view.control;
    if (this.subscribed && (c === "active" || c === "starting")) send({ type: "terminal_input", ...this.ids(), control: g });
    if (this.view.mode === "poll" || !this.view.loaded) {
      this.screen.resize(g.cols, g.rows);
      this.screen.invalidatePoll(); // read again at the new size
      if (this.view.mode === "poll") this.nextTry = 0;
    }
  }

  resumeOutput() {
    if (this.view.mode === "poll") {
      this.nextTry = 0;
    } else {
      this.order.reset(); // What was skipped is not on screen. Continue from a whole frame.
      if (this.live()) this.subscribeNow(false);
    }
  }

  /** "Take control" / "View only" (remembered): subscribe again the other way. */
  setWants(on: boolean) {
    if (on === this.view.wants) return;
    keepChoice(WATCH_KEY, on ? null : "1");
    const control = !on || this.view.control === "declined" ? "off" : this.view.control;
    if (on) this.history.leave();
    this.state.patch({ wants: on, control, why: "", note: "" });
    if (this.subscribed && this.live()) this.subscribeNow(false);
    this.screen.syncInput();
  }

  /** Take it from the program or device that holds it (after busy, taken, lost). */
  takeOver() {
    this.history.leave();
    this.takeover = true;
    this.state.patch({ control: "starting", why: "", note: "" });
    if (this.view.mode === "stream" && this.live()) this.subscribeNow(true);
    this.screen.syncInput();
  }

  /** Only watch what another program on the computer drives (the hub already mirrors it). */
  watchOnly() {
    this.state.patch({ control: "declined", why: "chosen", note: t("session-terminal-feed.watch_only_chosen") });
    this.screen.syncInput();
    this.screen.focus();
  }

  /** "Reconnect": a fresh subscription (a whole screen to start from), or a read now. One still unanswered goes first,
   * at the hub too, so this one has it ask the node again (the same subscription again would only be told what it has). */
  retry() {
    this.nextTry = 0;
    if (this.view.mode === "stream") {
      if (this.live()) {
        if (this.asked !== null && this.subscribed) this.drop();
        this.subscribeNow(false);
      }
    } else {
      this.polling?.abort();
      this.polling = null;
      this.screen.invalidatePoll();
      void this.poll();
    }
  }

  private healthy(now: number) {
    this.lastOK = now;
    this.since = null;
    this.failures = 0;
    this.state.patch({ failure: null, stale: false });
  }

  private failed(why: string) {
    this.failures++;
    const now = Date.now();
    this.nextTry = now + backoff(this.failures) * 1000;
    this.state.patch({ failure: why, stale: true });
  }

  private async poll() {
    const ctrl = new AbortController();
    this.polling = ctrl;
    const rows = this.screen.fittingGrid?.rows ?? this.screen.rows ?? 40;
    try {
      const r = await api<{ text?: string; status?: string }>(`${sessionPath(this.mid, this.sid)}/screen?format=ansi&lines=${rows}`, { signal: ctrl.signal });
      if (this.disposed || ctrl.signal.aborted || this.view.mode !== "poll" || !this.screen.mounted) return;
      if (this.screen.fittingGrid) this.screen.resize(this.screen.fittingGrid.cols, this.screen.fittingGrid.rows);
      this.screen.drawPoll(r.text ?? "");
      const now = Date.now();
      this.healthy(now);
      this.nextTry = now + POLL_MS;
      this.state.patch({ offline: r.status === "offline", loaded: true });
    } catch (e) {
      if (ctrl.signal.aborted || isAbort(e) || this.disposed) return;
      this.failed(errorText(e));
      this.state.patch({ loaded: true });
    } finally {
      if (this.polling === ctrl) this.polling = null;
    }
  }
}
