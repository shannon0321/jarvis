import { keepChoice } from "../../../lib/compatibility";
import type { Terminal as XTerm } from "@xterm/xterm";
import { openLink } from "../../../lib/links";
import { getSession, getState, send } from "../../../lib/store";
import { WheelLines, cellAt } from "../../../lib/terminal";
import {
  CellThrottle,
  clampedPoint,
  contextAction,
  mouseButton,
  mouseModifiers,
  mouseRoute,
  type MouseAction,
  type MouseButton,
  type MouseMode,
} from "../../../lib/terminal-mouse";
import { webLink } from "../../../lib/terminal-details";
import { MOUSE_KEY, type FeedState } from "./feed-view";
import { terminalScreenElement } from "./xterm-buffer";

const WHEEL_MS = 50;

export class FeedPointer {
  private term: XTerm | null = null;
  private unbind?: () => void;
  private wheel = new WheelLines();
  private wheelPending = 0;
  private wheelAt: [number, number] | null = null;
  private wheelTimer = 0;
  private down: { x: number; y: number } | null = null;
  /** The pointer that last went down ("mouse", "pen", "touch"), and the button herdr holds pressed for a drag (the mouse section). */
  private pointerKind = "mouse";
  private mouseHeld: { button: MouseButton; cell: [number, number]; throttle: CellThrottle } | null = null;
  /** The Shift press is being handed to xterm without Shift (selectHere). */
  private replaying = false;
  /** The press went to herdr: the click event that follows it is not also a click in the terminal. */
  private mouseSent = false;
  /** A link was opened by this click (the click is not also a click in the terminal). */
  private linkHit = false;

  constructor(private readonly state: FeedState, private readonly mid: string, private readonly sid: string) {}

  mount(term: XTerm, host: HTMLElement) {
    this.term = term;
    term.attachCustomWheelEventHandler(this.wheelEvent);
    host.addEventListener("pointerdown", this.pointerDown, true);
    host.addEventListener("mousedown", this.mouseDownEvent, true);
    host.addEventListener("contextmenu", this.mouseContextMenu, true);
    host.addEventListener("click", this.click, true);
    this.unbind = () => {
      host.removeEventListener("pointerdown", this.pointerDown, true);
      host.removeEventListener("mousedown", this.mouseDownEvent, true);
      host.removeEventListener("contextmenu", this.mouseContextMenu, true);
      host.removeEventListener("click", this.click, true);
    };
  }

  dispose() {
    clearTimeout(this.wheelTimer);
    this.mouseEnd();
    this.unbind?.();
    this.unbind = undefined;
    this.term = null;
  }

  private ids() {
    return { machine_id: this.mid, session_id: this.sid };
  }

  private has(feature: string) {
    return getState().features.includes(feature);
  }

  private box() {
    const t = this.term;
    const s = terminalScreenElement(t);
    if (!t || !s) return null;
    const r = s.getBoundingClientRect();
    return { left: r.left, top: r.top, width: r.width, height: r.height, cols: t.cols, rows: t.rows };
  }

  /**
   * Driving, the wheel is the terminal's (`terminal_scroll`): herdr gives it to a program that takes the mouse
   * (Claude Code, Codex scroll their conversation) or scrolls its own history — in lines, over the cell under the
   * pointer, one message per burst. Watching, the panel scrolls (xterm has no history; it would send arrow keys).
   */
  private wheelEvent = (e: WheelEvent) => {
    if (this.state.snapshot().control !== "active" || !this.has("terminal_scroll")) return false;
    e.preventDefault();
    const b = this.box();
    if (!b) return false;
    const n = this.wheel.add(e.deltaY, e.deltaMode, b.height / b.rows, b.rows);
    this.wheelAt ??= cellAt(e.clientX - b.left, e.clientY - b.top, b.width, b.height, b.cols, b.rows);
    if (n) {
      this.wheelPending += n;
      if (!this.wheelTimer) this.wheelTimer = window.setTimeout(this.flushWheel, WHEEL_MS);
    }
    return false;
  };

  private flushWheel = () => {
    this.wheelTimer = 0;
    const n = this.wheelPending, at = this.wheelAt;
    this.wheelPending = 0;
    this.wheelAt = null;
    if (n && this.state.snapshot().control === "active") send({ type: "terminal_input", ...this.ids(), scroll: n, ...(at ? { at } : {}) });
  };

  private pointerDown = (e: PointerEvent) => {
    this.pointerKind = e.pointerType;
    this.down = e.button === 0 ? { x: e.clientX, y: e.clientY } : null;
    this.linkHit = false;
  };

  /** A link in the output was clicked (xterm's mouseup, before the click event): web pages only, in the app's link sheet. */
  openWebLink = (uri: string) => {
    const url = webLink(uri);
    if (!url) return;
    this.linkHit = true;
    openLink(url, undefined, getSession(this.mid, this.sid)?.manager);
  };

  /** Driving, a plain click is a click in the terminal at that cell (`terminal_click`); a drag selects instead. */
  private click = (e: MouseEvent) => {
    const d = this.down;
    this.down = null;
    if (this.linkHit) return void (this.linkHit = false); // that click opened a link: the program does not get it too
    if (this.mouseSent) return void (this.mouseSent = false); // its press and release already went to herdr (the mouse section)
    if (!d || e.detail !== 1 || Math.hypot(e.clientX - d.x, e.clientY - d.y) > 4) return;
    if (this.state.snapshot().control !== "active" || !this.has("terminal_click") || this.term?.hasSelection()) return;
    const b = this.box();
    if (!b) return;
    const x = e.clientX - b.left, y = e.clientY - b.top;
    if (x < 0 || y < 0 || x > b.width || y > b.height) return;
    send({ type: "terminal_input", ...this.ids(), click: cellAt(x, y, b.width, b.height, b.cols, b.rows) });
  };

  // ── the mouse (#2441, lib/terminal-mouse.ts) ──
  //
  // Driving, press / drag / release with the button and modifiers go to herdr as `terminal_input.mouse`, a cell at a
  // time; herdr hands them to a program that takes the mouse and drops them for one that does not. What the page keeps
  // (selection, the right-click menu) is decided by mouseRoute: Shift flips it. A touch keeps the older tap = `click`.

  /** Mouse events can go to herdr: driving, on a hub that takes them. */
  private mouseOn() {
    return this.state.snapshot().control === "active" && this.has("terminal_mouse");
  }

  /** The cell under the pointer; outside the screen: null, or with `clamp` the nearest edge cell (a drag that left). */
  private mouseCell(e: MouseEvent, clamp: boolean): [number, number] | null {
    const b = this.box();
    if (!b) return null;
    const x = e.clientX - b.left, y = e.clientY - b.top;
    if (!clamp && (x < 0 || y < 0 || x > b.width || y > b.height)) return null;
    const [cx, cy] = clampedPoint(x, y, b.width, b.height);
    return cellAt(cx, cy, b.width, b.height, b.cols, b.rows);
  }

  private sendMouse(action: MouseAction, button: MouseButton, at: [number, number], mods: number) {
    send({ type: "terminal_input", ...this.ids(), mouse: { action, button, at, mods } });
  }

  /** Capturing, so a press that is the program's never reaches xterm (which would start a selection). */
  private mouseDownEvent = (e: MouseEvent) => {
    if (this.mouseHeld) { // another button while one is held: swallowed
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    if (this.replaying) return; // the press below, handed to xterm
    this.mouseSent = false;
    const button = mouseButton(e.button);
    if (!button || !this.mouseOn()) return;
    if (mouseRoute(this.state.snapshot().mouse, e, this.pointerKind) !== "program") return this.selectHere(e);
    const cell = this.mouseCell(e, false);
    if (!cell) return;
    e.preventDefault(); // no page selection, no middle-click autoscroll
    e.stopPropagation();
    this.term?.clearSelection(); // what was selected with Shift goes: the program has the pointer now
    this.term?.focus();
    this.mouseSent = true;
    this.mouseHeld = { button, cell, throttle: new CellThrottle() };
    this.mouseHeld.throttle.reset(cell);
    this.sendMouse("down", button, cell, mouseModifiers(e));
    window.addEventListener("mousemove", this.mouseMove, true);
    window.addEventListener("mouseup", this.mouseUp, true);
    window.addEventListener("blur", this.mouseLost);
  };

  /**
   * Shift+press for the page. xterm reads Shift as "extend the selection" and, with none to extend, starts nothing, so a
   * Shift+drag would select nothing: its press goes on without Shift (the drag that follows is read from coordinates).
   */
  private selectHere(e: MouseEvent) {
    const target = e.target;
    if (!e.shiftKey || e.button !== 0 || !(target instanceof Element)) return;
    e.stopPropagation();
    e.preventDefault();
    this.replaying = true;
    try {
      target.dispatchEvent(
        new MouseEvent("mousedown", {
          bubbles: true,
          cancelable: true,
          composed: true,
          view: e.view,
          detail: e.detail,
          button: e.button,
          buttons: e.buttons,
          clientX: e.clientX,
          clientY: e.clientY,
          screenX: e.screenX,
          screenY: e.screenY,
          ctrlKey: e.ctrlKey,
          altKey: e.altKey,
          metaKey: e.metaKey,
          shiftKey: false,
        }),
      );
    } finally {
      this.replaying = false;
    }
    this.term?.focus();
  }

  /** Motion with the button held, one event per cell; it follows the pointer out of the panel (clamped to the screen). */
  private mouseMove = (e: MouseEvent) => {
    const h = this.mouseHeld;
    if (!h) return;
    if (!this.mouseOn()) return this.mouseEnd();
    if (e.buttons === 0) return this.mouseUp(e); // the release happened where no event reached us
    const cell = this.mouseCell(e, true);
    if (!cell || !h.throttle.step(cell)) return;
    h.cell = cell;
    this.sendMouse("drag", h.button, cell, mouseModifiers(e));
  };

  private mouseUp = (e: MouseEvent) => {
    const h = this.mouseHeld;
    if (!h || (e.type === "mouseup" && mouseButton(e.button) !== h.button)) return;
    const cell = this.mouseCell(e, true) ?? h.cell;
    const on = this.mouseOn();
    this.mouseEnd();
    if (on) this.sendMouse("up", h.button, cell, mouseModifiers(e));
  };

  /** The window lost focus with a button down: let go where it was, so the program is not left with a held button. */
  private mouseLost = () => {
    const h = this.mouseHeld;
    const on = this.mouseOn();
    this.mouseEnd();
    if (h && on) this.sendMouse("up", h.button, h.cell, 0);
  };

  private mouseEnd() {
    this.mouseHeld = null;
    window.removeEventListener("mousemove", this.mouseMove, true);
    window.removeEventListener("mouseup", this.mouseUp, true);
    window.removeEventListener("blur", this.mouseLost);
  }

  /** A right click that is the program's must not also open the browser's menu (Persona's comes from the panel, below). */
  private mouseContextMenu = (e: MouseEvent) => {
    if (this.mouseOn() && contextAction(e, true, this.state.snapshot().mouse, this.pointerKind) === "program") e.preventDefault();
  };

  /** Whether this right click opens Persona's menu (TerminalPanel); Shift and the mode decide while the mouse is forwarded. */
  wantsMenu(e: MouseEvent, pointerType?: string): boolean {
    return contextAction(e, this.mouseOn(), this.state.snapshot().mouse, pointerType) === "menu";
  }

  /** "Mouse" in "Terminal settings" (remembered): who gets the pointer while driving. */
  setMouse(mode: MouseMode) {
    keepChoice(MOUSE_KEY, mode === "program" ? null : mode);
    this.state.patch({ mouse: mode });
  }
}
