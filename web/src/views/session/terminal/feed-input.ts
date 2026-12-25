import type { Terminal as XTerm } from "@xterm/xterm";
import { send } from "../../../lib/store";
import { passesToApp } from "../../../lib/shortcuts";
import {
  encodeKey,
  keyDecision,
  keyNameForBytes,
  lineCount,
  modifierHeld,
  modifierReleased,
  modifierTapped,
  modifiersActive,
  modifiersPressed,
  pasteBytes,
  typedWithModifiers,
  withModifiers,
  type ModifierKey,
} from "../../../lib/terminal";
import { lineEditBytes } from "../../../lib/terminal-details";
import { copyNotice, copyWith, osc52Text, transferFiles } from "../../../lib/terminal-clipboard";
import { toast } from "../../../ui/atoms";
import { t } from "../../../i18n";
import { browserClipboard, clipboardFiles } from "./clipboard";
import type { FeedState } from "./feed-view";
import { FileTransfer } from "./transfer";

export class FeedInput {
  private term: XTerm | null = null;
  private cleanup: (() => void)[] = [];
  /** Files pasted or dropped (transfer.ts): sent to the computer, their paths typed in. */
  private readonly transfer: FileTransfer;
  /** A dropped Files entry is named relative to the pane's working directory. */
  cwd = "";

  constructor(private readonly state: FeedState, private readonly mid: string, private readonly sid: string) {
    const feed = this;
    this.transfer = new FileTransfer(
      {
        mid,
        get cwd() {
          return feed.cwd;
        },
        get driving() {
          return feed.driving;
        },
        setUploading: (uploading) => this.state.patch({ uploading }),
        setDropping: (dropping) => this.state.patch({ dropping }),
        paste: (text) => {
          this.term?.paste(text); // bracketed when the program asked for it; the keys go through type()
          this.term?.focus();
        },
      },
      { notDriving: t("session-terminal-feed.take_control_to_paste"), changed: t("session-terminal-feed.switched_during_upload"), released: t("session-terminal-feed.released_during_upload") },
    );
  }

  mount(term: XTerm, host: HTMLElement, viewport: HTMLElement) {
    this.term = term;
    const data = term.onData((d) => this.type(d));
    term.attachCustomKeyEventHandler(this.key);
    host.addEventListener("paste", this.paste, true);
    viewport.addEventListener("dragenter", this.transfer.dragEnter, true);
    viewport.addEventListener("dragover", this.transfer.dragOver, true);
    viewport.addEventListener("dragleave", this.transfer.dragLeave, true);
    viewport.addEventListener("drop", this.transfer.drop, true);
    this.cleanup.push(
      () => data.dispose(),
      () => host.removeEventListener("paste", this.paste, true),
      () => viewport.removeEventListener("dragenter", this.transfer.dragEnter, true),
      () => viewport.removeEventListener("dragover", this.transfer.dragOver, true),
      () => viewport.removeEventListener("dragleave", this.transfer.dragLeave, true),
      () => viewport.removeEventListener("drop", this.transfer.drop, true),
    );
  }

  dispose() {
    this.transfer.dispose();
    this.cleanup.forEach((f) => f());
    this.cleanup = [];
    this.term = null;
  }

  private ids() {
    return { machine_id: this.mid, session_id: this.sid };
  }

  private send(text: string) {
    if (text && this.state.snapshot().control === "active") send({ type: "terminal_input", ...this.ids(), text });
  }

  /** What xterm makes of the keys typed on it: the terminal's bytes; with the key bar's ctrl / alt / shift down, that key. */
  private type(data: string) {
    const m = this.state.snapshot().mods;
    if (!modifiersActive(m)) return this.send(data);
    const name = keyNameForBytes(data);
    if (name) {
      this.sendKey(withModifiers(m, name));
    } else if ([...data].length === 1) {
      const t = typedWithModifiers(m, data);
      if (t.key) this.sendKey(t.key);
      else if (t.text) this.send(t.text);
    } else {
      this.send(data);
    }
    this.state.patch({ mods: modifiersPressed(m) });
  }

  /** A key by herdr's name ("ctrl+c", "up"), as the program asked for its arrows. */
  private sendKey(name: string) {
    const b = encodeKey(name, this.term?.modes.applicationCursorKeysMode ?? false);
    if (b) this.send(b);
  }

  // ── the key bar ───────────────────────────────────────

  /** Driving it: keys go in. */
  get driving() {
    return this.state.snapshot().control === "active";
  }

  /** A key of the bar, with the modifiers that are down (then the armed-once ones let go). */
  pressKey(name: string) {
    if (!this.driving) return;
    const m = this.state.snapshot().mods;
    this.sendKey(withModifiers(m, name));
    this.state.patch({ mods: modifiersPressed(m) });
  }

  /** A key that goes out as it is, whatever is down (⌃C). */
  pressBare(name: string) {
    if (this.driving) this.sendKey(name);
  }

  tapModifier(k: ModifierKey, quick: boolean) {
    this.state.patch({ mods: modifierTapped(this.state.snapshot().mods, k, quick) });
  }

  holdModifier(k: ModifierKey) {
    this.state.patch({ mods: modifierHeld(this.state.snapshot().mods, k) });
  }

  releaseModifier(k: ModifierKey) {
    this.state.patch({ mods: modifierReleased(this.state.snapshot().mods, k) });
  }

  /** A saved command: typed into the terminal, and run (with return) when `run`. */
  typeText(text: string, run: boolean) {
    if (!this.driving || !text) return;
    this.send(pasteBytes(text) + (run ? "\r" : ""));
    this.term?.focus();
  }

  /** The key bar's paste: what the clipboard has, as ⌘V does (several lines ask first). */
  async pasteClipboard() {
    if (!this.driving) return;
    const files = await clipboardFiles();
    if (files.length) return void this.transfer.uploadFiles(files);
    let text = "";
    try {
      text = (await navigator.clipboard?.readText?.()) ?? "";
    } catch {
      return void toast(t("session-terminal-feed.clipboard_denied"));
    }
    if (!navigator.clipboard?.readText) return void toast(t("session-terminal-feed.clipboard_insecure"));
    if (!text) return void toast(t("session-terminal-feed.clipboard_empty"));
    if (lineCount(text) > 1) {
      this.term?.blur();
      this.state.patch({ pasting: text });
    } else {
      this.send(pasteBytes(text));
    }
  }

  /**
   * Keys the page takes before xterm (keyDecision): ⌃C / ⌘C with text selected copies it (nothing selected: ^C goes to the
   * program as ever), shift+enter is a new line in Claude Code's box (ESC CR, as iOS), an IME composition is left alone.
   */
  private key = (e: KeyboardEvent) => {
    // one of the app's shortcuts (Ctrl+K opens the palette, not ^K; lib/shortcuts.ts): the page takes it, xterm sends nothing
    if (passesToApp(e)) return false;
    if (this.lineEdit(e)) return false;
    const d = keyDecision(e, this.term?.hasSelection() ?? false);
    if (d === "xterm") return true;
    if (e.type === "keydown") {
      if (d === "copy") this.copySelection();
      else if (d === "newline") this.send("\x1b\r");
    }
    e.preventDefault();
    e.stopPropagation();
    return false;
  };

  /** Mac line editing while driving: ⌘⌫ ^U, ⌘← ^A, ⌘→ ^E (lib/terminal-details.ts). True when the key was taken. */
  private lineEdit(e: KeyboardEvent): boolean {
    if (!this.driving) return false;
    const bytes = lineEditBytes(e);
    if (!bytes) return false;
    e.preventDefault();
    e.stopPropagation();
    this.send(bytes);
    return true;
  }

  /** Copies what is selected in xterm (the key bar's copy, ⌃C / ⌘C); the selection goes once it is on the clipboard. */
  copySelection() {
    const text = this.term?.getSelection() ?? "";
    if (!text) return void toast(t("session-terminal-feed.select_first"));
    void copyWith(text, browserClipboard()).then((outcome) => {
      const n = copyNotice(outcome, window.isSecureContext);
      toast(n.text, n.tone);
      if (outcome !== "failed") this.term?.clearSelection();
    });
  }

  hasSelection() {
    return this.term?.hasSelection() ?? false;
  }

  /** What is selected in xterm ("" when nothing). */
  selectedText() {
    return this.term?.getSelection() ?? "";
  }

  selectAll() {
    this.term?.selectAll();
  }

  clearSelection() {
    this.term?.clearSelection();
  }

  /** Copies text the page selected itself (the rows it draws), with the same notices as the xterm selection. */
  copyText(text: string) {
    if (!text) return void toast(t("session-terminal-feed.select_first"));
    void copyWith(text, browserClipboard()).then((outcome) => {
      const n = copyNotice(outcome, window.isSecureContext);
      toast(n.text, n.tone);
    });
  }

  /** A program asked for the clipboard (OSC 52): written at once where the browser allows it, else the user taps "Copy" (it wants a gesture). */
  programCopied = (text: string) => {
    const copied = osc52Text(text);
    if (!copied) return;
    void copyWith(copied, browserClipboard()).then((outcome) => {
      if (outcome !== "failed") return toast(t("session-terminal-feed.program_copied"), "ok");
      toast(t("session-terminal-feed.program_wants_copy"), "info", {
        label: t("session-terminal-feed.copy"),
        run: () =>
          void copyWith(copied, browserClipboard()).then((o) => {
            const n = copyNotice(o, window.isSecureContext);
            toast(n.text, n.tone);
          }),
      });
    });
  };

  /** ⌘V: one line goes in as typed; several ask first, then go as one bracketed paste. */
  private paste = (e: ClipboardEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const files = transferFiles(e.clipboardData);
    if (files.length) return void this.transfer.uploadFiles(files);
    if (this.state.snapshot().control !== "active") return;
    const text = e.clipboardData?.getData("text/plain") ?? "";
    if (!text) return;
    if (lineCount(text) > 1) {
      this.term?.blur();
      this.state.patch({ pasting: text });
    } else {
      this.send(pasteBytes(text));
    }
  };

  // ── files: pasted or dropped, sent to the computer, their paths typed in (transfer.ts) ──

  confirmPaste(ok: boolean) {
    const text = this.state.snapshot().pasting;
    this.state.patch({ pasting: null });
    if (ok && text) this.send(pasteBytes(text));
    this.term?.focus();
  }
}
